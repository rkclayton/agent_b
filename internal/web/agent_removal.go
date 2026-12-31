package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/skills"
)

type removalChat struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Shared   bool   `json:"shared"`
	Kept     string `json:"kept,omitempty"`
	revision chatRevision
}
type chatRevision struct {
	Size     int64
	Modified int64
}

func removalRevision(path string) (chatRevision, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return chatRevision{}, err
	}
	if !info.Mode().IsRegular() {
		return chatRevision{}, errors.New("chat journal is not a regular file")
	}
	return chatRevision{info.Size(), info.ModTime().UnixNano()}, nil
}

type agentRemoval struct {
	Notes        int           `json:"notes"`
	Records      int           `json:"records"`
	Own          int           `json:"own"`
	Shared       int           `json:"shared"`
	Skills       int           `json:"skills"`
	Stats        bool          `json:"stats"`
	Chats        []removalChat `json:"chats"`
	Token        string        `json:"token"`
	Running      []string      `json:"running,omitempty"`
	Dependencies []string      `json:"dependencies,omitempty"`
	ownerID      string
	files        memory.OwnedAgentFiles
}

func (s *Server) phoneHasChat(id string) bool {
	s.brokerMu.RLock()
	b, ok := s.broker.(interface{ phoneHasChat(string) bool })
	s.brokerMu.RUnlock()
	return ok && b.phoneHasChat(id)
}
func (s *Server) removalInventory(ctx context.Context, id string) (agentRemoval, error) {
	var data agentRemoval
	cfg := s.ConfigSnapshot()
	a, ok := cfg.Agent(id)
	if !ok || id != a.StableID() || id == "agent_b" {
		return data, errors.New("select a removable agent")
	}
	if !config.ValidAgentOwnerID(a.OwnerID) {
		return data, errors.New("agent identity unavailable")
	}
	data.ownerID = a.OwnerID
	var err error
	data.Skills = len(a.Skills)
	if s.statsState != nil {
		data.Stats, err = s.statsState.HasLedger(a.OwnerID)
		if err != nil {
			return data, err
		}
	}
	if s.memoryState != nil {
		data.files, err = s.memoryState.OwnedAgentFiles(id)
		if err != nil {
			return data, err
		}
		data.Notes, data.Records = data.files.Notes, data.files.Records
	}
	if s.writers != nil {
		paths, err := s.writers.DurableChatPaths()
		if err != nil {
			return data, err
		}
		managed, err := chatstore.New(s.writers.ChatDir()).Scan()
		if err != nil {
			return data, err
		}
		names := map[string]string{}
		for _, e := range managed {
			names[e.Metadata.ID] = e.Metadata.Label
		}
		running := map[string]bool{}
		if s.registry != nil {
			for _, e := range s.registry.ListEntries() {
				names[e.ID] = e.Label
				running[e.ID] = e.IsRunning()
			}
		}
		for _, path := range paths {
			chat := strings.TrimSuffix(filepath.Base(path), ".jsonl")
			title, present := names[chat]
			if !present {
				continue
			}
			revision, err := removalRevision(path)
			if err != nil {
				return data, err
			}
			own, shared := false, false
			_, known, err := s.writers.PastChatMatch(ctx, chat, "", "", func(owner string) bool {
				if owner == a.OwnerID {
					own = true
				} else {
					shared = true
				}
				return true
			})
			if err != nil {
				return data, err
			}
			if !known || !own {
				continue
			}
			current, err := removalRevision(path)
			if err != nil {
				return data, err
			}
			protected := ""
			if running[chat] {
				protected = "running"
			} else if s.phoneHasChat(chat) {
				protected = "open on paired phone"
			}
			if protected != "" {
				revision = chatRevision{}
			} else if current != revision {
				return data, errors.New("chat changed during count")
			}
			row := removalChat{ID: chat, Title: title, Shared: shared, Kept: protected, revision: revision}
			if shared {
				data.Shared++
			} else {
				data.Own++
			}
			data.Chats = append(data.Chats, row)
		}
	}
	sort.Slice(data.Chats, func(i, j int) bool { return data.Chats[i].ID < data.Chats[j].ID })
	data.Running, data.Dependencies = s.agentRemovalDependencies(cfg, *a, data.Chats)
	revisions := make([]chatRevision, len(data.Chats))
	for i, row := range data.Chats {
		revisions[i] = row.revision
	}
	raw, err := json.Marshal([]any{s.profileRoot(), id, a, data, revisions, data.files.Fingerprint()})
	if err != nil {
		return data, err
	}
	data.Token = fmt.Sprintf("%x", sha256.Sum256(raw))
	return data, nil
}

