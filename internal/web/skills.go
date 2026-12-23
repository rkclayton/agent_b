package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/skills"
)

type skillRequest struct {
	Action, Name, Path string
	AgentID            string `json:"agent_id"`
	Enabled            bool
	Include            []string
}

type cachedSkillIndex struct {
	root, agentID, block string
	settings             map[string]skills.Setting
}

func (s *Server) skillState() []skills.Skill {
	list, _ := s.skillCatalog(s.ConfigSnapshot().DefaultAgentID())
	for index := range list {
		if flow := list[index].Capture; flow != nil && flow.Folder != "" {
			folder, err := os.Open(flow.Folder)
			if err == nil {
				_, err = folder.Readdirnames(1)
				_ = folder.Close()
			}
			if err != nil && !errors.Is(err, io.EOF) {
				list[index].CaptureError = "Folder unavailable. Check the path and permissions."
			}
		}
	}
	return list
}

func (s *Server) skillCatalog(agentID string) ([]skills.Skill, string) {
	root := s.profileRoot()
	s.mu.Lock()
	settings := s.agentSkillSettingsCopyLocked(agentID)
	s.mu.Unlock()
	list, block := skills.Scan(filepath.Join(root, "skills"), filepath.Join(root, "skill-state"), settings)
	if agent, ok := s.ConfigSnapshot().Agent(agentID); ok {
		_, ownedBlock := skills.OwnedCatalog(skills.OwnerRoot(s.agentSkillsBase(), agent.OwnerID))
		if ownedBlock != "" {
			block = strings.TrimSpace(block + "\n\n" + ownedBlock)
		}
	}
	s.mu.Lock()
	slot := s.nextSkillIndex
	for index, cached := range s.skillIndexes {
		if cached.root == root && cached.agentID == agentID {
			slot = index
			break
		}
	}
	s.skillIndexes[slot] = cachedSkillIndex{root, agentID, block, settings}
	if slot == s.nextSkillIndex {
		s.nextSkillIndex = (slot + 1) % len(s.skillIndexes)
	}
	s.mu.Unlock()
	return list, block
}

func (s *Server) CachedSkillIndex(agentID string) string {
	root := s.profileRoot()
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.agentSkillSettingsCopyLocked(agentID)
	for _, cached := range s.skillIndexes {
		if cached.root == root && cached.agentID == agentID && maps.EqualFunc(settings, cached.settings, func(left, right skills.Setting) bool {
			return left.Enabled == right.Enabled && left.Source == right.Source
		}) {
			return cached.block
		}
	}
	return ""
}

func (s *Server) Index(agentID string) string { _, block := s.skillCatalog(agentID); return block }

func (s *Server) agentSkillsBase() string {
	if s.memoryState == nil {
		return ""
	}
	return filepath.Join(s.memoryState.Dir(), "owners")
}

// ChangeAgentSkill operates on the chat owner's files, independent of the
// agent's current display name or the folder open in the chat.
func (s *Server) ChangeAgentSkill(ctx context.Context, chat *session.Session, action, name, text string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	owner := chat.OwnerIDCopy()
	profile, ok := s.ConfigSnapshot().AgentByOwnerID(owner)
	if !ok {
		return "", "", errors.New("this chat has no active agent")
	}
	if action == "propose_instructions" {
		result, err := s.proposeAgentInstructions(ctx, chat, *profile, text)
		return result, "", err
	}
	return s.changeOwnedSkill(ctx, owner, chat.ID, action, name, text)
}

func (s *Server) changeOwnedSkill(ctx context.Context, owner, chatID, action, name, text string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	root := skills.OwnerRoot(s.agentSkillsBase(), owner)
	s.mu.Lock()
	if _, ok := s.cfg.AgentByOwnerID(owner); !ok {
		s.mu.Unlock()
		return "", "", errors.New("this chat's agent was deleted")
	}
	var result, path, learned string
	var err error
	switch action {
	case "write":
		var change string
		change, err = skills.WriteOwned(root, name, text)
		if learned = "skill changed"; change == "Created" {
			learned = "skill added"
		}
		result, path = change+" skill "+name, filepath.Join(root, name, "SKILL.md")
	case "delete":
		err = skills.RemoveOwned(root, name)
		result, learned = "Deleted skill "+name, "skill removed"
	default:
		err = errors.New("expected write, delete, or propose_instructions")
	}
	s.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	s.Learned(owner, learned, name, chatID)
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
	return result, path, nil
}

