package agent

import (
	"encoding/json"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
	"strings"
	"testing"
	"time"
)

func TestOpeningPromptIndependentOfChat(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Agents[0].B = cfg.Connections[0].ID
	cfg.Agents[0].Prompt = "Private profile"
	cfg.Agents[0].Toolset = []string{"read_file"}
	renderer := &PromptRenderer{text: "Shared opening {{agent}} {{project}} {{memory}} {{workspace}} {{tools}}", now: func() time.Time { return time.Unix(1000, 0) }}
	runner := NewRunner(events.NewBus(), tools.New(tools.NewReadFile(cfg.Tools.ReadFile)), renderer, cfg.Connection, func() config.Config { return cfg })
	var first string
	for _, name := range []string{"first", "second"} {
		chat := &session.Session{ID: name, Role: "b", AgentID: "agent_b", ConnectionID: cfg.Connections[0].ID, Workspace: "Private folder " + name, ProjectBlock: "Private project " + name, PromptAddendum: "Private agent " + name, MemoryBlock: "Private memory " + name, ToolsEnabled: map[string]bool{"read_file": true}}
		chat.Append(events.Message{Role: "user", Content: "Private question"})
		view, err := runner.InspectPrompt(chat, "", "opening")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(view)
		if first != "" && string(data) != first {
			t.Error("opening prompt differed by selected chat")
		}
		first = string(data)
		if strings.Contains(first, "Private") || !strings.Contains(view.Instructions, "Shared opening") || len(view.Tools) != 1 || view.Sections[0].Tokens <= 0 {
			t.Error("wrong instructions or tools")
		}
		for _, section := range view.Sections {
			if section.Name != "Instructions" && section.Name != "Capability guidance" {
				t.Error(section.Name)
			}
		}
	}
}
