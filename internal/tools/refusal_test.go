package tools

import (
	"harness/internal/config"
	"harness/internal/failure"
	"harness/internal/session"
	"strings"
	"testing"
)

func TestRefusalsKeepTheReasonFromTheFailedCheck(t *testing.T) {
	remember, _, chat, root := memoryTools(t)
	chat.ToolsEnabled = map[string]bool{"remember": true, "process": true}
	shell := config.Defaults(root).Shell
	shell.Deny = []string{"blocked"}
	proc := NewProcess(NewShell(shell))
	defer proc.KillAll()
	registry := New(remember, proc)
	call := func(tool, word string, args map[string]any) {
		t.Helper()
		out := registry.CallDetailed(t.Context(), chat, tool, args)
		if out.OK || out.Metadata["refusal"] != word {
			t.Errorf("%s want %s, got %v, %s", tool, word, out.Metadata, out.Content)
		}
	}
	const secret = "PRIVATE"
	if err := remember.CallDetailed(t.Context(), &session.Session{}, map[string]any{"note": secret}).Err; failure.Refusal(err) != "owner_missing" {
		t.Fatal(err)
	}
	for word, args := range map[string]map[string]any{
		"note_empty":          {},
		"evidence_mixed":      {"note": secret, "verified_evidence": "latest"},
		"evidence_missing":    {"note": "", "verified_evidence": "latest"},
		"destination":         {"note": secret, "destination": secret},
		"scope_invalid":       {"note": secret, "scope": secret},
		"reference_unknown":   {"note": secret, "reference": secret},
		"record_name":         {"note": secret, "destination": "record", "name": "bad\nname"},
		"record_operation":    {"note": secret, "destination": "record", "name": secret, "operation": secret},
		"fact_label":          {"note": secret, "destination": "memory", "subject": strings.Repeat("a", 2048)},
		"fact_line":           {"note": "bad\tvalue", "destination": "memory", "subject": "A", "fact": "B"},
		"fact_pair":           {"note": secret, "scope": "user", "subject": "A"},
		"fact_conflict":       {"note": secret, "destination": "memory", "subject": "A", "fact": "B", "replaces": "A"},
		"replacement_missing": {"note": secret, "scope": "user", "replaces": "never existed"},
	} {
		call("remember", word, args)
	}
	args := map[string]any{"note": secret, "destination": "record", "name": secret}
	if out := registry.CallDetailed(t.Context(), chat, "remember", args); !out.OK {
		t.Fatal(out.Content)
	}
	call("remember", "record_exists", args)
	for word, args := range map[string]map[string]any{
		"action_missing":      {},
		"action_invalid":      {"action": secret},
		"command_missing":     {"action": "start"},
		"command_denied":      {"command": "blocked test"},
		"id_missing":          {"action": "wait"},
		"id_unknown":          {"action": "read", "id": secret},
		"start_only":          {"action": "list", "arguments": []any{}},
		"executable_required": {"action": "start", "arguments": []any{secret}},
		"launch_conflict":     {"action": "start", "executable": secret, "command": secret},
		"executable_invalid":  {"action": "start", "executable": ""},
		"arguments_invalid":   {"action": "start", "executable": secret, "arguments": secret},
		"argument_invalid":    {"action": "start", "executable": secret, "arguments": []any{123}},
		"launch_size":         {"action": "start", "executable": secret, "arguments": []any{strings.Repeat("a", 13000)}},
		"directory_invalid":   {"action": "start", "executable": secret, "working_directory": 12},
		"environment_invalid": {"action": "start", "executable": secret, "environment": true},
		"environment_key":     {"action": "start", "executable": secret, "environment": map[string]any{"OTHER": secret}},
		"environment_value":   {"action": "start", "executable": secret, "environment": map[string]any{"LANG": "a\nb"}},
	} {
		call("process", word, args)
	}
	if _, err := registry.DecodeModelArgs("remember", "{"); failure.Refusal(err) != "arguments_json" {
		t.Fatal(err)
	}
	if _, err := registry.DecodeModelArgs("process", `{"environment":"bad"}`); failure.Refusal(err) != "arguments_object" {
		t.Fatal(err)
	}
}