// rules: Agent instructions proposal
func (s *Server) proposeAgentInstructions(ctx context.Context, chat *session.Session, shown config.Agent, text string) (string, error) {
	if s.runner == nil || len(text) > 64*1024 || strings.TrimSpace(text) == "" || text == shown.Prompt {
		return "", errors.New("provide different instructions up to 64 KiB")
	}
	run := chat.Snapshot().Run.RunID
	if run == "" {
		return "", errors.New("instruction edits need an active chat run")
	}
	args := map[string]any{"instruction_edit": true, "before": shown.Prompt, "after": text}
	approved, err := s.runner.Gate().WaitPolicyRequired(ctx, chat, run, "instruction-edit-"+run, "Edit agent instructions", args)
	if err != nil || !approved {
		return "Instruction change dismissed", err
	}
	if chat.OwnerIDCopy() != shown.OwnerID {
		return "", errors.New("this chat changed agents while the proposal was open")
	}
	s.mu.Lock()
	for index := range s.cfg.Agents {
		agent := &s.cfg.Agents[index]
		if agent.OwnerID != shown.OwnerID || agent.Prompt != shown.Prompt {
			continue
		}
		agent.Prompt = text
		if err := s.saveProfileConfig(*s.cfg); err != nil {
			agent.Prompt = shown.Prompt
			s.mu.Unlock()
			return "", err
		}
		updated, masked := *agent, s.cfg.Masked()
		s.mu.Unlock()
		if connection, ok := s.Connection(chat.Snapshot().ConnectionID); ok {
			chat.ApplyAgentConfig(updated.StableID(), updated, *connection)
			s.bus.Publish(events.New(events.SessionUpdated, chat.ID, run, map[string]any{"session_id": chat.ID}).WithSessionPrompt(text))
		}
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
		s.Learned(shown.OwnerID, "instructions applied", "by you, from its proposal", chat.ID)
		return "Applied agent instructions", nil
	}
	s.mu.Unlock()
	return "", errors.New("agent instructions changed while the proposal was open")
}

// agentSkillSettingsCopyLocked reads what agentSkillSettingsLocked would
// return without writing the configuration: a catalog read must not change
// the agents a masked copy shares with s.cfg.
func (s *Server) agentSkillSettingsCopyLocked(agentID string) map[string]config.SkillSetting {
	if agentID == "" {
		agentID = s.cfg.DefaultAgentID()
	}
	settings := s.cfg.Skills
	for _, agent := range s.cfg.Agents {
		if agent.StableID() == agentID && agent.Skills != nil {
			settings = agent.Skills
		}
	}
	if copied := maps.Clone(settings); copied != nil {
		return copied
	}
	return map[string]config.SkillSetting{}
}

func (s *Server) agentSkillSettingsLocked(agentID string) map[string]config.SkillSetting {
	if s.cfg.Skills == nil {
		s.cfg.Skills = map[string]config.SkillSetting{}
	}
	if agentID == "" {
		agentID = s.cfg.DefaultAgentID()
	}
	for index := range s.cfg.Agents {
		if s.cfg.Agents[index].StableID() == agentID {
			if s.cfg.Agents[index].Skills == nil {
				s.cfg.Agents[index].Skills = maps.Clone(s.cfg.Skills)
				if s.cfg.Agents[index].Skills == nil {
					s.cfg.Agents[index].Skills = map[string]config.SkillSetting{}
				}
			}
			return s.cfg.Agents[index].Skills
		}
	}
	return s.cfg.Skills
}

