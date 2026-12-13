package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/memory"
	"harness/internal/session"
)

type PromptRenderer struct {
	mu         sync.RWMutex
	path, text string

	delegate string
	folders  func() []config.TrustedFolder
	now      func() time.Time
}

func (r *PromptRenderer) calendarTime() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *PromptRenderer) SetTrustedFolders(folders func() []config.TrustedFolder) {
	r.mu.Lock()
	r.folders = folders
	r.mu.Unlock()
}

func (r *PromptRenderer) LoadDelegate(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("delegate prompt %s: %w", path, err)
	}
	r.mu.Lock()
	r.delegate = strings.TrimSpace(string(data))
	r.mu.Unlock()
	return nil
}

func LoadTemplate(path string) (*PromptRenderer, error) {
	r := &PromptRenderer{path: path}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}
func (r *PromptRenderer) Reload() error {
	data, err := os.ReadFile(r.path)
	if err != nil {
		return fmt.Errorf("system prompt %s: %w", r.path, err)
	}
	r.mu.Lock()
	r.text = string(data)
	r.mu.Unlock()
	return nil
}
func (r *PromptRenderer) Render(connection *config.Connection, s *session.Session, toolNames []string, memory string) string {
	return r.RenderMemoryParts(connection, s, toolNames, s.ProjectBlock, memory)
}
func (r *PromptRenderer) RenderParts(connection *config.Connection, s *session.Session, toolNames []string, project, memory string) string {
	return r.RenderMemoryParts(connection, s, toolNames, project, memory, "")
}

// RenderMemoryParts takes the memory layers as a list rather than as two named
// arguments: added a third, `machine`, and a list means a layer joins the
// prompt without every caller having to be told about it.
func (r *PromptRenderer) RenderMemoryParts(connection *config.Connection, s *session.Session, toolNames []string, project string, layers ...string) string {
	return r.RenderSkillParts(connection, s, toolNames, project, "", layers...)
}

// RenderSkillParts fills a prompt template. The placeholders a template may use
// are: {{date}} {{os_context}} {{folders}} {{workspace}} {{folder}} {{tools}}
// {{network_boundary}} {{media_capabilities}} {{agent}} {{project}} {{memory}}.
// This list lives here, not in prompts/system.md: a note in the template is
// filled in like everything else and sent to the model (item 34v).
func (r *PromptRenderer) RenderSkillParts(connection *config.Connection, s *session.Session, toolNames []string, project, skills string, layers ...string) string {
	return r.renderSkillPartsAt(r.calendarTime(), connection, s, toolNames, project, skills, layers...)
}

func (r *PromptRenderer) renderSkillPartsAt(at time.Time, connection *config.Connection, s *session.Session, toolNames []string, project, skills string, layers ...string) string {
	return r.renderRequestParts(EffectiveRequestFacts{At: at}, false, connection, s, toolNames, project, skills, layers...)
}

