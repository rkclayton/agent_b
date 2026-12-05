package tools

import (
	"context"
	"fmt"
	"strings"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
)

// Remember saves a scoped note within the memory layer's file budget.
// A note may name an existing entry to replace in the same write.
type Remember struct {
	memory *memory.Manager
	bus    *events.Bus
	cfg    func() config.Config
}

func NewRemember(manager *memory.Manager, bus *events.Bus) *Remember {
	return &Remember{memory: manager, bus: bus}
}

// SetConfig gives the tool the layer budget. Without it the budget is the
// package default, which is what a caller that does not configure gets.
func (r *Remember) SetConfig(cfg func() config.Config) { r.cfg = cfg }

func (*Remember) Name() string { return "remember" }
func (*Remember) Description() string {
	return "Save one durable fact for a future chat that will use it. Call recall first. Give a subject and a short fact key. To correct an existing fact, pass its reference from recall and its scope. Use scope user for facts, preferences and reply style, shared across profiles unless this agent is private. Other scopes: repository (project), environment (machine). For multiple projects, pass the folder or name as project. A distinctive replaces string still updates a legacy note in the default layer. Never save transient state."
}
func (*Remember) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"note":      map[string]any{"type": "string"},
			"scope":     map[string]any{"type": "string", "enum": []string{"user", "repository", "environment"}},
			"replaces":  map[string]any{"type": "string"},
			"project":   map[string]any{"type": "string"},
			"subject":   map[string]any{"type": "string", "description": "Group, such as Gateway."},
			"fact":      map[string]any{"type": "string", "description": "Stable fact key within the subject, such as Address."},
			"reference": map[string]any{"type": "string", "description": "Exact reference returned by recall; updates its owning store."},
		},
		"required": []string{"note", "scope"},
	}
}

// layerFor is (b)'s routing: user and environment are about the user and
// the machine, so they follow the agent everywhere; repository is about this
// project, so it follows the folder. A repository note with no folder in scope
// falls to the agent layer, which is the existing rule and is kept.
func layerFor(scope string) string {
	if scope == "repository" {
		return "folder"
	}
	return "agent"
}

func (r *Remember) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	note, _ := args["note"].(string)
	if strings.TrimSpace(note) == "" {
		return "", fmt.Errorf("note is empty")
	}
	// an unscoped note is REFUSED. The scope is the model saying what kind
	// of fact this is, and guessing it for them is how the folder layer filled
	// up with facts about the operator.
	scope := strings.ToLower(strings.TrimSpace(stringValue(args["scope"], "")))
	switch scope {
	case "user", "repository", "environment":
	case "":
		return "error: scope is required: user, repository, or environment", nil
	default:
		return fmt.Sprintf("error: scope %q is not one of user, repository or environment", scope), nil
	}
	target := layerFor(scope)
	path := ""
	reference := strings.TrimSpace(stringValue(args["reference"], ""))
	if reference != "" {
		var err error
		path, err = r.memory.ReferencePath(s.AgentID, s.Workspace, reference)
		if err != nil {
			return "", err
		}
		target = "agent"
		if path != r.memory.SharedPath() && path != r.memory.ProfileNotesPath() && path != r.memory.TargetPath(s.AgentID) {
			target = "folder"
		}
	} else if r.memory.TargetPath(s.AgentID) != r.memory.SharedPath() {
		target, path = "agent", r.memory.TargetPath(s.AgentID)
	}
	if target == "folder" && path == "" {
		folder, choices := s.MemoryProject(stringValue(args["project"], ""))
		if folder == "" {
			if len(choices) == 0 {
				return "error: repository note refused: no project is in scope", nil
			}
			return "error: repository note refused: name one project: " + strings.Join(choices, ", "), nil
		}
		resolved, err := r.memory.FolderPath(folder)
		if err != nil {
			return "", err
		}
		path = resolved
	}
	if target == "agent" && path == "" {
		path = r.memory.TargetPath(s.AgentID)
		if scope == "environment" {
			path = r.memory.ProfileNotesPath()
		}
	}
	write := memory.Write{
		Note:            note,
		Scope:           scope,
		Replaces:        stringValue(args["replaces"], ""),
		Subject:         strings.TrimSpace(stringValue(args["subject"], "")),
		Fact:            strings.TrimSpace(stringValue(args["fact"], "")),
		Reference:       reference,
		Run:             s.Run.LastRunID,
		Chat:            s.ID,
		Turn:            s.Run.Turn,
		UntrustedInTurn: s.UntrustedInTurn(),
		Budget:          r.budget(),
	}
	duplicate, dropped, err := r.memory.WriteNoteResult(path, write)
	if err != nil {
		return "", err
	}
	if duplicate {
		if reference != "" {
			return "ok: the fact already has that value", nil
		}
		return "ok: already noted", nil
	}
	replaced := ""
	if strings.TrimSpace(write.Replaces) != "" {
		replaced = " Replaced: " + firstWords(write.Replaces, 8) + "."
	}
	trimmed := ""
	if dropped == 1 {
		trimmed = " Dropped 1 oldest note."
	} else if dropped > 1 {
		trimmed = fmt.Sprintf(" Dropped %d oldest notes.", dropped)
	}
	r.bus.Publish(events.New(events.MemoryNoted, s.ID, s.Run.LastRunID, map[string]any{
		"note": note, "path": path, "target": target, "agent_id": s.AgentID,
		// the transcript row shows scope and whether it replaced.
		"scope": scope, "replaced": reference != "" || strings.TrimSpace(write.Replaces) != "", "replaced_note": firstWords(write.Replaces, 8),
		"untrusted_in_turn": write.UntrustedInTurn,
	}))
	if reference != "" {
		return fmt.Sprintf("ok: updated the existing %s fact", scope), nil
	}
	return fmt.Sprintf("ok: noted as %s; active next session.%s%s", scope, replaced, trimmed), nil
}

func firstWords(value string, count int) string {
	words := strings.Fields(value)
	if len(words) > count {
		words = words[:count]
	}
	return strings.Join(words, " ")
}

// budget is the per-layer file budget retained under its compatible key.
func (r *Remember) budget() int {
	if r.cfg == nil {
		return 0
	}
	return r.cfg().Memory.MaxTokens
}