func (s *Server) skillsEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var request skillRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, 400, "invalid skill request", "skills")
		return
	}
	request.Action = strings.ToLower(strings.TrimSpace(request.Action))
	if strings.HasPrefix(request.Action, "owned-") {
		s.ownedSkillSettings(w, request)
		return
	}
	if request.Action == "master" {
		s.setAgentSkillsMaster(w, request.AgentID, request.Enabled)
		return
	}
	if request.AgentID == "" {
		request.AgentID = s.cfg.DefaultAgentID()
	}
	s.mu.Lock()
	settings := s.agentSkillSettingsLocked(request.AgentID)
	var err error
	var response any
	persist, publish := true, true
	switch request.Action {
	case "capture-pause":
		if !skills.ValidName(request.Name) {
			err = errors.New("invalid skill name")
			break
		}
		value, configured := settings[request.Name]
		if !configured {
			value.Enabled = true
		}
		value.CapturePaused = request.Enabled
		settings[request.Name] = value
	case "enable":
		if s.cfg.AgentSkillsDisabled(request.AgentID) {
			err = errors.New(config.SkillsDisabledMessage)
			break
		}
		value := settings[request.Name]
		value.Enabled = request.Enabled
		settings[request.Name] = value
	case "import":
		var value config.SkillSetting
		request.Path = normalizeSkillImportPath(request.Path)
		switch {
		case request.Path == "":
			err = errors.New(`skill path "(empty)" was not imported: enter a folder or ZIP path`)
		case pathInfoMissing(request.Path):
			err = fmt.Errorf("skill path %s was not imported: the path does not exist", request.Path)
		default:
			value, err = skills.Import(filepath.Join(s.profileRoot(), "skills"), request.Path, s.cfg.Tools.Attachments.MaxBytes)
			if errors.Is(err, os.ErrNotExist) {
				err = fmt.Errorf("skill path %s was not imported: SKILL.md is missing", request.Path)
			}
		}
		if err == nil {
			value.Enabled = true
			settings[value.Name] = value
			for index := range s.cfg.Agents {
				if s.cfg.Agents[index].StableID() != request.AgentID {
					if s.cfg.Agents[index].Skills == nil {
						s.cfg.Agents[index].Skills = maps.Clone(s.cfg.Skills)
					}
					other := s.cfg.Agents[index].Skills[value.Name]
					other.Enabled = false
					s.cfg.Agents[index].Skills[value.Name] = other
				}
			}
		}
	case "replace":
		if _, statErr := os.Stat(filepath.Join(s.profileRoot(), "skills", ".included", request.Name)); statErr == nil {
			err = fmt.Errorf("included skill %q cannot be replaced", request.Name)
			break
		}
		was := settings[request.Name]
		var value config.SkillSetting
		value, err = replaceSkill(filepath.Join(s.profileRoot(), "skills"), normalizeSkillImportPath(request.Path), request.Name, s.cfg.Tools.Attachments.MaxBytes)
		if err == nil {
			value.Enabled, value.Source, value.CapturePaused = was.Enabled, was.Source, was.CapturePaused
			settings[request.Name] = value
		}
	case "remove":
		included := filepath.Join(s.profileRoot(), "skills", ".included", request.Name)
		if _, statErr := os.Stat(included); statErr == nil {
			err = fmt.Errorf("included skill %q cannot be removed", request.Name)
			break
		}
		target := filepath.Join(s.profileRoot(), "skills", request.Name)
		if filepath.Base(target) != request.Name || !skills.ValidName(request.Name) {
			err = fmt.Errorf("invalid skill name %q", request.Name)
			break
		}
		err = os.RemoveAll(target)
		if err == nil {
			for index := range s.cfg.Agents {
				delete(s.cfg.Agents[index].Skills, request.Name)
			}
			delete(s.cfg.Skills, request.Name)
		}
	case "rescan":
	case "preview-folder":
		persist, publish = false, false
		response, err = s.discoverSkillFolder(normalizeSkillImportPath(request.Path))
	case "import-many":
		request.Path = normalizeSkillImportPath(request.Path)
		var preview skillFolderPreview
		preview, err = s.discoverSkillFolder(request.Path)
		if err == nil {
			wanted := map[string]bool{}
			for _, id := range request.Include {
				wanted[id] = true
			}
			for _, item := range preview.Rows {
				if err != nil || item.Kind != "skill" || !wanted[item.ID] {
					continue
				}
				var value config.SkillSetting
				if item.Existing {
					was := settings[item.Name]
					value, err = replaceSkill(filepath.Join(s.profileRoot(), "skills"), item.Path, item.Name, s.cfg.Tools.Attachments.MaxBytes)
					value.Enabled = was.Enabled
				} else {
					value, err = skills.Import(filepath.Join(s.profileRoot(), "skills"), item.Path, s.cfg.Tools.Attachments.MaxBytes)
					value.Enabled = true
				}
				if err == nil {
					settings[item.Name] = value
					if !item.Existing {
						s.disableSkillForOtherAgentsLocked(request.AgentID, item.Name)
					}
				}
			}
		}
	default:
		err = errors.New("skill action must be enable, import, replace, remove, rescan, preview-folder or import-many")
	}
	if err == nil && persist {
		err = s.saveProfileConfig(*s.cfg)
	}
	masked := s.cfg.Masked()
	s.mu.Unlock()
	if err != nil {
		writeError(w, 400, err.Error(), "skills")
		return
	}
	state, _ := s.skillCatalog(request.AgentID)
	if publish {
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked, "skills": state}))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "skills": state, "preview": response})
}

