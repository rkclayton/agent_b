package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/session"
)

const promptInspectionTextLimit = 48 << 10

type PromptInspection struct {
	Kind         string                    `json:"kind"`
	Assembled    time.Time                 `json:"assembled"`
	Agent        string                    `json:"agent"`
	Model        string                    `json:"model"`
	Provider     string                    `json:"provider"`
	Role         string                    `json:"role"`
	Scope        string                    `json:"scope"`
	Identity     string                    `json:"identity"`
	Approval     string                    `json:"approval"`
	Instructions string                    `json:"instructions"`
	Sections     []PromptInspectionSection `json:"sections"`
	Tools        []PromptInspectionTool    `json:"tools"`
	Skills       string                    `json:"skills,omitempty"`
	SkillsState  string                    `json:"skills_state"`
	Estimated    int                       `json:"estimated_tokens"`
	Measured     int                       `json:"measured_tokens,omitempty"`
}

type PromptInspectionSection struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Tokens int    `json:"estimated_tokens"`
}

type PromptInspectionTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Schema      string `json:"schema"`
	Tokens      int    `json:"estimated_tokens"`
}

type promptInspectionEntry struct {
	chat *session.Session
	view PromptInspection
}

type promptInspectionStore struct {
	mu      sync.Mutex
	entries [16]promptInspectionEntry
	next    int
}

func (s *promptInspectionStore) last(chat *session.Session) (PromptInspection, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.entries {
		if entry.chat == chat && chat != nil {
			return entry.view, true
		}
	}
	return PromptInspection{}, false
}

func (s *promptInspectionStore) remember(chat *session.Session, view PromptInspection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index, entry := range s.entries {
		if entry.chat == chat {
			s.entries[index].view = view
			return
		}
	}
	s.entries[s.next] = promptInspectionEntry{chat: chat, view: view}
	s.next = (s.next + 1) % len(s.entries)
}

func (s *promptInspectionStore) measured(chat *session.Session, promptTokens int) {
	if promptTokens <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index, entry := range s.entries {
		if entry.chat == chat {
			s.entries[index].view.Measured = promptTokens
			return
		}
	}
}

func (r *Runner) ClearPromptInspections() {
	r.promptViews.mu.Lock()
	defer r.promptViews.mu.Unlock()
	clear(r.promptViews.entries[:])
	r.promptViews.next = 0
}

var promptInspectionPrivateText = regexp.MustCompile(`(?i)(?:https?://|[a-z]:[\\/]|\\\\)[^\s"'<>]+|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|[\w.+-]+@[\w.-]+|\b(?:sk|ghp|xox[bpars])[-_][\w-]{8,}\b`)

func promptInspectionRedact(text string) string {
	text = promptInspectionPrivateText.ReplaceAllString(text, "[redacted]")
	if len(text) <= promptInspectionTextLimit {
		return text
	}
	end := promptInspectionTextLimit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "\n[Additional text omitted at the display limit.]"
}

func inspectionEstimate(text string) int {
	return estimateChars(float64(utf8.RuneCountInString(text))*1.1, 3.6)
}

func redactSchemaValue(value any) any {
	switch value := value.(type) {
	case string:
		return promptInspectionRedact(value)
	case map[string]any:
		for key, field := range value {
			value[key] = redactSchemaValue(field)
		}
	case []any:
		for index, item := range value {
			value[index] = redactSchemaValue(item)
		}
	}
	return value
}

func inspectionTool(schema any) PromptInspectionTool {
	entry, _ := schema.(map[string]any)
	function, _ := entry["function"].(map[string]any)
	name, _ := function["name"].(string)
	description, _ := function["description"].(string)
	parameters, _ := json.Marshal(function["parameters"])
	var redacted any
	_ = json.Unmarshal(parameters, &redacted)
	redacted = redactSchemaValue(redacted)
	parametersDisplay, _ := json.MarshalIndent(redacted, "", "  ")
	wire, _ := json.Marshal(schema)
	total := inspectionEstimate(string(wire))
	return PromptInspectionTool{Name: name, Description: promptInspectionRedact(description), Schema: string(parametersDisplay), Tokens: total}
}

