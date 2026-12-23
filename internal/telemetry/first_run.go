package telemetry

import (
	"math"
	"slices"
)

func firstRunNumber(value any, low, high int) bool {
	var n float64
	switch v := value.(type) {
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = v
	default:
		return false
	}
	return n >= float64(low) && n <= float64(high) && n == math.Trunc(n)
}

func firstRunWord(value any, allowed ...string) bool {
	word, ok := value.(string)
	return ok && slices.Contains(allowed, word)
}

// ValidFirstRun protects the fixed O180 event contract at the sender and page endpoint.
func ValidFirstRun(kind string, data map[string]any) bool {
	if kind == "first_run.score" {
		for key, bound := range map[string]int{"formula": 999, "score": 9, "speed": 8, "first_answer": 8, "context": 7, "tools": 10, "memory": 7} {
			low := 0
			if key == "formula" {
				low = 1
			}
			if !firstRunNumber(data[key], low, bound) {
				return false
			}
		}
		return firstRunWord(data["prompt"], "under_1k", "1k_4k", "4k_16k", "over_16k") && firstRunWord(data["load"], "cold", "warm")
	}
	step, outcome := data["step"], data["outcome"]
	if !firstRunWord(step, "opened", "way_chosen", "detect", "address", "key", "models_listed", "model_chosen", "download", "test", "score_shown", "connected", "first_chat") || !firstRunWord(outcome, "done", "failed", "left") || !firstRunNumber(data["ms"], 0, 86400000) {
		return false
	}
	if step != "opened" && !(step == "way_chosen" && outcome == "left") && !firstRunWord(data["way"], "this_pc_detect", "this_pc_enter", "this_pc_install", "remote") {
		return false
	}
	if data["way"] != nil && !firstRunWord(data["way"], "this_pc_detect", "this_pc_enter", "this_pc_install", "remote") {
		return false
	}
	if outcome == "failed" {
		if !firstRunWord(data["failure_class"], "unreachable", "tls", "auth", "http_4xx", "http_5xx", "timeout", "refused_params", "model_missing", "no_model", "network", "disk_full", "access", "low_memory", "other") {
			return false
		}
	} else if data["failure_class"] != nil {
		return false
	}
	if data["found"] != nil && (step != "detect" || !firstRunNumber(data["found"], 0, 50)) {
		return false
	}
	for key, requiredStep := range map[string]string{"address_fixed": "address", "key_needed": "models_listed"} {
		if data[key] != nil {
			if _, ok := data[key].(bool); !ok || step != requiredStep {
				return false
			}
		}
	}
	return true
}
