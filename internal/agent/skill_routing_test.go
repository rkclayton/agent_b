package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/tools"
)

type skillRoutingCatalog struct{ root string }

func (c skillRoutingCatalog) Index(string) string {
	_, index := skills.Scan(c.root, filepath.Join(c.root, "state"), nil)
	return index
}
func (skillRoutingCatalog) Proposal(context.Context, *session.Session, string) (string, error) {
	return "", nil
}
func (skillRoutingCatalog) Read(string, string) {}

func TestSkillIntentAndToolEffectsReachBudgetedRequest33x(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Context.Accounting = "estimated"
	catalog := skillRoutingCatalog{filepath.Join(root, "skills")}
	if err := skills.EnsureIncluded(catalog.root); err != nil {
		t.Fatal(err)
	}

	type offeredRequest struct {
		Messages []llm.Message `json:"messages"`
		Tools    []struct {
			Function struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"function"`
		} `json:"tools"`
	}
	captured := make(chan offeredRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var input offeredRequest
		if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
			http.Error(w, "fixture request is invalid", http.StatusBadRequest)
			return
		}
		select {
		case captured <- input:
		default:
		}
		writeStreamChunk(t, w, map[string]any{
			"choices": []any{map[string]any{"delta": map[string]any{"content": "fixture reply"}, "finish_reason": "stop"}},
		})
	}))
	defer server.Close()
	connection := cfg.Connections[0]
	connection.BaseURL, connection.Context.NCtx = server.URL, 32768
	connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
	lookup := func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }
	fetch := tools.NewFetch(cfg.Tools.Fetch)
	toolset := tools.New(tools.NewReadFile(cfg.Tools.ReadFile), tools.NewShell(cfg.Shell), fetch, tools.NewWebSearch(fetch, cfg.Tools.WebSearch))
	bus := events.NewBus()
	runner := NewRunner(bus, toolset, &PromptRenderer{text: "System\n{{memory}}"}, lookup, func() config.Config { return cfg })
	runner.skills = catalog

	for _, fixture := range []string{
		"Find current evidence on district heat pumps from multiple outside sources.",
		"Compare published findings on district heat pumps.",
		"Condense this supplied excerpt into three points.",
		"Give the gist of only the material I pasted.",
		"Summarize the supplied excerpt and check one claim against independent sources.",
		"First distill these notes, then find current evidence for the last claim.",
		"Reply with a friendly greeting.",
		"Say hello in a sentence.",
	} {
		chat := &session.Session{ID: "routing", ConnectionID: connection.ID, Workspace: root, Runnable: true,
			ToolsEnabled: map[string]bool{"read_file": true, "shell": true, "fetch_url": true, "web_search": true}}
		chat.Append(events.Message{ID: "task", Role: "user", Content: fixture})
		if reason, detail, _ := runner.Run(t.Context(), chat, "routing"); reason != "done" {
			t.Fatalf("run for %q: %s %s", fixture, reason, detail)
		}
		var request offeredRequest
		select {
		case request = <-captured:
		default:
			t.Fatalf("missing request for %q", fixture)
		}
		if len(request.Messages) != 2 || request.Messages[1].Content != fixture || len(request.Tools) != 4 {
			t.Fatalf("unexpected request for %q: %d messages, %d tools", fixture, len(request.Messages), len(request.Tools))
		}
		system, _ := request.Messages[0].Content.(string)
		for _, intent := range []string{
			"Research outside sources or current facts. | Exclusion: Supplied-only summaries.",
			"Summarize supplied material faithfully. | Exclusion: Independent fact-finding.",
		} {
			if !strings.Contains(system, intent) {
				t.Errorf("request for %q lacks intact intent %q", fixture, intent)
			}
		}
		var effectTokens int
		for _, tool := range request.Tools {
			_, effect, ok := strings.Cut(tool.Function.Description, " Effects: ")
			if !ok || effect == "" {
				t.Errorf("%s has no effect in the wire request", tool.Function.Name)
			}
			effectTokens += estimatedTokenCount(" Effects: " + effect)
		}
		t.Logf("four offered effects: %d estimated tokens; full skill index: %d estimated tokens", effectTokens, estimatedTokenCount(catalog.Index("")))
	}
}

func TestSkillsMasterChangesTheNextRequestsForOnlyThatAgent(t *testing.T) {
	stub := newByteLimitStub(t, 1<<30)
	runner, chat, connection := byteLimitRunner(t, stub)
	cfg := runner.cfg()
	review := len(cfg.Agents)
	owner := config.NewAgentOwnerID()
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", OwnerID: owner, B: connection.ID, Toolset: []string{"read_file"}})
	runner.cfg = func() config.Config { return cfg }
	runner.prompt = &PromptRenderer{text: "Fixture base instructions\n{{memory}}"}
	runner.tools = tools.New(tools.NewReadFile(cfg.Tools.ReadFile))
	host := &profileSkillHost2u7{}
	runner.SetSkillHost(host)
	chat.AgentID, chat.OwnerID = "review", owner
	chat.ToolsEnabled["read_file"] = true
	chat.Append(events.Message{ID: "fixture-user", Role: "user", Content: "Check the supplied text."})
	check := func(id string, wantSkill bool) {
		t.Helper()
		if reason, detail, _ := runner.Run(t.Context(), chat, id); reason != "done" {
			t.Fatalf("run=%s %s", reason, detail)
		}
		hasSkill := strings.Contains(stub.last, "Review skill.")
		hasInstructions := strings.Contains(stub.last, "Fixture base instructions")
		hasTools := strings.Contains(stub.last, "read_file")
		if hasSkill != wantSkill || !hasInstructions || !hasTools {
			t.Fatalf("request: skill=%t want=%t instructions=%t tools=%t", hasSkill, wantSkill, hasInstructions, hasTools)
		}
	}
	check("r1", true)
	previous := len(host.seen)
	cfg.Agents[review].SkillsDisabled = true
	check("r2", false)
	if len(host.seen) != previous || cfg.AgentSkillsDisabled("agent_b") {
		t.Fatal("Skills off still scanned the catalog or changed another agent")
	}
	if received := runner.executeTool(t.Context(), chat, "r2", "fixture-read", "read_file", map[string]any{"path": "skill:/review/SKILL.md"}); received.OK || !strings.Contains(received.Content, config.SkillsDisabledMessage) {
		t.Fatalf("explicit tool read outcome: %+v", received)
	}
	if _, err := runner.QueueUser(t.Context(), chat, "Use the review skill."); err == nil || !strings.Contains(err.Error(), config.SkillsDisabledMessage) {
		t.Fatalf("explicit skill request error=%v", err)
	}
	chat.RequireScheduledSkills()
	if reason, detail, turns := runner.Run(session.WithScheduledRun(t.Context()), chat, "scheduled"); reason != "skills_disabled" || detail != config.SkillsDisabledMessage || turns != 0 {
		t.Fatalf("scheduled result=%s %q turns=%d", reason, detail, turns)
	}
	cfg.Agents[review].SkillsDisabled = false
	check("r3", true)
}