func (r *Runner) inspection(chat *session.Session, connection *config.Connection, capabilities effectiveRequestCapabilities, system, guidance, skills string, budget events.Budget, mode string, skillsDisabled bool) PromptInspection {
	facts := capabilities.EffectiveRequestFacts
	estimatedSystem := inspectionEstimate(system)
	view := PromptInspection{
		Kind: mode, Assembled: facts.At, Agent: chat.AgentName, Model: promptInspectionRedact(connection.Model),
		Provider: connectionKind(connection) + " " + connection.Protocol,
		Role:     chat.Role, Scope: "Selected workspace", Identity: string(facts.Identity), Approval: facts.Approval,
		Estimated: budget.UsedEst, Measured: budget.UsedMeasured,
	}
	switch {
	case chat.ID == "":
		view.Scope = "Agent preview"
	case facts.Scheduled && facts.Unattended:
		view.Scope = "Unattended schedule"
	case facts.Scheduled:
		view.Scope = "Attended schedule"
	case facts.Helper:
		view.Scope = "Helper"
	case chat.Origin == "phone":
		view.Scope = "Paired chat"
	}
	workspaceMemory, agentMemory := chat.WorkspaceMemory(), chat.AgentMemory()
	memoryFacts := memory.CurrentFactPrompt(workspaceMemory + "\n" + agentMemory)
	section := func(name, source, original, visible string) {
		if original == "" {
			return
		}
		view.Sections = append(view.Sections, PromptInspectionSection{Name: name, Source: source, Tokens: inspectionEstimate(original)})
		if visible != "" {
			system = strings.ReplaceAll(system, original, visible)
		}
	}
	if connection.SystemPromptOverride != "" && chat.Role != "e" {
		view.Sections = append(view.Sections, PromptInspectionSection{Name: "Instructions", Source: "Model override", Tokens: inspectionEstimate(system)})
		system = "[Model override omitted because it can contain private instructions.]"
		if guidance != "" {
			system += "\n\n" + guidance
		}
	} else {
		tokens, recorded := budget.Categories["system"]
		if !recorded && mode == "preview" {
			// Render only the bundle. Profile, project, memory, skills and
			// capability guidance have their own inspection rows.
			base := chat.PromptPreviewCopy()
			base.PromptAddendum = ""
			tokens = inspectionEstimate(r.prompt.renderRequestParts(facts, true, connection, base, capabilities.names, "", ""))
		}
		view.Sections = append(view.Sections, PromptInspectionSection{Name: "Instructions", Source: "Bundled prompt", Tokens: tokens})
	}
	section("Agent instructions", "Agent profile", strings.TrimSpace(chat.AgentPrompt()), "[Private agent instructions omitted.]")
	section("Project instructions", "Selected workspace", chat.ProjectBlock, "[Private project instructions omitted.]")
	if mode != "opening" {
		section("Workspace memory", "Selected workspace", memoryPromptLine(workspaceMemory), "[Private workspace memory omitted.]")
	}
	section("Agent and workspace facts", "Retained memory", memoryFacts, "[Private retained facts omitted.]")
	if facts.Workspace != "" {
		system = strings.ReplaceAll(system, facts.Workspace, "[selected workspace]")
	}
	view.Instructions = promptInspectionRedact(system)
	view.Skills = promptInspectionRedact(skills)
	switch {
	case skillsDisabled:
		view.Skills, view.SkillsState = "", "Off"
	case skills == "":
		view.SkillsState = "No index in memory"
	default:
		view.SkillsState = "Index from assembled context"
	}
	section("Skill index", "Active skills", skills, "")
	section("Capability guidance", "Effective runtime settings", guidance, "")
	view.Tools = make([]PromptInspectionTool, 0, len(capabilities.schemas))
	for _, schema := range capabilities.schemas {
		view.Tools = append(view.Tools, inspectionTool(schema))
	}
	if mode == "preview" || mode == "opening" {
		view.Estimated = estimatedSystem
		for _, tool := range view.Tools {
			view.Estimated += tool.Tokens
		}
	}
	return view
}

