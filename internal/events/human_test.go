package events

import (
	"strings"
	"testing"
)

func TestHumanNoticeForApprovalUsesSentenceOrder(t *testing.T) {
	notice := HumanNoticeFor(ApprovalRequired, map[string]any{"name": "write_file"})
	if notice.Happened != "agent_b asked for approval: Write a file." ||
		notice.HarnessAction != "Nothing has changed yet." ||
		notice.Question != "" || len(notice.Actions) != 3 {
		t.Fatalf("notice=%+v", notice)
	}
}

func TestHumanNoticeForStoppedRunKeepsRawReasonOutOfLead(t *testing.T) {
	notice := HumanNoticeFor(RunStopped, map[string]any{"reason": "model_unreachable", "detail": "raw socket error"})
	if notice.Happened != "The model isn't answering." || notice.Question != "" {
		t.Fatalf("notice=%+v", notice)
	}
}

func TestHumanNoticeForScheduledRunCarriesAnswer(t *testing.T) {
	notice := HumanNoticeFor(RunStopped, map[string]any{"reason": "done", "scheduled_job": "price-watch desk", "scheduled_answer": "price fell\nhttps://example.invalid/item"})
	if notice.Happened != "Scheduled job price-watch desk finished.\nprice fell\nhttps://example.invalid/item" {
		t.Fatalf("notice=%+v", notice)
	}
}

func TestEveryHumanNoticeUsesPlainWords3b9(t *testing.T) {
	for _, reason := range StopReasons {
		notice := HumanNoticeFor(RunStopped, map[string]any{"reason": reason})
		text := strings.ToLower(notice.Happened + " " + notice.HarnessAction + " " + notice.Question)
		if notice.Happened == "" || strings.Contains(text, "harness") || strings.Contains(text, "resource") || strings.Contains(text, " action") || strings.Contains(strings.ReplaceAll(text, "agent_b", "agentb"), "_") {
			t.Fatalf("%s: %+v", reason, notice)
		}
		if reason != "done" && strings.Join(notice.Actions, "|") != "Continue|Stop" {
			t.Fatal(notice)
		}
	}
	for _, data := range []map[string]any{{"name": "write_file"}, {"kind": "credential"}, {"kind": "cycle"}, {"kind": "question", "question": "Which file?"}, {"name": "Edit agent instructions", "args": map[string]any{"instruction_edit": true}}, {"name": "shell.operator_override", "args": map[string]any{"reason": "The command needs access outside the folder"}, "boundary_escape": true}} {
		notice := HumanNoticeFor(ApprovalRequired, data)
		if strings.Contains(strings.ToLower(notice.Happened+notice.HarnessAction), "harness") {
			t.Fatal(notice)
		}
		for _, label := range notice.Actions {
			if label != "Allow once" && label != "For this chat" && label != "Deny" && label != "Continue" && label != "Stop" && label != "Apply" && label != "Dismiss" && !strings.HasPrefix(label, "Always: ") {
				t.Fatal(label)
			}
		}
	}
}