func (s *Server) ownedSkillSettings(w http.ResponseWriter, request skillRequest) {
	base := s.agentSkillsBase()
	s.mu.Lock()
	agent, ok := s.cfg.Agent(request.AgentID)
	if !ok {
		s.mu.Unlock()
		writeError(w, 404, "agent not found", "skills")
		return
	}
	root := skills.OwnerRoot(base, agent.OwnerID)
	var err error
	switch request.Action {
	case "owned-list":
	case "owned-delete":
		err = skills.RemoveOwned(root, request.Name)
	case "owned-share":
		shared := filepath.Join(s.profileRoot(), "skills")
		err = skills.ShareOwned(root, shared, request.Name)
	default:
		err = errors.New("unknown owned skill action")
	}
	s.mu.Unlock()
	if err != nil {
		writeError(w, 400, err.Error(), "skills")
		return
	}
	switch request.Action {
	case "owned-delete":
		s.Learned(agent.OwnerID, "skill removed", request.Name, "")
	case "owned-share":
		s.Learned(agent.OwnerID, "skill moved to shared", request.Name, "")
	}
	list, _ := skills.OwnedCatalog(root)
	writeJSON(w, 200, map[string]any{"owned_skills": list})
}

func (s *Server) setAgentSkillsMaster(w http.ResponseWriter, id string, enabled bool) {
	s.mu.Lock()
	if id == "" {
		id = s.cfg.DefaultAgentID()
	}
	for index, agent := range s.cfg.Agents {
		if agent.StableID() != id {
			continue
		}
		if agent.SkillsDisabled != !enabled {
			s.cfg.Agents[index].SkillsDisabled = !enabled
			var err error
			if s.profiles == nil {
				err = s.cfg.Save(s.configPath)
			} else {
				err = s.profiles.SaveActive()
			}
			if err != nil {
				s.cfg.Agents[index].SkillsDisabled = agent.SkillsDisabled
				s.mu.Unlock()
				writeError(w, http.StatusInternalServerError, err.Error(), "skills")
				return
			}
			if s.runner != nil {
				s.runner.InvalidateSkillCosts()
			}
		}
		masked := s.cfg.Masked()
		s.mu.Unlock()
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": enabled})
		return
	}
	s.mu.Unlock()
	writeError(w, http.StatusNotFound, "Agent not found", "agent_id")
}

func normalizeSkillImportPath(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
		value = value[1 : len(value)-1]
	}
	return value
}

func displaySkillPath(value string) string {
	value = normalizeSkillImportPath(value)
	if value == "" {
		return "(empty)"
	}
	return value
}

func pathInfoMissing(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

type skillFolderRow struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Reason      string `json:"reason"`
	Files       int    `json:"files"`
	Valid       bool   `json:"valid"`
	Existing    bool   `json:"existing"`
	Shipped     bool   `json:"shipped"`
	Included    bool   `json:"included"`
}
type skillFolderPreview struct {
	Rows []skillFolderRow `json:"rows"`
}

