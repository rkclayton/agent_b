package events

import (
	"fmt"
	"strings"
)

// HumanNotice is the shared operator-facing order for pending cards and
// external notification sinks. Raw event data stays available as collapsed
// technical detail; it is never the lead.
type HumanNotice struct {
	Happened      string   `json:"happened"`
	HarnessAction string   `json:"harness_action"`
	Question      string   `json:"question,omitempty"`
	Actions       []string `json:"actions,omitempty"`
}

func WithHuman(eventType string, data map[string]any) map[string]any {
	result := make(map[string]any, len(data)+1)
	for key, value := range data {
		result[key] = value
	}
	result["human"] = HumanNoticeFor(eventType, result)
	return result
}

func HumanNoticeFor(eventType string, data map[string]any) HumanNotice {
	switch eventType {
	case ApprovalRequired:
		name := textValue(data["name"], "This action")
		if args, ok := data["args"].(map[string]any); ok {
			if name == "worktree.change" && args["worktree_mutation"] == true {
				return HumanNotice{
					Happened:      textValue(args["reason"], "This command changes the worktree."),
					HarnessAction: "The review paused before changing the named file.",
					Question:      "Run this exact command once?",
					Actions:       []string{"Run once", "No"},
				}
			}
			name = textValue(args["approval_action"], name)
		}
		if data["kind"] == "cycle" || name == "run.cycle" {
			return HumanNotice{
				Happened:      "The same action and result repeated without progress.",
				HarnessAction: "The harness paused the run without starting another turn.",
				Question:      "Continue this run?",
				Actions:       []string{"Continue", "Stop"},
			}
		}
		if data["kind"] == "question" {
			return HumanNotice{Happened: textValue(data["question"], "Agent_b asked a question."), HarnessAction: "The harness paused the run until you answer."}
		}
		happened := fmt.Sprintf("%s needs your approval before it can continue.", name)
		// A card that crosses the folder or identity boundary says why
		// (cold review: the reason was only in collapsed detail).
		if args, ok := data["args"].(map[string]any); ok && data["boundary_escape"] == true {
			if reason := textValue(args["reason"], ""); reason != "" {
				happened = fmt.Sprintf("%s needs your approval before it can continue: %s.", name, strings.TrimSuffix(reason, "."))
			}
		}
		return HumanNotice{
			Happened:      happened,
			HarnessAction: "The harness paused before running the action; declining leaves the affected resource unchanged.",
			Question:      "Allow this action?",
			Actions:       []string{"Yes, for this chat", "Just once", "No"},
		}
	case RunStopped, ScheduledFinished:
		if name := textValue(data["scheduled_job"], ""); name != "" {
			if textValue(data["reason"], "") != "done" {
				return HumanNotice{Happened: fmt.Sprintf("Scheduled job %s failed.", name), HarnessAction: "The harness kept the failed run in the Scheduled chat folder."}
			}
			happened := fmt.Sprintf("Scheduled job %s finished.", name)
			if answer := textValue(data["scheduled_answer"], ""); answer != "" {
				happened += "\n" + answer
			}
			return HumanNotice{Happened: happened}
		}
		reason := strings.ReplaceAll(textValue(data["reason"], "an unknown reason"), "_", " ")
		if reason == "done" && textValue(data["detail"], "") == "stopped before dispatch" {
			return HumanNotice{Happened: "not sent"}
		}
		if reason == "done" {
			return HumanNotice{Happened: "The run finished.", HarnessAction: "The harness kept the completed work in this chat."}
		}
		if reason == "workspace not runnable" {
			return HumanNotice{Happened: "The run did not start because this chat's folder cannot be used.", HarnessAction: "The harness sent nothing to the model; the stop line names the folder."}
		}
		action := "The harness kept completed work and did not start another action."
		if kept, ok := data["helpers_kept"].(int); ok {
			cancelled, _ := data["helpers_cancelled"].(int)
			if kept == 0 {
				action = fmt.Sprintf("No helper finished. The harness cancelled %d.", cancelled)
			} else {
				action = fmt.Sprintf("The harness kept %d completed helper results and cancelled %d.", kept, cancelled)
			}
		}
		return HumanNotice{
			Happened:      fmt.Sprintf("The run stopped because of %s.", reason),
			HarnessAction: action,
			Question:      "What should happen next?",
			Actions:       []string{"Continue", "Stop"},
		}
	default:
		return HumanNotice{}
	}
}

func textValue(value any, fallback string) string {
	if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
		return strings.TrimSpace(text)
	}
	return fallback
}