// openingPrompt uses a fresh session and only the bundled template. In particular
// it must never consult a selected chat, trusted folders or a model override.
func (r *Runner) openingPrompt() (PromptInspection, error) {
	settings := r.cfg()
	id := "agent_b"
	profile, ok := settings.Agent(id)
	if !ok {
		id = settings.DefaultAgentID()
		profile, ok = settings.Agent(id)
	}
	if !ok {
		return PromptInspection{}, errors.New("The default agent is unavailable.")
	}
	chat := &session.Session{Role: "b", AgentID: id, ToolsEnabled: make(map[string]bool)}
	for _, name := range profile.Toolset {
		chat.ToolsEnabled[name] = true
	}
	var model config.Connection
	if connection, ok := settings.AgentConnection(id, "b"); ok && connection != nil {
		model = *connection
	}
	model.SystemPromptOverride = ""
	caps := r.effectiveRequestCapabilities(context.Background(), chat, &model, settings, false, false)
	r.prompt.mu.RLock()
	renderer := PromptRenderer{text: r.prompt.text}
	r.prompt.mu.RUnlock()
	system := renderer.renderRequestParts(caps.EffectiveRequestFacts, true, &model, chat, caps.names, "", "")
	budget := events.Budget{Categories: map[string]int{"system": inspectionEstimate(system)}}
	if caps.guidance != "" {
		system += "\n\n" + caps.guidance
	}
	view := r.inspection(chat, &model, caps, system, caps.guidance, "", budget, "opening", true)
	view.Assembled = time.Time{}
	return view, nil
}

// InspectPrompt never starts a run and requires only the in-memory chat and settings.
func (r *Runner) InspectPrompt(original *session.Session, agentID, mode string) (PromptInspection, error) {
	if r.prompt == nil {
		return PromptInspection{}, errors.New("Prompt inspection is unavailable.")
	}
	if mode == "opening" {
		return r.openingPrompt()
	}
	last, hasLast := r.promptViews.last(original)
	if mode == "last" {
		if hasLast && agentID == "" {
			return last, nil
		}
		return PromptInspection{}, errors.New("No assembled request for the selected chat in memory.")
	}
	settings := r.cfg()
	chat := &session.Session{Role: "b"}
	if original != nil {
		chat = original.PromptPreviewCopy()
	}
	if agentID == "" {
		agentID = chat.AgentID
	}
	if agentID == "" {
		agentID = settings.DefaultAgentID()
	}
	profile, found := settings.Agent(agentID)
	if !found {
		return PromptInspection{}, errors.New("The requested agent is unavailable.")
	}
	connection, ok := settings.AgentConnection(agentID, chat.Role)
	if original != nil && agentID == chat.AgentID && chat.ConnectionID != "" {
		connection, ok = r.connection(chat.ConnectionID)
	} else {
		chat.AgentID, chat.AgentName, chat.PromptAddendum = agentID, profile.Name, profile.Prompt
		chat.ToolsEnabled = make(map[string]bool, len(profile.Toolset))
		for _, name := range profile.Toolset {
			chat.ToolsEnabled[name] = true
		}
		chat.AgentMemoryBlock = ""
	}
	if !ok || connection == nil {
		return PromptInspection{}, errors.New("The selected agent has no available model.")
	}
	model := connectionWithProfileThinking(*connection, *profile)
	capabilities := r.effectiveRequestCapabilities(context.Background(), chat, &model, settings, chat.Origin == "scheduled", false)
	disabled := settings.AgentSkillsDisabled(agentID)
	skillIndex := ""
	if catalog, ok := r.skills.(interface{ CachedSkillIndex(string) string }); ok && !disabled {
		skillIndex = catalog.CachedSkillIndex(agentID)
	}
	system := r.prompt.renderRequestParts(capabilities.EffectiveRequestFacts, true, &model, chat, capabilities.names,
		chat.ProjectBlock, skillIndex, chat.WorkspaceMemory(), chat.AgentMemory())
	guidance := capabilities.guidance
	if guidance != "" {
		system += "\n\n" + guidance
	}
	return r.inspection(chat, &model, capabilities, system, guidance, skillIndex, events.Budget{}, "preview", disabled), nil
}