func (s *Server) disableSkillForOtherAgentsLocked(agentID, name string) {
	if agentID == "" {
		agentID = s.cfg.DefaultAgentID()
	}
	for index := range s.cfg.Agents {
		if s.cfg.Agents[index].StableID() == agentID {
			continue
		}
		settings := s.agentSkillSettingsLocked(s.cfg.Agents[index].StableID())
		value := settings[name]
		value.Enabled = false
		settings[name] = value
	}
}

func (s *Server) discoverSkillFolder(root string) (skillFolderPreview, error) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return skillFolderPreview{}, fmt.Errorf("skill folder was not found")
	}
	result := skillFolderPreview{Rows: []skillFolderRow{}}
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry == nil {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !strings.EqualFold(entry.Name(), "SKILL.md") {
			return nil
		}
		dir := filepath.Dir(path)
		item, _, files, inspectErr := skills.InspectSource(dir, s.cfg.Tools.Attachments.MaxBytes)
		row := skillFolderRow{Kind: "skill", Path: dir, Files: len(files), Valid: inspectErr == nil && item.Valid, Included: inspectErr == nil && item.Valid}
		if inspectErr != nil {
			row.Reason = inspectErr.Error()
		} else {
			row.Name, row.Description, row.Reason = item.Name, item.Description, item.Reason
		}
		if row.Name == "" {
			row.Name = filepath.Base(dir)
		}
		row.ID = "skill:" + row.Name
		if seen[row.ID] {
			return nil
		}
		seen[row.ID] = true
		_, userErr := os.Stat(filepath.Join(s.profileRoot(), "skills", row.Name))
		row.Existing = userErr == nil
		_, shippedErr := os.Stat(filepath.Join(s.profileRoot(), "skills", ".included", row.Name))
		row.Shipped = shippedErr == nil
		result.Rows = append(result.Rows, row)
		return nil
	})
	if err != nil {
		return skillFolderPreview{}, err
	}
	if len(result.Rows) == 0 {
		result.Rows = append(result.Rows, skillFolderRow{ID: "invalid", Kind: "invalid", Name: filepath.Base(root), Reason: "SKILL.md is missing"})
	}
	return result, nil
}

func (s *Server) Proposal(ctx context.Context, chat *session.Session, runID string) (string, error) {
	if role := chat.Snapshot().Role; role == "c" || role == "e" {
		return "", nil
	}
	messages := chat.MessagesCopy()
	if len(messages) > 0 && messages[len(messages)-1].Role == "assistant" {
		if source, ok := requestedSkillPath(messages[len(messages)-1].Content); ok {
			return s.proposeSkill(ctx, chat, runID, source)
		}
	}
	operatorRoot, err := s.ConfigSnapshot().ResolvedExchangeFolder()
	if err != nil {
		return "", err
	}
	root := filepath.Join(operatorRoot, "skills")
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, entry.Name(), "SKILL.md")); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.profileRoot(), "skills", entry.Name())); err == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.profileRoot(), "skills", ".included", entry.Name())); err == nil {
			continue
		}
		return s.proposeSkill(ctx, chat, runID, filepath.Join(root, entry.Name()))
	}
	return "", nil
}

var addSkillPattern = regexp.MustCompile(`(?i)^\s*add\s+(.+?)\s+as\s+a\s+skill[.!]?\s*$`)

func requestedSkillPath(text string) (string, bool) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	match := addSkillPattern.FindStringSubmatch(strings.TrimSpace(lines[len(lines)-1]))
	if len(match) != 2 {
		return "", false
	}
	value := strings.Trim(strings.TrimSpace(match[1]), `"'`)
	if !filepath.IsAbs(filepath.FromSlash(value)) {
		return "", false
	}
	return filepath.Clean(filepath.FromSlash(value)), true
}