func (s *Server) agentRemovalDependencies(cfg config.Config, target config.Agent, chats []removalChat) ([]string, []string) {
	id := target.StableID()
	assigned := map[string]string{}
	var running, dependencies []string
	for _, chat := range chats {
		if !chat.Shared {
			assigned[chat.ID] = chat.Title
		}
	}
	if s.registry != nil {
		for _, chat := range s.registry.ListEntries() {
			if chat.AgentID == id {
				assigned[chat.ID] = chat.Label
				if chat.IsRunning() {
					running = append(running, chat.ID)
				}
			} else {
				delete(assigned, chat.ID)
			}
		}
	}
	s.agentNet.mu.Lock()
	for chat, letters := range s.agentNet.waiting {
		if title, ok := assigned[chat]; ok {
			for _, letter := range letters {
				dependencies = append(dependencies, fmt.Sprintf("Job waiting from %s in %s.", letter.mail.From, title))
			}
		}
	}
	for _, run := range s.agentNet.runs {
		if title, ok := assigned[run.chat]; ok {
			dependencies = append(dependencies, fmt.Sprintf("Job from %s in %s.", run.mail.From, title))
		}
	}
	s.agentNet.mu.Unlock()
	if s.runner != nil {
		for _, grant := range s.runner.Gate().StandingGrants() {
			parts := strings.Split(grant.ID, "|")
			if grant.Kind != "agent" || len(parts) != 3 || (parts[1] != id && parts[2] != id) {
				continue
			}
			from, to := grant.Subject, strings.TrimPrefix(grant.Tool, "agent job to ")
			if agent, ok := cfg.Agent(parts[1]); ok {
				from = agent.Name
			}
			if agent, ok := cfg.Agent(parts[2]); ok {
				to = agent.Name
			}
			dependencies = append(dependencies, fmt.Sprintf("Always allow jobs from %s to %s.", from, to))
		}
	}
	names := []string{target.Name, id}
	names = append(names, target.PreviousNames...)
	for i, name := range names {
		names[i] = regexp.QuoteMeta(name)
	}
	mentions := regexp.MustCompile(`(?i)(^|[^\pL\pN_])(?:` + strings.Join(names, "|") + `)($|[^\pL\pN_])`)
	if s.schedules != nil {
		for _, job := range s.schedules.Jobs() {
			usesAgent := false
			for _, ref := range []*cron.ChatRef{job.Owner, job.RetainedChat} {
				if ref != nil {
					if _, ok := assigned[ref.ID]; ok {
						dependencies = append(dependencies, fmt.Sprintf("Scheduled job %s uses this agent's chat.", job.Name))
						usesAgent = true
						break
					}
				}
			}
			if !usesAgent && mentions.MatchString(job.Prompt) {
				dependencies = append(dependencies, fmt.Sprintf("Scheduled job %s mentions this agent.", job.Name))
			}
		}
	}
	shared, _ := skills.Scan(filepath.Join(s.profileRoot(), "skills"), "", nil)
	for _, skill := range shared {
		if skillMentionsAgent(skill.Path, mentions) {
			dependencies = append(dependencies, fmt.Sprintf("Shared skill %s mentions this agent.", skill.Name))
		}
	}
	for _, owner := range cfg.Agents {
		owned, _ := skills.OwnedCatalog(skills.OwnerRoot(s.agentSkillsBase(), owner.OwnerID))
		for _, skill := range owned {
			if owner.StableID() == id {
				dependencies = append(dependencies, fmt.Sprintf("Own skill %s belongs to this agent.", skill.Name))
			}
			if skillMentionsAgent(skill.Path, mentions) {
				dependencies = append(dependencies, fmt.Sprintf("Skill %s of %s mentions this agent.", skill.Name, owner.Name))
			}
		}
	}
	for _, entry := range s.agentNet.log.skillAuthors(s.agentNetworkDir(), id) {
		dependencies = append(dependencies, fmt.Sprintf("Skill %s of %s was changed by this agent.", entry.Skill, entry.OwnerName))
	}
	slices.Sort(running)
	slices.Sort(dependencies)
	return running, dependencies
}