func (r *PromptRenderer) renderRequestParts(facts EffectiveRequestFacts, live bool, connection *config.Connection, s *session.Session, toolNames []string, project, skills string, layers ...string) string {
	r.mu.RLock()
	template := r.text
	delegate := r.delegate
	folders := r.folders
	r.mu.RUnlock()
	if s.Role == "e" && delegate != "" {
		template = delegate
	}
	if connection.SystemPromptOverride != "" && s.Role != "e" {
		template = connection.SystemPromptOverride
	}
	agentBlock := ""
	if addendum := strings.TrimSpace(s.AgentPrompt()); addendum != "" {
		// whose text this is, in the user's terms (item 34u).
		agentBlock = "BEGIN THE USER'S AGENT PROFILE\n" + addendum + "\nEND THE USER'S AGENT PROFILE"
	}
	if !strings.Contains(template, "{{agent}}") && agentBlock != "" {
		if strings.Contains(template, "{{project}}") {
			template = strings.Replace(template, "{{project}}", "{{agent}}\n{{project}}", 1)
		} else {
			template = strings.TrimRight(template, "\r\n") + "\n{{agent}}\n"
		}
	}
	workspace, _ := s.WorkspaceLocation()
	network, media := s.NetworkBoundary, s.MediaCapabilities
	if live {
		workspace, network, media = facts.Workspace, facts.Network, facts.Media
	}
	value := strings.ReplaceAll(template, "{{workspace}}", workspace)
	value = strings.ReplaceAll(value, "{{folder}}", workspace)
	folderText := "none yet"
	permittedText := "none"
	if folders != nil && (strings.Contains(template, "{{folders}}") || strings.Contains(template, "{{permitted_locations}}")) {
		entries := folders()
		if len(entries) > 0 {
			items := make([]string, 0, len(entries))
			for _, entry := range entries {
				items = append(items, filepath.Base(entry.Path)+" ("+entry.Path+")")
			}
			folderText = strings.Join(items, "; ")
			if permitted := promptPermittedLocations(workspace, entries); len(permitted) > 0 {
				permittedText = strings.Join(permitted, "; ")
			}
		}
	}
	value = strings.ReplaceAll(value, "{{folders}}", folderText)
	value = strings.ReplaceAll(value, "{{permitted_locations}}", permittedText)
	value = strings.ReplaceAll(value, "{{network_boundary}}", network)
	value = strings.ReplaceAll(value, "{{media_capabilities}}", media)
	value = strings.ReplaceAll(value, "{{tools}}", strings.Join(toolNames, ", "))
	value = strings.ReplaceAll(value, "{{agent}}", agentBlock)
	value = strings.ReplaceAll(value, "{{project}}", project)
	present := make([]string, 0, len(layers)+1)
	if trimmed := strings.TrimSpace(skills); trimmed != "" {
		present = append(present, trimmed)
	}
	if len(layers) > 0 {
		present = append(present, memoryPromptLine(layers[0]))
		if facts := memory.CurrentFactPrompt(strings.Join(layers, "\n")); facts != "" {
			present = append(present, facts)
		}
	}
	memory := strings.TrimSpace(strings.Join(present, "\n\n"))
	value = strings.ReplaceAll(value, "{{memory}}", memory)
	value = strings.ReplaceAll(value, "{{os_context}}", promptTimezone(facts.At))
	value = strings.ReplaceAll(value, "{{date}}", facts.At.Format(time.DateOnly))
	for _, name := range toolNames {
		if name == "recall" {
			value = strings.TrimRight(value, "\r\n") + "\n\nEarlier turns remain in this chat's record; use recall to search or read them."
			break
		}
	}
	if memory == "" && project == "" {
		value = strings.TrimRight(value, "\r\n")
	}
	return value
}

func promptTimezone(at time.Time) string {
	return at.Format("MST (UTC-07:00)")
}

func promptPermittedLocations(workspace string, entries []config.TrustedFolder) []string {
	seen := map[string]bool{promptLocationKey(workspace): true}
	var locations []string
	for _, entry := range entries {
		folder := strings.TrimSpace(entry.Path)
		key := promptLocationKey(folder)
		if folder == "" || seen[key] {
			continue
		}
		seen[key] = true
		pathText := strings.TrimRight(strings.ReplaceAll(folder, "\\", "/"), "/")
		label := pathText
		if slash := strings.LastIndexByte(pathText, '/'); slash >= 0 {
			label = pathText[slash+1:]
		}
		if strings.HasSuffix(label, ":") && len(label) == 2 {
			label = "Drive " + label
		}
		if label == "" {
			label = "Filesystem root"
		}
		locations = append(locations, label+" ("+folder+")")
	}
	return locations
}

func promptLocationKey(folder string) string {
	slashed := strings.ReplaceAll(strings.TrimSpace(folder), "\\", "/")
	clean := filepath.ToSlash(filepath.Clean(slashed))
	if strings.HasPrefix(slashed, "//") || len(slashed) > 1 && slashed[1] == ':' {
		return strings.ToLower(clean)
	}
	return clean
}

func memoryPromptLine(folderMemory string) string {
	count := 0
	for _, line := range strings.Split(folderMemory, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- ") {
			count++
		}
	}
	return fmt.Sprintf("This folder has %d saved notes; recall reads them.", count)
}
