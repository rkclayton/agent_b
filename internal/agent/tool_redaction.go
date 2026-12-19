package agent

import (
	"encoding/json"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
)

const redactedToolValue = "[redacted]"

func sanitizedToolArguments(name string, args map[string]any) map[string]any {
	if name == "shell" || name == "process" {
		if raw, hasEnvironment := args["environment"]; hasEnvironment {
			copy := cloneToolValue(args).(map[string]any)
			if values, ok := raw.(map[string]any); ok {
				redacted := make(map[string]any, len(values))
				for key := range values {
					redacted[key] = redactedToolValue
				}
				copy["environment"] = redacted
			} else {
				copy["environment"] = redactedToolValue
			}
			return copy
		}
	}
	if name != "call_service" {
		return args
	}
	copy := cloneToolValue(args).(map[string]any)
	if headers, ok := copy["headers"].(map[string]any); ok {
		for key := range headers {
			if sensitiveServiceHeader(key) {
				headers[key] = redactedToolValue
			}
		}
	} else if _, present := copy["headers"]; present {
		copy["headers"] = redactedToolValue
	}
	if connector, ok := copy["connector"].(map[string]any); ok {
		if entry, ok := connector["entry"].(map[string]any); ok {
			if auth, ok := entry["auth"].(string); ok && config.ValidateServiceAuth(auth) != nil {
				entry["auth"] = "[redacted: use an environment variable or credential helper]"
			}
		}
	} else if _, present := copy["connector"]; present {
		copy["connector"] = redactedToolValue
	}
	return copy
}

func sanitizedToolCalls(calls []events.ToolCall) []events.ToolCall {
	out := append([]events.ToolCall(nil), calls...)
	for index := range out {
		name := out[index].Name
		if name != "call_service" && name != "shell" && name != "process" {
			continue
		}
		args, err := decodeToolArguments(out[index].Arguments)
		if err != nil {
			if name == "call_service" {
				out[index].Arguments = `{"redacted":"invalid call_service arguments"}`
			} else if strings.Contains(out[index].Arguments, "environment") {
				out[index].Arguments = `{"redacted":"invalid command environment"}`
			}
			continue
		}
		if _, hasEnvironment := args["environment"]; name != "call_service" && !hasEnvironment {
			continue
		}
		encoded, err := json.Marshal(sanitizedToolArguments(name, args))
		if err != nil {
			out[index].Arguments = `{"redacted":"unavailable"}`
			continue
		}
		out[index].Arguments = string(encoded)
	}
	return out
}

func redactToolCallHeaders(raw string, calls []events.ToolCall) string {
	for _, call := range calls {
		if call.Name == "shell" || call.Name == "process" {
			if args, err := decodeToolArguments(call.Arguments); err == nil {
				values, _ := args["environment"].(map[string]any)
				if _, present := args["environment"]; present && values == nil {
					return ""
				}
				for _, value := range values {
					if text, ok := value.(string); ok && len(text) >= 4 {
						raw = strings.ReplaceAll(raw, text, redactedToolValue)
					}
				}
			}
		}
		if call.Name != "call_service" {
			continue
		}
		args, err := decodeToolArguments(call.Arguments)
		if err != nil {
			return ""
		}
		headers, _ := args["headers"].(map[string]any)
		if _, present := args["headers"]; present && headers == nil {
			return ""
		}
		for key := range headers {
			// A model can escape any character in the raw response. Keep only
			// the canonical, redacted tool arguments for sensitive headers.
			if sensitiveServiceHeader(key) {
				return ""
			}
		}
		if connector, ok := args["connector"].(map[string]any); ok {
			if entry, ok := connector["entry"].(map[string]any); ok {
				if auth, ok := entry["auth"].(string); ok && config.ValidateServiceAuth(auth) != nil && auth != "" {
					raw = strings.ReplaceAll(raw, auth, redactedToolValue)
				}
			}
		} else if _, present := args["connector"]; present {
			return ""
		}
	}
	return raw
}

func sensitiveServiceHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "accept", "content-type", "if-match", "if-none-match", "idempotency-key":
		return false
	default:
		return true
	}
}

func durableModelDeltaText(kind, value string) string {
	if kind == "tool_call" {
		return ""
	}
	return value
}

func decodeToolArguments(raw string) (map[string]any, error) {
	var value map[string]any
	err := json.Unmarshal([]byte(raw), &value)
	return value, err
}

func cloneToolValue(value any) any {
	switch item := value.(type) {
	case map[string]any:
		copy := make(map[string]any, len(item))
		for key, child := range item {
			copy[key] = cloneToolValue(child)
		}
		return copy
	case []any:
		copy := make([]any, len(item))
		for index, child := range item {
			copy[index] = cloneToolValue(child)
		}
		return copy
	default:
		return item
	}
}
