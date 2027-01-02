package failure

import "errors"

// Refuse attaches a fixed word at the failed check, preserving the caller's error.
func Refuse(word string, err error) error {
	return &refusal{word, err}
}

type refusal struct {
	word string
	error
}

func (r *refusal) Unwrap() error { return r.error }

func Refusal(err error) string {
	var r *refusal
	if errors.As(err, &r) {
		return r.word
	}
	return ""
}

// ValidRefusal is also the privacy boundary for tool.result. Never send an
// unrecognized value even if it came from local metadata.
func ValidRefusal(tool, word string) bool {
	switch word {
	case "arguments_json", "arguments_object", "reference_only", "other":
		return true
	case "owner_missing", "note_empty", "evidence_mixed", "destination", "scope_missing", "scope_invalid",
		"project_missing", "project_ambiguous", "evidence_untrusted", "evidence_missing", "reference_unknown",
		"reference_scope", "record_owner", "record_name", "record_operation", "record_exists", "fact_bytes",
		"fact_line", "fact_label", "fact_pair", "fact_ambiguous", "fact_full", "fact_revision",
		"fact_reference", "fact_conflict", "replacement_missing", "replacement_ambiguous", "replacement_scope":
		return tool == "remember"
	case "action_missing", "action_invalid", "start_only", "command_missing", "command_denied", "outside_folder",
		"operator_denied", "process_limit", "id_missing", "id_unknown", "input_missing", "input_closed",
		"executable_required", "launch_conflict", "executable_invalid", "arguments_invalid", "argument_invalid",
		"launch_size", "directory_invalid", "environment_invalid", "environment_key", "environment_value",
		"environment_duplicate", "environment_option", "folder_missing", "launch_relative", "argument_relative",
		"path_count", "path_relative", "directory_missing", "path_missing", "program_invalid", "program_missing",
		"interpreter", "program_denied":
		return tool == "process"
	case "no_screen", "screen_locked", "recording_refused", "invalid_body":
		return tool == "screen_picture"
	}
	return false
}