func (s *Server) proposeSkill(ctx context.Context, chat *session.Session, runID, source string) (string, error) {
	item, body, files, err := skills.InspectSource(source, s.cfg.Tools.Attachments.MaxBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Sprintf("skill proposal refused: %s: SKILL.md is missing", displaySkillPath(source)), nil
		}
		return fmt.Sprintf("skill proposal refused: %s: %s", displaySkillPath(source), err), nil
	}
	if !item.Valid {
		return fmt.Sprintf("skill proposal refused: %s: %s", displaySkillPath(source), item.Reason), nil
	}
	root := filepath.Join(s.profileRoot(), "skills")
	if _, err := os.Stat(filepath.Join(root, ".included", item.Name)); !os.IsNotExist(err) {
		if err != nil {
			return fmt.Sprintf("skill proposal refused: included skill %q could not be checked: %s", item.Name, err), nil
		}
		return fmt.Sprintf("skill proposal refused: included skill %q cannot be replaced", item.Name), nil
	}
	_, statErr := os.Stat(filepath.Join(root, item.Name))
	replacing := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		return "skill proposal refused: " + statErr.Error(), nil
	}
	args := map[string]any{"skill_md": body, "files": files, "warnings": item.Warnings}
	cardName := "Add skill " + item.Name + "?"
	if replacing {
		cardName = "Replace skill " + item.Name + "?"
	}
	approved, err := s.runner.Gate().WaitPolicyRequired(ctx, chat, runID, "skill-proposal-"+item.Name, cardName, args)
	if err != nil || !approved {
		if err != nil {
			return "", err
		}
		return "skill proposal declined", nil
	}
	wasEnabled := true
	s.mu.Lock()
	if configured, ok := s.agentSkillSettingsLocked(chat.AgentID)[item.Name]; ok {
		wasEnabled = configured.Enabled
	}
	s.mu.Unlock()
	var setting skills.Setting
	if replacing {
		setting, err = replaceSkill(root, source, item.Name, s.cfg.Tools.Attachments.MaxBytes)
	} else {
		setting, err = skills.Import(root, source, s.cfg.Tools.Attachments.MaxBytes)
	}
	if err != nil {
		return "", err
	}
	setting.Enabled, setting.Source = wasEnabled, "added in chat from "+source
	s.mu.Lock()
	settings := s.agentSkillSettingsLocked(chat.AgentID)
	settings[item.Name] = setting
	if !replacing {
		s.disableSkillForOtherAgentsLocked(chat.AgentID, item.Name)
	}
	err = s.saveProfileConfig(*s.cfg)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if replacing {
		return "skill " + item.Name + " replaced", nil
	}
	return "skill " + item.Name + " added", nil
}

func replaceSkill(root, source, name string, max int64) (skills.Setting, error) {
	stage, err := os.MkdirTemp(root, ".replace-"+name+"-")
	if err != nil {
		return skills.Setting{}, err
	}
	defer os.RemoveAll(stage)
	setting, err := skills.Import(stage, source, max)
	if err != nil {
		return skills.Setting{}, err
	}
	destination := filepath.Join(root, name)
	backup := filepath.Join(stage, ".previous")
	if err = os.Rename(destination, backup); err != nil {
		return skills.Setting{}, err
	}
	if err = os.Rename(filepath.Join(stage, name), destination); err != nil {
		if restoreErr := os.Rename(backup, destination); restoreErr != nil {
			return skills.Setting{}, fmt.Errorf("replace failed: %v; restoring previous skill failed: %v", err, restoreErr)
		}
		return skills.Setting{}, err
	}
	return setting, nil
}

func (s *Server) Read(path, agentID string) {
	root := filepath.Join(s.profileRoot(), "skills")
	rel, err := filepath.Rel(root, filepath.FromSlash(skills.ResolveIndexPath(root, path)))
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	name := parts[0]
	if name == ".included" && len(parts) > 1 {
		name = parts[1]
	}
	s.mu.Lock()
	settings := s.agentSkillSettingsLocked(agentID)
	value, configured := settings[name]
	if !configured {
		value.Enabled = true
	}
	value.LastRead = time.Now().UTC().Format(time.RFC3339)
	settings[name] = value
	_ = s.saveProfileConfig(*s.cfg)
	s.mu.Unlock()
}
