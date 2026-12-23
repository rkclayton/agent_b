package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

const redactedToolValue = "[redacted]"

// hiddenHeadersKey is where a saved call says that a credential's header was typed. The
// header itself is left out: a stand-in in the value's place was read as the value and
// sent (item 3dc).
const hiddenHeadersKey = "headers_not_shown"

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
	if raw, present := copy["headers"]; present {
		headers, readable := serviceHeaderValues(raw)
		var hidden []string
		for key := range headers {
			if tools.CredentialHeader(key) {
				hidden = append(hidden, key)
				delete(headers, key)
			}
		}
		slices.Sort(hidden)
		switch {
		case !readable:
			delete(copy, "headers")
			copy[hiddenHeadersKey] = "The headers were not a JSON object and are not shown."
		case len(hidden) > 0:
			copy["headers"] = headers
			copy[hiddenHeadersKey] = strings.Join(hidden, ", ") + " was typed in this call, and its value is not shown here. To send it again, put the real value in headers."
		default:
			copy["headers"] = raw
		}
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

// serviceHeaderValues reads headers as call_service does: an object, or a string holding one.
func serviceHeaderValues(raw any) (map[string]any, bool) {
	if text, quoted := raw.(string); quoted {
		var values map[string]any
		return values, json.Unmarshal([]byte(text), &values) == nil && values != nil
	}
	values, ok := raw.(map[string]any)
	return values, ok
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
		var headers map[string]any
		if value, present := args["headers"]; present {
			var readable bool
			if headers, readable = serviceHeaderValues(value); !readable {
				return ""
			}
		}
		for key := range headers {
			// A model can escape any character in the raw response. Keep only
			// the canonical, redacted tool arguments for sensitive headers.
			if tools.CredentialHeader(key) {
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
