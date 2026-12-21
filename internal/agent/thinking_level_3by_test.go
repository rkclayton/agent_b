package agent

import (
	"testing"

	"harness/internal/config"
	"harness/internal/llm"
)

// item 3by: the chat's thinking level reaches the request on its next step, as the
// effort the model lists and, on a server that takes a budget, as that level's share of the ceiling.
func TestAChatThinkingLevelReachesTheRequest3by(t *testing.T) {
	base := config.Connection{ID: "m", Model: "stand-in"}
	base.Reasoning = config.Reasoning{Control: "chat_template_kwargs", Enabled: true, Effort: "high", ValidEfforts: []string{"low", "high"}, MaxTokens: 8000}
	base.Capabilities.Findings = []string{"server reasoning budget: accepted; key: reasoning_budget_tokens"}
	if got := base.ThinkingLevels(); len(got) != 4 || got[0] != "off" || got[3] != "high" {
		t.Fatalf("levels = %v, want off low medium high", got)
	}
	for _, c := range []struct {
		level, effort string
		enabled       bool
		budget        int
	}{
		{"", "high", true, 8000}, {"off", "", false, 0}, {"low", "low", true, 2000}, {"medium", "high", true, 4000}, {"high", "high", true, 8000},
	} {
		connection := connectionWithChatThinking(base, c.level)
		body := llm.BuildRequest(&connection, llm.Request{Thinking: connection.Reasoning.Enabled}, false)
		kwargs, _ := body["chat_template_kwargs"].(map[string]any)
		budget, _ := body["reasoning_budget_tokens"].(int)
		effort, _ := kwargs["reasoning_effort"].(string)
		if kwargs["enable_thinking"] != c.enabled || effort != c.effort || budget != c.budget {
			t.Fatalf("level %q: enable_thinking=%v effort=%q budget=%d, want %v %q %d", c.level, kwargs["enable_thinking"], effort, budget, c.enabled, c.effort, c.budget)
		}
	}
	none := config.Connection{ID: "plain"}
	none.Reasoning.Control = "none"
	if levels := none.ThinkingLevels(); len(levels) != 0 {
		t.Fatalf("a model with no thinking control offers %v", levels)
	}
	if got := connectionWithChatThinking(none, "low"); got.Reasoning.Enabled {
		t.Fatal("a level the model does not offer was applied")
	}
}
