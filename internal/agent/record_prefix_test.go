package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/llm"
	"harness/internal/memory"
	"harness/internal/session"
)

func TestRecordDirectoryCachedPrefix365(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	writer := config.Agent{Name: "writer", OwnerID: config.NewAgentOwnerID()}
	cfg.Agents = append(cfg.Agents, writer)
	settings := func() config.Config { return cfg }
	store := memory.New(root, settings, nil)
	chat := &session.Session{AgentID: "writer", OwnerID: writer.OwnerID, Scratch: true}
	r := &Runner{cfg: settings}
	r.SetRecordDirectory(store.RecordIndex)
	prefix := strings.Repeat("Stable system input. ", 120)
	last := ""
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []llm.Message `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
			http.Error(w, "bad request", 400)
			return
		}
		current, _ := body.Messages[0].Content.(string)
		common := 0
		for common < len(last) && common < len(current) && last[common] == current[common] {
			common++
		}
		last = current
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "ok"}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": len(current) / 4, "prompt_tokens_details": map[string]int{"cached_tokens": common / 4}}})
	}))
	defer model.Close()
	client := llm.New(&config.Connection{BaseURL: model.URL, Model: "fixture", RequestTimeoutS: 5})
	read := func() (string, int) {
		t.Helper()
		sys, err := r.withRecordDirectory(prefix, chat)
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.Chat(t.Context(), llm.Request{Messages: []llm.Message{{Role: llm.RoleSystem, Content: sys}, {Role: llm.RoleUser, Content: "ok"}}})
		if err != nil {
			t.Fatal(err)
		}
		return sys, result.Usage.CachedTokens
	}
	read()
	before, cachedBefore := read()
	if _, err := store.SaveRecord("writer", "Example", "Private body.", "", false); err != nil {
		t.Fatal(err)
	}
	after, cachedAfter := read()
	if !strings.HasPrefix(after, before) || cachedBefore != len(prefix)/4 || cachedAfter != cachedBefore || strings.Contains(after, "Private body.") {
		t.Fatalf("before/after cache: %d/%d", cachedBefore, cachedAfter)
	}
	t.Logf("synthetic cached tokens before/after store: %d/%d", cachedBefore, cachedAfter)
}
