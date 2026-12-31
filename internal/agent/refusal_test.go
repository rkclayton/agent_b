package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"harness/internal/failure"
	"harness/internal/telemetry"
	"harness/internal/tools"
)

func TestRefusalTelemetryKeepsOnlyFixedWords(t *testing.T) {
	const secret = "SENSITIVE-NOTE-OR-PATH"
	filter, _ := telemetry.Classify("tool.result")
	for tool, words := range map[string]string{
		"read_file": "arguments_json arguments_object reference_only other",
		"remember":  "owner_missing note_empty evidence_mixed destination scope_missing scope_invalid project_missing project_ambiguous evidence_untrusted evidence_missing reference_unknown reference_scope record_owner record_name record_operation record_exists fact_bytes fact_line fact_label fact_pair fact_ambiguous fact_full fact_revision fact_reference fact_conflict replacement_missing replacement_ambiguous replacement_scope",
		"process":   "action_missing action_invalid start_only command_missing command_denied outside_folder operator_denied process_limit id_missing id_unknown input_missing input_closed executable_required launch_conflict executable_invalid arguments_invalid argument_invalid launch_size directory_invalid environment_invalid environment_key environment_value environment_duplicate environment_option folder_missing launch_relative argument_relative path_count path_relative directory_missing path_missing program_invalid program_missing interpreter program_denied",
	} {
		for _, word := range strings.Fields(words) {
			err := failure.Refuse(word, errors.New(secret))
			data := toolResultEventData(1, "call", tool, err.Error(), tools.FailureInvalidArgs, false, false, false, 1, 0, map[string]any{"refusal": failure.Refusal(err), "path": secret, "note": secret})
			picked := telemetry.Pick(filter, data)
			raw, _ := json.Marshal(picked)
			if picked["refusal"] != word || picked["class"] != "invalid_args" || strings.Contains(string(raw), secret) {
				t.Errorf("%s %s: %s", tool, word, raw)
			}
		}
	}
	for _, bad := range []any{nil, secret, "id_unknown", map[string]any{"word": secret}} {
		data := toolResultEventData(1, "call", "remember", secret, tools.FailureInvalidArgs, false, false, false, 1, 0, map[string]any{"refusal": bad})
		if data["refusal"] != "other" {
			t.Fatal("bad fallback")
		}
		data["refusal"] = bad
		if telemetry.Pick(filter, data)["refusal"] != nil {
			t.Fatal("accepted invalid word")
		}
	}
	if telemetry.Pick(filter, map[string]any{"name": "process", "ok": true, "refusal": "id_missing"})["refusal"] != nil {
		t.Fatal("success reported a refusal")
	}
}
