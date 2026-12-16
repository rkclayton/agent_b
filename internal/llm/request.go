package llm

import (
	"log"
	"strings"

	"harness/internal/config"
)

func buildRequest(connection *config.Connection, request Request, stream bool) map[string]any {
	request.Messages = normalizeSystemRoles(request.Messages)
	sampling := connection.Sampling.Nonthinking
	if request.Thinking {
		sampling = connection.Sampling.Thinking

	}
	body := map[string]any{"model": connection.Model, "messages": request.Messages, "max_tokens": request.MaxTokens, "stream": stream}
	if sampling.Temperature != nil {
		body["temperature"] = *sampling.Temperature
	}
	if sampling.TopP != nil && *sampling.TopP != 0 {
		body["top_p"] = *sampling.TopP
	}
	if sampling.PresencePenalty != nil {
		body["presence_penalty"] = *sampling.PresencePenalty
	}
	if request.MaxTokens == 0 {
		body["max_tokens"] = config.DefaultReserveOutput
	}
	if len(request.Tools) > 0 {
		body["tools"] = request.Tools
		if request.ToolChoice != nil {
			body["tool_choice"] = request.ToolChoice
		}
	}
	if stream {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	llama := connection.Capabilities.Server == "llama.cpp"
	extra := llama || contains(connection.Capabilities.Findings, "sampling top_k/min_p: accepted")
	if sampling.TopK != nil && (extra || sampling.From["top_k"] != "") {
		body["top_k"] = *sampling.TopK
	}
	if sampling.MinP != nil && (extra || sampling.From["min_p"] != "") {
		body["min_p"] = *sampling.MinP
	}
	if sampling.RepeatPenalty != nil && (llama || sampling.From["repeat_penalty"] != "") {
		body["repeat_penalty"] = *sampling.RepeatPenalty
	}
	if llama {
		body["cache_prompt"] = true
		body["return_progress"] = true
	}
	control := connection.Reasoning.Control
	if control == "auto" {
		control = connection.Capabilities.ReasoningControl
	}
	effortAllowed := len(connection.Reasoning.ValidEfforts) > 0 && contains(connection.Reasoning.ValidEfforts, connection.Reasoning.Effort)
	switch control {
	case "chat_template_kwargs":
		kwargs := map[string]any{"enable_thinking": request.Thinking, "preserve_thinking": connection.Reasoning.Preserve}
		if request.Thinking && effortAllowed {
			kwargs["reasoning_effort"] = connection.Reasoning.Effort
		}
		body["chat_template_kwargs"] = kwargs
	case "top_level":
		if request.Thinking && effortAllowed {
			body["reasoning_effort"] = connection.Reasoning.Effort
		}
	}
	status, key := ReasoningBudgetFinding(connection)
	if request.Thinking && status == "accepted" {
		setReasoningBudget(body, key, connection.Reasoning.TokenCap())
	}
	return body
}

// ReasoningBudgetFinding returns only the budget key Eval actually tested.
// An HTTP 200 without a bounded reasoning trace is recorded as rejected, so a
// run never guesses a field from the server family alone.
func ReasoningBudgetFinding(connection *config.Connection) (status, key string) {
	const prefix = "server reasoning budget: "
	for _, finding := range connection.Capabilities.Findings {
		if !strings.HasPrefix(finding, prefix) {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(finding, prefix), "; key: ", 2)
		status = strings.TrimSpace(parts[0])
		if len(parts) == 2 {
			key = strings.TrimSpace(parts[1])
		}
		return status, key
	}
	return "", ""
}

func setReasoningBudget(body map[string]any, key string, budget int) {
	if key == "" || budget <= 0 {
		return
	}
	if strings.HasPrefix(key, "chat_template_kwargs.") {
		name := strings.TrimPrefix(key, "chat_template_kwargs.")
		kwargs, _ := body["chat_template_kwargs"].(map[string]any)
		if kwargs == nil {
			kwargs = map[string]any{}
			body["chat_template_kwargs"] = kwargs
		}
		kwargs[name] = budget
		return
	}
	body[key] = budget
}

// normalizeSystemRoles keeps the request contract accepted by strict chat
// connections: zero or one system message, and when present it is message zero.
// Durable history is not rewritten; historical harness notes are represented
// as developer context only in the outbound request.
func normalizeSystemRoles(messages []Message) []Message {
	start := 0
	if len(messages) > 0 && messages[0].Role == RoleSystem {
		start = 1
	}
	for _, m := range messages[start:] {
		if m.Role == RoleHarness || m.Role == RoleSystem {
			history, _ := PrepareHistory(messages[start:])
			return append(append([]Message(nil), messages[:start]...), history...)
		}
	}
	return messages
}

func logSystemRoleViolation(messages []Message, status int) {
	if status != 400 {
		return
	}
	for i, message := range messages {
		if message.Role == "system" && i > 0 {
			log.Printf("chat HTTP 400: system role at offending message index %d", i)
			return
		}
	}
}

func BuildRequest(connection *config.Connection, request Request, stream bool) map[string]any {
	return buildRequest(connection, request, stream)
}
func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
