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
		name := textValue(data["name"], "This request")
		args, _ := data["args"].(map[string]any)
		if data["kind"] == "cycle" || name == "run.cycle" {
			return HumanNotice{Happened: "agent_b repeated the same step without getting anywhere.", HarnessAction: "Finished work is kept.", Actions: []string{"Continue", "Stop"}}
		}
		if data["kind"] == "question" {
			return HumanNotice{Happened: textValue(data["question"], "agent_b asked a question.")}
		}
		if data["kind"] == "agent_job" {
			actions := []string{}
			choices, _ := data["approval_choices"].([][]string)
			for _, choice := range choices {
				actions = append(actions, choice[1])
			}
			return HumanNotice{Happened: textValue(args["from"], "Another agent") + " sent a job: " + textValue(args["task"], ""), HarnessAction: "Nothing has run yet.", Actions: actions}
		}
		if args["instruction_edit"] == true {
			return HumanNotice{Happened: "agent_b proposed a change to its instructions.", Actions: []string{"Apply", "Dismiss"}}
		}
		if data["kind"] == "credential" {
			name = "Use a saved credential"
		}
		plain := map[string]string{"write_file": "Write a file", "edit_file": "Edit a file", "read_file": "Read a file", "list_dir": "Read a folder", "shell": "Run a command", "run_script": "Run a script", "process": "Manage a process", "call_service": "Call a service", "worktree.change": "Change a worktree", "delegate connection": "Use another model for a helper"}
		base := strings.Split(name, ".")[0]
		if label := plain[name]; label != "" {
			name = label
		} else if label := plain[base]; label != "" {
			name = label
		} else {
			name = strings.ReplaceAll(name, "_", " ")
		}
		name = textValue(args["approval_action"], name)
		happened := "agent_b asked for approval: " + name + "."
		if reason := textValue(args["reason"], ""); data["boundary_escape"] == true && reason != "" {
			happened = "agent_b asked for approval: " + name + ". " + strings.TrimSuffix(reason, ".") + "."
		}
		choices := []string{"Allow once", "For this chat", "Deny"}
		if offered, ok := data["approval_choices"].([][]string); ok {
			choices = nil
			for _, choice := range offered {
				if len(choice) == 2 {
					choices = append(choices, choice[1])
				}
			}
		}
		return HumanNotice{Happened: happened, HarnessAction: "Nothing has changed yet.", Actions: choices}
	case RunStopped, ScheduledFinished:
		if name := textValue(data["scheduled_job"], ""); name != "" {
			if data["reason"] != "done" {
				return HumanNotice{Happened: fmt.Sprintf("Scheduled job %s failed.", name), HarnessAction: "The failed job is kept in the Scheduled chat folder."}
			}
			happened := fmt.Sprintf("Scheduled job %s finished.", name)
			if answer := textValue(data["scheduled_answer"], ""); answer != "" {
				happened += "\n" + answer
			}
			return HumanNotice{Happened: happened}
		}
		reason := textValue(data["reason"], "")
		if reason == "done" && data["detail"] == "stopped before dispatch" {
			return HumanNotice{Happened: "Not sent."}
		}
		if reason == "done" {
			return HumanNotice{Happened: "agent_b finished.", HarnessAction: "Finished work is kept."}
		}
		detail := textValue(data["detail"], "")
		line := map[string]string{"length": "The reply was cut off. It ran out of room.", "model_error": "The model returned an error.", "model_unreachable": "The model isn't answering.", "context_exhausted": "This chat is too long for the model, even after compacting.", "tasks_stuck": "agent_b stopped making progress on its tasks.", "cycle": "agent_b repeated the same step without getting anywhere.", "malformed_turn": "The model's reply couldn't be read.", "workspace_not_runnable": "This chat's folder can't be used.", "connection_not_runnable": "This chat's model isn't set up yet.", "reply_empty": "The model sent an empty reply.", "reply_empty_reasoning_shown": "The model sent no answer. Its thinking is shown.", "cron_timeout": "The scheduled job reached its time limit.", "cron_shutdown": "The scheduled job was interrupted by closing agent_b.", "wall_clock": "The run reached its time limit.", "model_stream_exhausted": "The model's reply ended before completion.", "skills_disabled": "Skills are switched off for this agent.", "app_closed": "agent_b was closed.", "app_ended": "agent_b ended the run.", "max_turns": "The run reached its step limit."}[reason]
		if strings.HasPrefix(reason, "aborted_") {
			line = "You stopped it."
		}
		if line == "" {
			line = "agent_b stopped before finishing."
		}
		if detail != "" && (reason == "model_error" || reason == "workspace_not_runnable") {
			line = strings.TrimSuffix(line, ".") + ": " + strings.TrimSuffix(detail, ".") + "."
		}
		kept := "Finished work is kept."
		if count, ok := data["helpers_kept"].(int); ok {
			cancelled, _ := data["helpers_cancelled"].(int)
			kept = fmt.Sprintf("%d helper results kept, %d cancelled.", count, cancelled)
		}
		return HumanNotice{Happened: line, HarnessAction: kept, Actions: []string{"Continue", "Stop"}}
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
