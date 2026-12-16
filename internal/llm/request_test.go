package llm

import (
	"encoding/json"
	"reflect"
	"testing"

	"harness/internal/config"
)

func TestSamplingUnsetAndExplicit390(t *testing.T) {
	for _, value := range []string{"0", "null", "0.9"} {
		var c config.Connection
		if err := json.Unmarshal([]byte(`{"model":"demo","sampling":{"nonthinking":{"temperature":0,"top_p":`+value+`}}}`), &c); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var saved config.Connection
		if err = json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		saved.Capabilities.Server = "llama.cpp"
		b := BuildRequest(&saved, Request{}, false)
		if b["temperature"] != 0.0 || (value == "0.9" && b["top_p"] != 0.9) || (value != "0.9" && b["top_p"] != nil) {
			t.Fatalf("%s: %v", value, b)
		}
		for _, k := range []string{"min_p", "top_k", "presence_penalty", "repeat_penalty"} {
			if _, ok := b[k]; ok {
				t.Errorf("unexpected %s", k)
			}
		}
	}
}

func TestSamplingFieldsOnWire33a(t *testing.T) {
	fields := []string{"temperature", "top_p", "top_k", "min_p", "presence_penalty", "repeat_penalty"}
	for _, fixture := range []struct {
		name, protocol, server string
		findings               []string
		want                   []string
	}{
		{"llama", config.ProtocolChatCompletions, "llama.cpp", nil, fields},
		{"plain", config.ProtocolChatCompletions, "unknown", nil, []string{"temperature", "top_p", "presence_penalty"}},
		{"accepted", config.ProtocolChatCompletions, "unknown", []string{"sampling top_k/min_p: accepted"}, fields[:5]},
		{"native", config.ProtocolAnthropicMessages, "unknown", nil, nil},
	} {
		connection := &config.Connection{Sampling: config.DefaultSampling(), Protocol: fixture.protocol, Capabilities: config.Capabilities{Server: fixture.server, Findings: fixture.findings}}
		request := Request{Thinking: true, MaxTokens: 2048}
		body := BuildRequest(connection, request, true)
		if fixture.protocol != config.ProtocolChatCompletions {
			_, body = nativeRequest(connection, request)
		}
		var sent []string
		for _, field := range fields {
			if _, ok := body[field]; ok {
				sent = append(sent, field)
			}
		}
		t.Logf("%s sends %v", fixture.name, sent)
		if !reflect.DeepEqual(sent, fixture.want) {
			t.Errorf("%s sampling fields=%v, want %v", fixture.name, sent, fixture.want)
		}
	}
}

func TestLegacyConnectionMigrationLeavesRecordedChatRequestEqual2s5(t *testing.T) {
	legacy := []byte(`{"id":"fixture","base_url":"https://models.example.test/v1","model":"first","sampling":{"thinking":{"temperature":0.31,"top_p":0.91},"nonthinking":{"temperature":0.42,"top_p":0.82,"presence_penalty":0.7}},"reasoning":{"control":"top_level","enabled":true,"effort":"high","valid_efforts":["high"]},"context":{"n_ctx":64000,"reserve_output":8000},"capabilities":{"reasoning_control":"top_level","findings":["server reasoning budget: accepted"]}}`)
	var before config.Connection
	if err := json.Unmarshal(legacy, &before); err != nil {
		t.Fatal(err)
	}
	if before.Protocol != config.ProtocolChatCompletions {
		t.Fatalf("legacy protocol=%q", before.Protocol)
	}
	persisted, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	var after config.Connection
	if err := json.Unmarshal(persisted, &after); err != nil {
		t.Fatal(err)
	}
	request := Request{Thinking: true, MaxTokens: 731, Messages: []Message{{Role: "system", Content: "fixture prompt"}, {Role: "user", Content: "fixture turn"}}, Tools: []any{map[string]any{"type": "function", "function": map[string]any{"name": "fixture_tool"}}}}
	beforeBody, afterBody := BuildRequest(&before, request, true), BuildRequest(&after, request, true)
	if !reflect.DeepEqual(beforeBody, afterBody) {
		t.Fatalf("request changed across migration:\nbefore=%#v\nafter=%#v", beforeBody, afterBody)
	}
}

func TestBuildRequestUsesCanonicalReserveDefault(t *testing.T) {
	body := BuildRequest(&config.Connection{}, Request{}, false)
	if got := body["max_tokens"]; got != config.DefaultReserveOutput {
		t.Fatalf("max_tokens=%v, want %d", got, config.DefaultReserveOutput)
	}
}

func TestBuildRequestCarriesConnectionReasoningCap(t *testing.T) {
	connection := &config.Connection{Reasoning: config.Reasoning{Control: "chat_template_kwargs", Enabled: true, MaxTokens: 1000}}
	body := BuildRequest(connection, Request{Thinking: true}, false)
	kwargs := body["chat_template_kwargs"].(map[string]any)
	if _, ok := kwargs["reasoning_budget"]; ok {
		t.Fatalf("template reasoning budget leaked: %v", kwargs)
	}
	connection.Reasoning.Control = "top_level"
	body = BuildRequest(connection, Request{Thinking: true}, false)
	if _, ok := body["reasoning_budget"]; ok {
		t.Fatalf("unprobed server reasoning budget leaked: %v", body)
	}
	connection.Capabilities.Findings = append(connection.Capabilities.Findings, "server reasoning budget: accepted; key: reasoning_budget_tokens")
	body = buildRequest(connection, Request{Thinking: true}, false)
	if body["reasoning_budget_tokens"] != 1000 {
		t.Fatalf("body=%v", body)
	}
	connection.Capabilities.Findings = []string{"server reasoning budget: rejected; key: reasoning_budget_tokens"}
	body = buildRequest(connection, Request{Thinking: true}, false)
	if _, ok := body["reasoning_budget_tokens"]; ok {
		t.Fatalf("rejected reasoning budget leaked: %v", body)
	}
	connection.Capabilities.Findings = []string{"server reasoning budget: accepted; key: chat_template_kwargs.reasoning_budget"}
	body = buildRequest(connection, Request{Thinking: true}, false)
	kwargs = body["chat_template_kwargs"].(map[string]any)
	if kwargs["reasoning_budget"] != 1000 {
		t.Fatalf("named nested budget missing: %v", body)
	}
}

func TestBuildRequestKeepsOnlyLeadingSystemRole(t *testing.T) {
	body := BuildRequest(&config.Connection{}, Request{Messages: []Message{
		{Role: "system", Content: "prompt"},
		{Role: "user", Content: "hello"},
		{Role: "system", Content: "old abort"},
	}}, false)
	messages := body["messages"].([]Message)
	if messages[0].Role != "system" || messages[1].Role != RoleDeveloper || messages[1].Content != "[harness note]\nold abort" || messages[2].Role != "user" || messages[2].Content != "hello" {
		t.Fatalf("messages=%#v", messages)
	}
}