func skillMentionsAgent(path string, mentions *regexp.Regexp) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 64<<10))
	return err == nil && mentions.Match(body)
}

func (s *Server) removeListedChat(agentID string, row removalChat) error {
	foundOwner, shared := false, false
	_, known, err := s.writers.PastChatMatch(context.Background(), row.ID, "", "", func(id string) bool {
		if id == agentID {
			foundOwner = true
		} else {
			shared = true
		}
		return true
	})
	if err != nil || !known || !foundOwner || row.Shared != shared {
		return errors.New("chat ownership changed")
	}
	revision, err := removalRevision(filepath.Join(s.writers.ChatDir(), row.ID+".jsonl"))
	if err != nil || revision != row.revision {
		return errors.New("chat changed")
	}
	if s.phoneHasChat(row.ID) {
		return errors.New("open on paired phone")
	}
	if item, ok := s.registry.Get(row.ID); ok {
		if item.IsRunning() {
			return errors.New("running")
		}
		if !item.IsClosed() {
			if err := s.registry.Close(row.ID); err != nil {
				return err
			}
		}
		_, warnings, err := s.chats.Delete(item)
		if err != nil {
			return err
		}
		if len(warnings) > 0 {
			return errors.New(strings.Join(warnings, ", "))
		}
		return nil
	}
	store := chatstore.New(s.writers.ChatDir())
	entry, found, err := store.Find(row.ID)
	if err != nil {
		return err
	}
	if !found || entry.Metadata.ArchivedAt.IsZero() {
		return errors.New("chat ownership changed")
	}
	finish, err := store.PrepareFolderDeletion(entry.Path, row.ID, entry.Metadata.Created)
	if err != nil {
		return err
	}
	remove := func() error {
		_, err := s.writers.DeleteSession(row.ID)
		return err
	}
	if s.schedules == nil {
		err = remove()
	} else {
		err = s.schedules.DeleteOwner(cron.ChatRef{ID: row.ID, CreatedAt: entry.Metadata.Created.UTC().Format(time.RFC3339Nano)}, remove)
	}
	if err != nil {
		return err
	}
	if s.projector != nil {
		s.projector.Delete(row.ID)
	}
	s.bus.Publish(events.New(events.ChatDeleted, "", "", map[string]any{"session_id": row.ID}))
	if s.fileUndo != nil {
		if err := s.fileUndo.DeleteChat(row.ID); err != nil {
			return err
		}
	}
	if finish != nil {
		return finish()
	}
	return nil
}
func (s *Server) removeListedData(id string, preview agentRemoval, shared bool) (string, bool) {
	var removedNotes, removedRecords, removedChats int
	var issues []string
	if s.memoryState != nil {
		var err error
		removedNotes, removedRecords, err = s.memoryState.DeleteOwnedAgentFiles(preview.files)
		if err != nil {
			issues = append(issues, "Note or record removal incomplete.")
		}
	}
	if preview.Stats && s.statsState != nil {
		if err := s.statsState.Delete(id); err != nil {
			issues = append(issues, "Statistics kept: removal failed.")
		}
	}
	for _, row := range preview.Chats {
		if row.Shared && !shared {
			continue
		}
		if row.Kept != "" {
			issues = append(issues, fmt.Sprintf("%s kept: %s.", row.Title, row.Kept))
			continue
		}
		if err := s.removeListedChat(id, row); err != nil {
			issues = append(issues, fmt.Sprintf("%s: %s.", row.Title, err))
			continue
		}
		removedChats++
	}
	details := []string{fmt.Sprintf("Deleted agent. Removed %d/%d notes, %d/%d records and %d/%d chats.", removedNotes, preview.Notes, removedRecords, preview.Records, removedChats, len(preview.Chats))}
	if preview.Skills > 0 {
		details = append(details, fmt.Sprintf("Removed %d skill settings.", preview.Skills))
	}
	if !shared && preview.Shared > 0 {
		details = append(details, fmt.Sprintf("Kept %d shared chats.", preview.Shared))
	}
	return strings.Join(append(details, issues...), " "), len(issues) > 0
}
func (s *Server) preserveDeletedSkills(id string, settings map[string]config.SkillSetting) error {
	if len(settings) == 0 {
		return nil
	}
	dir := filepath.Join(s.profileRoot(), "kept-agent-skills", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%x.json", sha256.Sum256(raw))
	return os.WriteFile(filepath.Join(dir, name), raw, 0600)
}
