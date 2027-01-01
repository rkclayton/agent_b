package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestPromptInspectionRetentionAtItsBound37u(t *testing.T) {
	var store promptInspectionStore
	chats := make([]*session.Session, len(store.entries)+1)
	started := time.Now()
	total := 0
	for index := range chats {
		chats[index] = &session.Session{ID: fmt.Sprintf("fixture-%d", index)}
		instructions := promptInspectionRedact(strings.Repeat("Fixture report context. ", 2400) + chats[index].ID)
		view := PromptInspection{Kind: "last_assembled", Instructions: instructions}
		for tool := range 20 {
			view.Tools = append(view.Tools, PromptInspectionTool{Name: fmt.Sprintf("fixture_tool_%d", tool), Description: strings.Repeat("Fixture argument description. ", 12)})
		}
		if index < len(store.entries) {
			wire, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			total += len(wire)
		}
		store.remember(chats[index], view)
	}
	if _, found := store.last(chats[0]); found {
		t.Fatal("the oldest snapshot survived past the retention bound")
	}
	if view, found := store.last(chats[len(chats)-1]); !found || !strings.Contains(view.Instructions, "display limit") {
		t.Fatal("the latest snapshot or its bounded display marker is missing")
	}
	t.Logf("%d retained snapshots hold %d encoded bytes at the display bound; fixture filled and rotated in %s", len(store.entries), total, time.Since(started))
}

func TestEffectivePromptReflectsSerializedOriginAndScope37u(t *testing.T) {
	for _, fixture := range []struct {
		name, origin, parent, grant, scope string
		scheduled                          bool
	}{
		{name: "desktop", scope: "Selected workspace"},
		{name: "phone", origin: "phone", scope: "Paired chat"},
		{name: "helper", parent: "fixture-parent", grant: "https://service.example.test", scope: "Helper"},
		{name: "scheduled", origin: "scheduled", scheduled: true, scope: "Unattended schedule"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			type capturedTool struct {
				Function struct{ Name, Description string }
			}
			captured := make(chan struct {
				Tools    []capturedTool
				Messages []llm.Message
			}, 8)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				var payload struct {
					Tools    []capturedTool
					Messages []llm.Message
				}
				if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				captured <- payload
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "Fixture complete."}, "finish_reason": "stop"}}})
			}))
			defer model.Close()
			cfg := config.Defaults(t.TempDir())
			cfg.Context.Accounting = "estimated"
			connection := cfg.Connections[0]
			connection.BaseURL, connection.Model = model.URL, "fixture-model"
			connection.Context.NCtx, connection.Context.ReserveOutput = 32768, 8192
			connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = true, true
			connection.Capabilities.OverflowBehavior = "error"
			runner := NewRunner(events.NewBus(),
				tools.New(tools.NewCallService(nil), tools.NewCronjob(nil)), &PromptRenderer{text: "Current date: {{date}}. {{agent}} {{project}}"},
				func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
			chat := &session.Session{
				ID: "fixture-" + fixture.name, Origin: fixture.origin, ParentSessionID: fixture.parent, ReadGrant: fixture.grant,
				Workspace: t.TempDir(), ConnectionID: connection.ID, Runnable: true, Unattended: fixture.scheduled,
				ToolsEnabled: map[string]bool{"call_service": true, "cronjob": fixture.parent == ""},
				ProjectBlock: "Private project fixture", PromptAddendum: "Private agent fixture",
			}
			if fixture.name == "desktop" {
				template, err := os.ReadFile("../../prompts/system.md")
				if err != nil {
					t.Fatal(err)
				}
				runner.prompt.text = string(template)
				chat.AgentID = cfg.DefaultAgentID()
				chat.Role = "b"
			}
			ctx := t.Context()
			if fixture.scheduled {
				ctx = session.WithScheduledRun(ctx)
			}
			if _, err := runner.AddUser(ctx, chat, "Run the fixture."); err != nil {
				t.Fatal(err)
			}
			if reason, detail, _ := runner.Run(ctx, chat, "fixture-run"); reason != "done" {
				t.Fatalf("%s: %s", reason, detail)
			}
			if len(captured) != 1 {
				t.Fatalf("expected one serialized model request, got %d", len(captured))
			}
			wire := <-captured
			assembled, err := runner.InspectPrompt(chat, "", "last")
			if err != nil {
				t.Fatal(err)
			}
			names := make([]string, len(wire.Tools))
			for index, tool := range wire.Tools {
				names[index] = tool.Function.Name
			}
			var offered []string
			for _, tool := range assembled.Tools {
				offered = append(offered, tool.Name)
			}
			system, _ := wire.Messages[0].Content.(string)
			if assembled.Scope != fixture.scope || !slices.Equal(names, offered) || !strings.Contains(system, "Private project fixture") ||
				strings.Contains(assembled.Instructions, "Private project fixture") || strings.Contains(assembled.Instructions, "Run the fixture.") {
				t.Fatalf("viewer and wire disagree for %s: %v / %v", fixture.name, names, offered)
			}
			if fixture.grant != "" && (!strings.Contains(system, "one destination-bound read grant") || strings.Contains(assembled.Instructions, "service.example.test")) {
				t.Fatal("helper grant scope is missing or exposed")
			}
			if fixture.scheduled && (slices.Contains(names, "cronjob") || !strings.Contains(system, "Approvals are unavailable")) {
				t.Fatal("unattended request described an unavailable tool or approval")
			}
			if fixture.name == "desktop" {
				preview, err := runner.InspectPrompt(chat, "", "preview")
				if err != nil {
					t.Fatal(err)
				}
				count, last := preview.Sections[0].Tokens, assembled.Sections[0].Tokens
				t.Logf("bundled preview %d, last %d", count, last)
				if count <= 0 || count*4 < last*3 || count*4 > last*5 {
					t.Errorf("bundled preview %d, last %d", count, last)
				}
				chat.ProjectBlock = strings.Repeat("Large project. ", 500)
				chat.PromptAddendum = strings.Repeat("Agent details. ", 500)
				larger, err := runner.InspectPrompt(chat, "", "preview")
				if err != nil || larger.Sections[0].Tokens != count || larger.Estimated <= preview.Estimated {
					t.Fatalf("preview counted other sections as bundled text: %v", err)
				}
			}
			other := &session.Session{ID: chat.ID}
			if _, err := runner.InspectPrompt(other, "", "last"); err == nil {
				t.Fatal("a different chat object received the historical request")
			}
			runner.ClearPromptInspections()
			if _, err := runner.InspectPrompt(chat, "", "last"); err == nil {
				t.Fatal("closing the active profile kept a readable historical request")
			}
		})
	}
}
