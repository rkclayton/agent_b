package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CallFault is local evidence about a single failed attempt. Positions are
// one-based byte offsets in the original argument stream, including whitespace.
type CallFault struct {
	Fault, Name, JSONKind string
	ArgumentBytes         int
	Position              int64
}

func (f CallFault) Explanation() string {
	switch f.Fault {
	case "missing_id":
		return "a tool call had no ID"
	case "missing_name":
		return "a tool call had no name"
	case "not_object":
		return "tool arguments were not a JSON object"
	case "invalid_json":
		return fmt.Sprintf("tool arguments contained invalid JSON at byte %d", f.Position)
	case "announced":
		return "a tool call was announced but none was sent"
	case "unoffered":
		return "the requested tool was not offered"
	default:
		return "a tool call could not be read"
	}
}

func (f CallFault) failure() *StreamFailure {
	return &StreamFailure{Kind: StreamIncompleteCall, CallFault: &f, detail: "Model returned an incomplete tool call: " + f.Explanation()}
}

func validateCall(call *ToolCall) *StreamFailure {
	raw := call.Function.Arguments
	args := strings.TrimSpace(raw)
	f := CallFault{Name: call.Function.Name, ArgumentBytes: len(raw)}
	switch {
	case strings.TrimSpace(call.ID) == "":
		f.Fault = "missing_id"
	case strings.TrimSpace(call.Function.Name) == "":
		f.Fault = "missing_name"
	case args == "":
		call.Function.Arguments = "{}"
		return nil
	case args[0] != '{':
		f.Fault, f.JSONKind = "not_object", "expected_object"
		f.Position = int64(strings.Index(raw, args) + 1)
	case !json.Valid([]byte(raw)):
		f.Fault, f.JSONKind = "unreadable", "unreadable"
		var syntax *json.SyntaxError
		var value json.RawMessage
		if errors.As(json.Unmarshal([]byte(raw), &value), &syntax) {
			f.Fault, f.JSONKind, f.Position = "invalid_json", "syntax", syntax.Offset
			if syntax.Error() == "unexpected end of JSON input" {
				f.JSONKind = "unexpected_end"
			}
		}
	default:
		return nil
	}
	return f.failure()
}

// Check the two malformed turn conditions before the run commits an answer.
// Mixed offered and unoffered calls keep the existing per-call handling.
func MissingOfferedCall(response Response, enabled map[string]bool) *StreamFailure {
	if response.FinishReason == "length" {
		return nil
	}
	if len(response.ToolCalls) == 0 {
		if response.FinishReason == "tool_calls" {
			return (CallFault{Fault: "announced"}).failure()
		}
		return nil
	}
	for _, call := range response.ToolCalls {
		if enabled[call.Function.Name] {
			return nil
		}
	}
	first := response.ToolCalls[0].Function
	return (CallFault{Fault: "unoffered", Name: first.Name, ArgumentBytes: len(first.Arguments)}).failure()
}
