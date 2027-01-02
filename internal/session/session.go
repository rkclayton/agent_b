package session

import (
	"context"
	"errors"
	"fmt"
	"harness/internal/memory"
	"harness/internal/skills"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	workspaceinfo "harness/internal/workspace"
)

type RunState struct {
	Status         string `json:"status"`
	RunID          string `json:"run_id"`
	Turn           int    `json:"turn"`
	QueuePosition  int    `json:"queue_position"`
	Partial        string `json:"partial"`
	LastStopReason string `json:"last_stop_reason"`
	LastStopDetail string `json:"last_stop_detail,omitempty"`
	LastRunID      string `json:"last_run_id,omitempty"`
	ResultLabel    string `json:"result_label,omitempty"`
}
type ToolState struct {
	Name           string `json:"name"`
	Enabled        bool   `json:"enabled"`
	Calls          int    `json:"calls"`
	SchemaTokens   int    `json:"schema_tokens"`
	MarginalTokens int    `json:"marginal_tokens"`
}
type Snapshot struct {
	RestoreConfiguredTools bool             `json:"-"`
	ID                     string           `json:"id"`
	Label                  string           `json:"label"`
	OwnerID                string           `json:"owner_id,omitempty"`
	AgentID                string           `json:"agent_id"`
	ConnectionID           string           `json:"connection_id"`
	AgentName              string           `json:"agent_name"`
	InitialAgentPending    bool             `json:"initial_agent_pending,omitempty"`
	BConnection            string           `json:"b_connection"`
	Role                   string           `json:"role"`
	ReadOnlyHistory        bool             `json:"read_only_history,omitempty"`
	CreatedAt              string           `json:"created_at"`
	Closed                 bool             `json:"closed"`
	TitleRetry             bool             `json:"-"`
	NameProvisional        bool             `json:"-"`
	NamePinned             bool             `json:"name_pinned"`
	Origin                 string           `json:"origin,omitempty"`
	Owner                  string           `json:"owner,omitempty"`
	Workspace              string           `json:"workspace"`
	WorkspaceDir           string           `json:"workspace_dir"`
	WorkspaceMissing       bool             `json:"workspace_missing"`
	Scratch                bool             `json:"scratch,omitempty"`
	ProjectContent         string           `json:"project_content"`
	ProjectFiles           []string         `json:"project_files"`
	ProjectNotes           []string         `json:"project_notes"`
	ProjectRoots           []string         `json:"project_roots,omitempty"`
	Run                    RunState         `json:"run"`
	Tools                  []ToolState      `json:"tools"`
	Messages               []events.Message `json:"messages"`
	Budget                 events.Budget    `json:"budget"`
	QueuedMessages         int              `json:"queued_messages"`
	// the queue itself, not only its length, so a restart can
	// put the messages back in the order they were accepted.
	QueuedMessageIDs  []string `json:"queued_message_ids,omitempty"`
	Runnable          bool     `json:"runnable"`
	NotRunnableReason string   `json:"not_runnable_reason"`
	// what this connection cannot do, for the strip to say once.
	// A missing capability gates the feature that needs it, never the chat.
	DegradedNotes         []string `json:"degraded_notes,omitempty"`
	MemoryPath            string   `json:"memory_path"`
	MemoryContent         string   `json:"memory_content"`
	AgentMemoryPath       string   `json:"agent_memory_path"`
	AgentMemoryContent    string   `json:"agent_memory_content"`
	MemoryTokens          int      `json:"memory_tokens"`
	AgentMemoryTokens     int      `json:"agent_memory_tokens"`
	MemoryMaxTokens       int      `json:"memory_max_tokens"`
	MemoryOverBudget      bool     `json:"memory_over_budget"`
	AgentMemoryOverBudget bool     `json:"agent_memory_over_budget"`
	PromptAddendum        string   `json:"-"`
	DeletedAgentNoticed   bool     `json:"-"`
	NetworkBoundary       string   `json:"network_boundary"`
	NetworkBoundarySet    bool     `json:"network_boundary_set,omitempty"`
	MediaCapabilities     string   `json:"media_capabilities"`
	MediaCapabilitiesSet  bool     `json:"media_capabilities_set,omitempty"`
	LogPath               string   `json:"log_path"`
	ModelTurns            int      `json:"model_turns"`
	CompactionCount       int      `json:"compaction_count"`
	CompactionTokenDelta  int      `json:"compaction_token_delta"`
	CompactionModelCalls  int      `json:"compaction_model_calls"`
	CompactionPrompt      int      `json:"compaction_prompt_tokens"`
	CompactionCompletion  int      `json:"compaction_completion_tokens"`

	Tasks               []events.TaskItem `json:"-"`
	ExternalContentSeen bool              `json:"external_content_seen,omitempty"`
	// OutsideSource names the most recent outside content this chat read, in
	// the harness's own words ("a web page from example.com"); the command
	// confirmation quotes it. UntrustedConfirmOff is that confirmation's
	// "Don't ask again in this chat".
	OutsideSource       string `json:"outside_source,omitempty"`
	UntrustedConfirmOff bool   `json:"untrusted_confirm_off,omitempty"`
	Permissions         string `json:"permissions,omitempty"`
	// item 345: the chat's own model ("Model for this chat"). ModelOverride is set
	// when the user chose a model for this chat; the agent's default then no
	// longer moves it. PendingModel is a choice made during a run, applied when
	// the run ends: a connection id, or "agent-default".
	ModelOverride bool   `json:"model_override,omitempty"`
	PendingModel  string `json:"pending_model,omitempty"`
	// item 3by: the chat's thinking level; empty follows the agent's setting
	Thinking string `json:"thinking,omitempty"`
}
type Session struct {
	agentJob                                             *events.AgentJob
	checkedJob                                           bool
	AttachmentOwner                                      *Session `json:"-"` // helper reads use the originating chat's upload records
	deleting                                             bool
	ID, Label, AgentID, OwnerID, ConnectionID, Workspace string
	Role, SkillsRoot, SkillStateRoot                     string
	AgentSkillsBase                                      string `json:"-"`
	ReadOnlyHistory                                      bool
	OperatorRoot                                         string
	captureIndex                                         string
	ParentSessionID                                      string
	Unattended                                           bool
	// cards refused while unattended, for this run.
	boundaryHits        []string
	WorkspaceMissing    bool
	Scratch             bool
	toolResultDirectory string
	retainedResults     *events.RetainedResults
	IsolatedHelper      bool
	// ReadGrant is a helper's one read-only service grant (item 347): a
	// registered HTTP service's name or an https origin. Empty for everyone else.
	ReadGrant              string `json:"-"`
	ProjectBlock           string
	ProjectFiles           []string
	ProjectNotes           []string
	ProjectRoots           []string
	ProjectRouting         bool
	projectPending         bool
	projectExclude         func(string) bool
	AgentName, BConnection string
	Closed                 bool
	TitleRetry             bool
	NameProvisional        bool
	NamePinned             bool
	Origin, Owner          string
	ScheduledFailure       string
	Messages               []events.Message
	tasks                  []events.TaskItem
	Budget                 events.Budget
	Run                    RunState
	ToolsEnabled           map[string]bool
	// set when an untrusted tool result lands in this turn.
	untrustedInTurn     bool
	externalContentSeen bool
	outsideSource       string
	untrustedConfirmOff bool
	permissions         string
	thinking            string
	modelOverride       bool
	pendingModel        string
	initialAgentPending bool
	deletedAgentNoticed bool
	generatedImages     int
	ToolCalls           map[string]int
	LastSeen            map[string]time.Time
	// loadFolderMemory loads the selected folder's memory layer for this chat's connection.
	loadFolderMemory  func(folder string) (string, string, error)
	CreatedAt         time.Time
	LogPath           string
	Runnable          bool
	NotRunnableReason string
	DegradedNotes     []string
	MemoryBlock       string
	MemoryPath        string
	AgentMemoryBlock  string
	// the machine layer — facts about this box rather than about a
	// folder or about the agent. Loaded like the agent layer; no tool writes it.
	MachineMemoryBlock      string
	MachineMemoryPath       string
	AgentMemoryPath         string
	MemoryMaxTokens         int
	PromptAddendum          string
	NetworkBoundary         string
	NetworkBoundarySet      bool
	MediaCapabilities       string
	MediaCapabilitiesSet    bool
	SchemaTokens            map[string]int
	MarginalTokens          map[string]int
	queuedMessages          int
	queuedMessageIDs        []string
	modelTurns              int
	compactionCount         int
	compactionTokenDelta    int
	compactionModelCalls    int
	compactionPrompt        int
	compactionCompletion    int
	submitting              int
	folderUsers             int
	runPinID                string
	credentialGrants        map[string]bool
	credentialIdleSince     time.Time
	credentialIdleGap       time.Duration
	mu                      sync.Mutex
	scheduledMessageID      string
	scheduledMessageFloor   int
	ownedSchedule           bool
	scheduleSilent          string
	ranHere                 bool
	scheduleDeferred        map[string]bool
	scheduledPrompt         string
	scheduledSkillsRequired bool
	projectVerifications    [8]memory.Prerequisite
	nextProjectVerification int
}

// every card this run would have raised while unattended.
func (s *Session) RecordBoundaryHit(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boundaryHits = append(s.boundaryHits, reason)
}

// BoundaryHits returns the hits recorded since the last reset, oldest first.
func (s *Session) BoundaryHits() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.boundaryHits...)
}

// ResetBoundaryHits clears them at a run boundary, so an item reports its own.
func (s *Session) ResetBoundaryHits() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boundaryHits = nil
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.SnapshotUnlocked()
}

// SnapshotUnlocked is for registry mutations that already hold the session lock.
func (s *Session) SnapshotUnlocked() Snapshot {
	tools := s.toolStateLocked()
	return Snapshot{Permissions: s.permissions, Thinking: s.thinking, ExternalContentSeen: s.externalContentSeen, OutsideSource: s.outsideSource, UntrustedConfirmOff: s.untrustedConfirmOff, ModelOverride: s.modelOverride, PendingModel: s.pendingModel, InitialAgentPending: s.initialAgentPending, Tasks: append([]events.TaskItem(nil), s.tasks...), ID: s.ID, Label: s.Label, AgentID: s.AgentID, OwnerID: s.OwnerID, ConnectionID: s.ConnectionID, AgentName: s.AgentName, BConnection: s.BConnection, Role: s.Role, ReadOnlyHistory: s.ReadOnlyHistory, CreatedAt: s.CreatedAt.Format(time.RFC3339Nano), Closed: s.Closed, NamePinned: s.NamePinned, TitleRetry: s.TitleRetry, NameProvisional: s.NameProvisional, Origin: s.Origin, Owner: s.Owner, Workspace: s.Workspace, WorkspaceDir: s.Workspace, WorkspaceMissing: s.WorkspaceMissing, Scratch: s.Scratch, ProjectContent: s.ProjectBlock, ProjectFiles: append([]string(nil), s.ProjectFiles...), ProjectNotes: append([]string(nil), s.ProjectNotes...), ProjectRoots: append([]string(nil), s.ProjectRoots...), Run: s.Run, Tools: tools, Messages: append([]events.Message{}, s.Messages...), Budget: s.Budget, QueuedMessages: s.queuedMessages, QueuedMessageIDs: append([]string(nil), s.queuedMessageIDs...), Runnable: s.Runnable, NotRunnableReason: s.NotRunnableReason, DegradedNotes: append([]string(nil), s.DegradedNotes...), MemoryPath: s.MemoryPath, MemoryContent: s.MemoryBlock, AgentMemoryPath: s.AgentMemoryPath, AgentMemoryContent: s.AgentMemoryBlock, MemoryTokens: estimateMemoryTokens(s.MemoryBlock), AgentMemoryTokens: estimateMemoryTokens(s.AgentMemoryBlock), MemoryMaxTokens: s.MemoryMaxTokens, MemoryOverBudget: overBudget(s.MemoryBlock, s.MemoryMaxTokens), AgentMemoryOverBudget: overBudget(s.AgentMemoryBlock, s.MemoryMaxTokens), PromptAddendum: s.PromptAddendum, NetworkBoundary: s.NetworkBoundary, NetworkBoundarySet: s.NetworkBoundarySet, MediaCapabilities: s.MediaCapabilities, MediaCapabilitiesSet: s.MediaCapabilitiesSet, LogPath: s.LogPath, ModelTurns: s.modelTurns, CompactionCount: s.compactionCount, CompactionTokenDelta: s.compactionTokenDelta, CompactionModelCalls: s.compactionModelCalls, CompactionPrompt: s.compactionPrompt, CompactionCompletion: s.compactionCompletion}
}

func (s *Session) toolStateLocked() []ToolState {
	tools := make([]ToolState, 0, len(s.ToolsEnabled))
	for _, name := range config.FullToolset() {
		enabled, ok := s.ToolsEnabled[name]
		if ok {
			tools = append(tools, ToolState{Name: name, Enabled: enabled, Calls: s.ToolCalls[name], SchemaTokens: s.SchemaTokens[name], MarginalTokens: s.MarginalTokens[name]})
		}
	}
	return tools
}

const staleNetworkBoundaryNote = "network boundary text is stale until reopened"

// MarkNetworkBoundaryStale compares the prompt policy captured when this chat
// was opened with the identity tools would use now. It never mutates the
// captured prompt: a run cannot silently change its system prefix.
func (s *Session) MarkNetworkBoundaryStale(current string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	stale := s.NetworkBoundary != current
	notes := s.DegradedNotes[:0]
	for _, note := range s.DegradedNotes {
		if note != staleNetworkBoundaryNote {
			notes = append(notes, note)
		}
	}
	if stale {
		notes = append(notes, staleNetworkBoundaryNote)
	}
	changed := len(notes) != len(s.DegradedNotes)
	s.DegradedNotes = notes
	return changed
}

func (s *Session) ReopenNetworkBoundary(current string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.NetworkBoundary, s.NetworkBoundarySet = current, true
	notes := s.DegradedNotes[:0]
	for _, note := range s.DegradedNotes {
		if note != staleNetworkBoundaryNote {
			notes = append(notes, note)
		}
	}
	s.DegradedNotes = notes
}

func (s *Session) ReadRoot(path string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := filepath.FromSlash(path)
	if strings.HasPrefix(path, "capture:/") {
		if _, err := s.captureAlias(path); err != nil {
			return "", err
		}
		if path == "capture:/history.jsonl" {
			return filepath.Dir(s.captureIndex), nil
		}
		if path == "capture:/corrections" || strings.HasPrefix(path, "capture:/corrections/") {
			return filepath.Join(filepath.Dir(s.captureIndex), "corrections"), nil
		}
		return s.captureIndex, nil
	}
	if s.captureIndex != "" && filepath.IsAbs(candidate) {
		if pathWithin(s.captureIndex, candidate) {
			return s.captureIndex, nil
		}
		if s.isCaptureHistory(candidate) {
			if _, err := s.captureAlias("capture:/history.jsonl"); err != nil {
				return "", err
			}
			return filepath.Dir(s.captureIndex), nil
		}
		corrections := filepath.Join(filepath.Dir(s.captureIndex), "corrections")
		if pathWithin(corrections, candidate) {
			rel, err := filepath.Rel(corrections, candidate)
			if err != nil {
				return "", err
			}
			alias := "capture:/corrections"
			if rel != "." {
				alias += "/" + filepath.ToSlash(rel)
			}
			if _, err := s.captureAlias(alias); err != nil {
				return "", err
			}
			return corrections, nil
		}
	}
	if filepath.IsAbs(candidate) && s.SkillStateRoot != "" && pathWithin(s.SkillStateRoot, candidate) {
		return s.SkillStateRoot, nil
	}
	if filepath.IsAbs(candidate) && s.SkillsRoot != "" && pathWithin(s.SkillsRoot, candidate) {
		return s.SkillsRoot, nil
	}
	if root := skills.OwnerRoot(s.AgentSkillsBase, s.OwnerID); root != "" && filepath.IsAbs(candidate) && pathWithin(root, candidate) {
		return root, nil
	}
	return s.Workspace, nil
}

func (s *Session) IsSkillPath(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := filepath.FromSlash(path)
	root := skills.OwnerRoot(s.AgentSkillsBase, s.OwnerID)
	return filepath.IsAbs(candidate) && (s.SkillsRoot != "" && pathWithin(s.SkillsRoot, candidate) || root != "" && pathWithin(root, candidate))
}

func (s *Session) WriteRoot(path string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := filepath.FromSlash(resolveOperatorAlias(path, s.OperatorRoot))
	if s.isCaptureIndex(path) {
		return "", errors.New("capture inbox is read-only")
	}
	if filepath.IsAbs(candidate) && s.SkillStateRoot != "" && pathWithin(s.SkillStateRoot, candidate) {
		return s.SkillStateRoot, nil
	}
	if filepath.IsAbs(candidate) && s.SkillsRoot != "" && pathWithin(s.SkillsRoot, candidate) {
		return s.SkillsRoot, nil
	}
	return s.Workspace, nil
}

func (s *Session) ResolveOperatorPath(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(path, "capture:/") {
		if target, err := s.captureAlias(path); err == nil {
			return target
		}
	}
	return resolveOperatorAlias(path, s.OperatorRoot)
}

func (s *Session) IsCaptureIndex(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isCaptureIndex(path)
}

func (s *Session) isCaptureIndex(path string) bool {
	candidate := filepath.FromSlash(path)
	return s.captureIndex != "" && (strings.HasPrefix(path, "capture:/") ||
		filepath.IsAbs(candidate) && (pathWithin(s.captureIndex, candidate) ||
			s.isCaptureHistory(candidate) || pathWithin(filepath.Join(filepath.Dir(s.captureIndex), "corrections"), candidate)))
}

func (s *Session) isCaptureHistory(candidate string) bool {
	relative, err := filepath.Rel(filepath.Join(filepath.Dir(s.captureIndex), "history.jsonl"), candidate)
	return err == nil && relative == "."
}

func (s *Session) captureAlias(path string) (string, error) {
	name := filepath.FromSlash(strings.TrimPrefix(path, "capture:/"))
	if s.captureIndex == "" || (name != "" && !filepath.IsLocal(name)) {
		return "", errors.New("capture inbox path is unavailable")
	}
	if path == "capture:/history.jsonl" {
		target := filepath.Join(filepath.Dir(s.captureIndex), name)
		if stat, err := os.Lstat(target); err == nil && !stat.Mode().IsRegular() {
			return "", errors.New("capture history is not a regular file")
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return target, nil
	}
	if path == "capture:/corrections" || strings.HasPrefix(path, "capture:/corrections/") {
		dir := filepath.Join(filepath.Dir(s.captureIndex), "corrections")
		if info, err := os.Lstat(dir); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return "", errors.New("the corrections directory is unavailable")
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if path == "capture:/corrections" {
			return dir, nil
		}
		leaf := strings.TrimPrefix(path, "capture:/corrections/")
		if !filepath.IsLocal(leaf) || strings.ContainsAny(leaf, "/\\:") || filepath.Ext(leaf) != ".jsonl" {
			return "", errors.New("the requested corrections file is unavailable")
		}
		target := filepath.Join(dir, leaf)
		if stat, err := os.Lstat(target); err == nil && !stat.Mode().IsRegular() {
			return "", errors.New("the corrections file is unavailable")
		} else if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return target, nil
	}
	return filepath.Join(s.captureIndex, name), nil
}

func resolveOperatorAlias(path, root string) string {
	value := filepath.ToSlash(strings.ReplaceAll(strings.TrimSpace(path), `\`, "/"))
	const prefix = "~/Agent_b"
	if root == "" || (len(value) != len(prefix) && (len(value) < len(prefix)+1 || value[len(prefix)] != '/')) || !strings.EqualFold(value[:min(len(value), len(prefix))], prefix) {
		return path
	}
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(value[len(prefix):], "/")))
}

func (s *Session) MemoryFolder() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ProjectRouting && len(s.ProjectRoots) == 1 {
		return s.ProjectRoots[0]
	}
	if !s.ProjectRouting && !s.Scratch {
		return s.Workspace
	}
	return ""
}

func (s *Session) MemoryProject(name string) (string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ProjectRouting {
		if !s.Scratch {
			return s.Workspace, nil
		}
		return "", nil
	}
	choices := append([]string(nil), s.ProjectRoots...)
	if len(choices) == 1 && strings.TrimSpace(name) == "" {
		return choices[0], choices
	}
	wanted := strings.TrimSpace(name)
	for _, root := range choices {
		if wanted != "" && (FileKey(wanted) == FileKey(root) || strings.EqualFold(wanted, filepath.Base(root))) {
			return root, choices
		}
	}
	return "", choices
}

// RefreshScratchMemory is retained for callers compiled against 2fh. Memory is
// now a creation-time snapshot: an established chat's prompt head never moves.
func (s *Session) RefreshScratchMemory() bool {
	return false
}

func (s *Session) ResetRunTouches() {
	s.mu.Lock()
	s.generatedImages = 0
	s.mu.Unlock()
}

func (s *Session) ReserveGeneratedImages(count int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if count < 1 || s.generatedImages+count > 8 {
		return false
	}
	s.generatedImages += count
	return true
}

func (s *Session) ReleaseGeneratedImages(count int) {
	s.mu.Lock()
	s.generatedImages = max(0, s.generatedImages-count)
	s.mu.Unlock()
}

func pathWithin(root, candidate string) bool {
	return PathWithin(root, candidate)
}

// estimateMemoryTokens uses the same four-characters-per-token fallback the
// memory manager uses when a connection tokenizer is unavailable, so the number
// Settings shows and the number the budget trims against agree.
func estimateMemoryTokens(block string) int {
	if block == "" {
		return 0
	}
	return (len([]rune(block)) + 3) / 4
}

func overBudget(block string, limit int) bool {
	return limit > 0 && estimateMemoryTokens(block) > limit
}

func (s *Session) CombinedMemory() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	parts := []string{}
	if s.MemoryBlock != "" {
		parts = append(parts, s.MemoryBlock)
	}
	if s.AgentMemoryBlock != "" {
		parts = append(parts, s.AgentMemoryBlock)
	}
	if s.MachineMemoryBlock != "" {
		parts = append(parts, s.MachineMemoryBlock)
	}
	return strings.Join(parts, "\n\n")
}
func (s *Session) WorkspaceMemory() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.MemoryBlock
}

// PromptPreviewCopy copies the working prompt inputs without copying history,
// opening a workspace, or changing the running session.
func (s *Session) PromptPreviewCopy() *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := make(map[string]bool, len(s.ToolsEnabled))
	for name, available := range s.ToolsEnabled {
		enabled[name] = available
	}
	return &Session{
		ID: s.ID, AgentID: s.AgentID, AgentName: s.AgentName, OwnerID: s.OwnerID,
		ConnectionID: s.ConnectionID, Role: s.Role, Origin: s.Origin,
		Workspace: s.Workspace, WorkspaceMissing: s.WorkspaceMissing, Scratch: s.Scratch,
		AttachmentOwner: s.AttachmentOwner, ParentSessionID: s.ParentSessionID, ReadGrant: s.ReadGrant, Unattended: s.Unattended,
		ProjectBlock: s.ProjectBlock, PromptAddendum: s.PromptAddendum, ToolsEnabled: enabled,
		MemoryBlock: s.MemoryBlock, AgentMemoryBlock: s.AgentMemoryBlock,
		NetworkBoundary: s.NetworkBoundary, MediaCapabilities: s.MediaCapabilities,
	}
}

func (s *Session) AgentMemory() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return memory.AgentPromptBlock(s.AgentMemoryBlock)
}

// ListEntry contains the state used by registry-wide readers.
type ListEntry struct {
	Created                             time.Time
	ID, Label, AgentID, Workspace, Role string
	Scratch                             bool // the chat works in its own folder
	Status                              string
	QueuedMessages                      int
	Closed                              bool
	TitleRetry                          bool // the model has not named it yet: its last try failed
}

func (s *Session) listEntry() ListEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ListEntry{
		ID: s.ID, Label: s.Label, AgentID: s.AgentID, Workspace: s.Workspace, Role: s.Role, Scratch: s.Scratch, Created: s.CreatedAt,
		Status: s.Run.Status, QueuedMessages: s.queuedMessages, Closed: s.Closed, TitleRetry: s.TitleRetry,
	}
}

func (entry ListEntry) IsRunning() bool {
	return runInProgress(entry.Status)
}

func (s *Session) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return runInProgress(s.Run.Status)
}

func runInProgress(status string) bool {
	return status == "running" || status == "queued" || status == "paused" || status == "stopping" || status == "held"
}
func (s *Session) IsClosed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.Closed }
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed {
		return fmt.Errorf("session is already closed")
	}
	if s.Run.Status == "running" || s.Run.Status == "queued" || s.Run.Status == "paused" || s.Run.Status == "stopping" || s.Run.Status == "held" {
		return fmt.Errorf("session is running; stop the run before closing")
	}
	if s.submitting > 0 {
		return fmt.Errorf("session is running; stop the run before closing")
	}
	s.Closed = true
	s.credentialGrants = nil
	return nil
}
func (s *Session) BeginSubmission() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed {
		return false
	}
	s.submitting++
	return true
}
func (s *Session) EndSubmission() { s.mu.Lock(); s.submitting--; s.mu.Unlock() }
func (s *Session) Touch(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastSeen == nil {
		s.LastSeen = make(map[string]time.Time)
	}
	s.LastSeen[FileKey(path)] = time.Now().UTC()
}

func (s *Session) InstructionFile() string {
	s.mu.Lock()
	dir, pending, exclude, owner := s.Workspace, s.projectPending, s.projectExclude, s.Owner
	files := append([]string(nil), s.ProjectFiles...)
	s.mu.Unlock()
	if owner == "phone" || !filepath.IsAbs(dir) {
		return ""
	}
	if pending {
		files = workspaceinfo.AncestorInstructions(dir, exclude)
	}
	// LoadInstructions orders ancestors from the root down.
	for i := len(files) - 1; i >= 0; i-- {
		path := files[i]
		switch filepath.Base(path) {
		case "AGENT_B.md", "AGENTS.md", "CLAUDE.md":
		default:
			continue
		}
		if !LexicalPathWithin(filepath.Dir(path), dir, true) {
			continue
		}
		if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// PrepareProject initializes the selected folder context on the first run after
// restore. The run owns the folder through cleanup and no registry lock is held.
func (s *Session) PrepareProject() (workspaceinfo.Instructions, bool, error) {
	s.mu.Lock()
	pending, selected, scratch := s.projectPending, s.Workspace, s.Scratch
	exclude, load := s.projectExclude, s.loadFolderMemory
	s.mu.Unlock()
	if !pending {
		return workspaceinfo.Instructions{}, false, nil
	}
	instructions, err := workspaceinfo.LoadInstructions(selected, "", exclude)
	if err != nil {
		return workspaceinfo.Instructions{}, false, err
	}
	var roots []string
	if !scratch {
		if root := memory.RepoRoot(selected); root != "" {
			roots = []string{root}
		}
	}
	var block, path string
	if !scratch && load != nil {
		block, path, err = load(selected)
		if err != nil {
			return workspaceinfo.Instructions{}, false, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ProjectBlock, s.ProjectFiles, s.ProjectNotes, s.ProjectRoots = instructions.Block, instructions.Files, instructions.Notes, roots
	s.MemoryBlock, s.MemoryPath, s.projectPending = block, path, false
	return instructions, true, nil
}

// RefreshProject re-reads the chat's instruction files at the start of a run and keeps
// the block it returns when they changed.
func (s *Session) RefreshProject() (string, bool) {
	block, _, changed := s.RefreshProjectWindow(0)
	return block, changed
}
func (s *Session) RefreshProjectWindow(window int) (string, map[string]int, bool) {
	s.mu.Lock()
	files := append([]string(nil), s.ProjectFiles...)
	s.mu.Unlock()
	block, counts, err := workspaceinfo.RenderForWindow(files, window)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || len(files) == 0 || block == s.ProjectBlock {
		return s.ProjectBlock, counts, false
	}
	s.ProjectBlock = block
	return block, counts, true
}

func (s *Session) LastSeenAt(path string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.LastSeen[path]
	return value, ok
}
func (s *Session) ToolEnabled(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ToolsEnabled[name]
}

func (s *Session) RefreshImageCapability(settings config.Config, connection *config.Connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed || s.ReadOnlyHistory {
		return
	}
	if s.Role == "b" && s.ReadGrant == "" {
		if s.ToolsEnabled == nil {
			s.ToolsEnabled = map[string]bool{}
		}
		s.ToolsEnabled["image"] = settings.AgentImageEnabled(s.AgentID, s.ToolsEnabled["image"])
	}
	s.MediaCapabilities = MediaCapabilities(settings, connection, s.ToolsEnabled)
	s.MediaCapabilitiesSet = true
}

func (s *Session) ImageScope() (agentID, connectionID string, override, enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.AgentID, s.ConnectionID, s.modelOverride, s.ToolsEnabled["image"]
}
func (s *Session) ToggleTool(name string, enabled bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed || s.modelTurns > 0 {
		return false
	}
	if _, ok := s.ToolsEnabled[name]; !ok {
		return false
	}
	s.ToolsEnabled[name] = enabled
	return true
}

func (s *Session) applyUnfrozenToolset(enabled map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed || s.ReadOnlyHistory || s.modelTurns > 0 || s.Run.Status != "idle" {
		return
	}
	if s.ToolsEnabled == nil {
		s.ToolsEnabled = map[string]bool{}
	}
	for _, name := range config.FullToolset() {
		s.ToolsEnabled[name] = enabled[name]
	}
}

// whether an untrusted tool result landed in the turn now running.
//
// A note written in a turn that had external content in it is marked in the
// memory file, because that is the note somebody should look at twice. The flag
// is per TURN and is cleared when a turn begins -- a note is only suspect
// because of what was in the turn that wrote it, not because of something three
// turns ago.
func (s *Session) MarkUntrustedInTurn() {
	s.mu.Lock()
	s.untrustedInTurn = true
	s.mu.Unlock()
}

func (s *Session) ExternalContentSeen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.externalContentSeen
}

func (s *Session) MarkExternalContentSeen() {
	s.mu.Lock()
	s.externalContentSeen = true
	s.mu.Unlock()
}

// MarkOutsideContent records that this chat read outside content and names
// its source for the command confirmation. An empty source keeps the last one.
func (s *Session) MarkOutsideContent(source string) {
	s.mu.Lock()
	s.externalContentSeen = true
	if source != "" {
		s.outsideSource = source
	}
	s.mu.Unlock()
}

// OutsideSource is the most recent outside content this chat read, in the
// harness's words, or "" when none was named.
func (s *Session) OutsideSource() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outsideSource
}

// UntrustedConfirmOff reports whether the person chose "Don't ask again in
// this chat" on the command confirmation.
func (s *Session) UntrustedConfirmOff() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.untrustedConfirmOff
}

// ClearUntrustedConfirmOff turns the confirmation back on and reports whether
// it had been off (item 34w: Revoke clears it with the chat's other grants).
func (s *Session) ClearUntrustedConfirmOff() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.untrustedConfirmOff
	s.untrustedConfirmOff = false
	return was
}

func (s *Session) Permissions() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.permissions == "skip" || s.permissions == "contained" {
		return s.permissions
	}
	return "ask"
}
func (s *Session) Thinking() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.thinking
}

func (s *Session) SetThinking(level string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thinking = level
}

func (s *Session) SetPermissions(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permissions = mode
}

func (s *Session) SetUntrustedConfirmOff() {
	s.mu.Lock()
	s.untrustedConfirmOff = true
	s.mu.Unlock()
}

func (s *Session) BeginTurnTrust() {
	s.mu.Lock()
	s.untrustedInTurn = false
	s.mu.Unlock()
}

func (s *Session) UntrustedInTurn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.untrustedInTurn
}

func (s *Session) IncrementToolCall(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ToolsEnabled[name]; ok {
		if s.ToolCalls == nil {
			s.ToolCalls = map[string]int{}
		}
		s.ToolCalls[name]++
	}
}
func (s *Session) EnabledTools() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for k, v := range s.ToolsEnabled {
		out[k] = v
	}
	return out
}
func (s *Session) DisableTools() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.ToolsEnabled {
		s.ToolsEnabled[name] = false
	}
}
func (s *Session) AgentPrompt() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.PromptAddendum
}

func (s *Session) OwnerConnection() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.OwnerID, s.ConnectionID
}

func (s *Session) OwnerIDCopy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if config.ValidAgentOwnerID(s.OwnerID) {
		return s.OwnerID
	}
	return ""
}

func (s *Session) ClearInheritedAgentMemory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AgentMemoryBlock, s.AgentMemoryPath = "", ""
}

func (s *Session) AgentIDCopy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.AgentID
}

func (s *Session) ConnectionIDCopy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ConnectionID
}

func (s *Session) ApplyAgentConfig(agentID string, agent config.Agent, connection config.Connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyAgentConfigLocked(agentID, agent, connection)
}

const DeletedAgentNotice = "This chat's agent was deleted; the chat keeps its settings."

func (s *Session) KeepDeletedAgent(connection config.Connection) (notice, rebound bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	notice = !s.deletedAgentNoticed
	s.deletedAgentNoticed = true
	rebound = s.ConnectionID != connection.ID || s.BConnection != connection.Label
	s.ConnectionID, s.BConnection = connection.ID, connection.Label
	return notice, rebound
}

func (s *Session) applyAgentConfigLocked(agentID string, agent config.Agent, connection config.Connection) bool {
	enabled := agentToolset(agent)
	connectionID := connection.ID
	changed := s.AgentID != agentID || s.ConnectionID != connectionID || s.AgentName != agent.Name || s.BConnection != connection.Label || s.PromptAddendum != agent.Prompt
	if !changed {
		for name, value := range enabled {
			if s.ToolsEnabled[name] != value {
				changed = true
				break
			}
		}
	}
	s.AgentID, s.ConnectionID, s.AgentName, s.BConnection = agentID, connectionID, agent.Name, connection.Label
	s.PromptAddendum = agent.Prompt
	if s.modelTurns == 0 {
		s.ToolsEnabled = enabled
	}
	return changed
}
func (s *Session) Append(message events.Message, following ...events.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLocked(message, following...)
}

// CardIdentity adds the chat's speaker and original job to a card or alert.
func (s *Session) CardIdentity(data map[string]any) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AgentName != "" {
		data["agent_name"] = s.AgentName
	}
	if !s.checkedJob {
		for _, msg := range s.Messages {
			if msg.Role == "user" {
				s.checkedJob = true
				s.agentJob = msg.AgentMail.Job()
				break
			}
		}
	}
	if s.agentJob != nil {
		data["agent_job"] = s.agentJob
	}
	return data
}

// AppendUser consumes a pre-turn agent change with the first user message.
// The notice is transcript metadata and stays out of the model's messages.
func (s *Session) AppendUser(message events.Message) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	notice := ""
	if s.initialAgentPending {
		notice = "Chat started with " + s.AgentName + "."
	}
	s.appendLocked(message)
	return notice
}

func (s *Session) appendLocked(message events.Message, following ...events.Message) {
	if message.Role == "user" {
		s.initialAgentPending = false
		s.credentialActivity(time.Now())
	}
	for _, item := range append([]events.Message{message}, following...) {
		if source := events.OutsideAttachment(item.Attachments); source != "" {
			s.externalContentSeen = true
			s.outsideSource = source
		}
	}
	s.Messages = append(s.Messages, message)
	s.Messages = append(s.Messages, following...)
}

func (s *Session) AutomaticName() (label string, allowed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Label, !s.Closed && !s.NamePinned
}

func (s *Session) TitleExchange() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var reply string
	for i := len(s.Messages) - 1; i >= max(0, len(s.Messages)-64); i-- {
		message := s.Messages[i]
		if message.Role == "assistant" && reply == "" && strings.TrimSpace(message.Content) != "" {
			reply = message.Content
		}
		if message.Role == "user" {
			return message.Content, reply
		}
	}
	return "", ""
}

func (s *Session) SetTitleRetry(retry bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TitleRetry = retry
}

// BoundaryFacts reads the network and media facts under the chat's lock: an agent or
// model change may set them while a stopped run still publishes its last budget.
func (s *Session) BoundaryFacts() (network, media string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.NetworkBoundary, s.MediaCapabilities
}

func (s *Session) WorkspaceLocation() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Workspace, s.Scratch
}

// UseRunFolder holds the folder through actual worker cleanup, even if a
// cancellation timeout has already marked the visible run as stopped.
func (s *Session) UseRunFolder() func() {
	s.mu.Lock()
	s.folderUsers++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.folderUsers--
		s.mu.Unlock()
	}
}

const SavedToolResultDir = ".agentb-tool-results"

func (s *Session) ToolResultDirectory() string {
	if !s.Scratch && s.toolResultDirectory != "" {
		return s.toolResultDirectory
	}
	return filepath.Join(s.Workspace, SavedToolResultDir)
}

func (s *Session) PrivateToolResult(path string) string {
	if s.Scratch || s.toolResultDirectory == "" {
		return ""
	}
	path = filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))
	if path != SavedToolResultDir+"/results-1.txt" && path != SavedToolResultDir+"/results-2.txt" {
		return ""
	}
	file := filepath.Join(s.toolResultDirectory, filepath.Base(path))
	if info, err := os.Lstat(file); err == nil && info.Mode().IsRegular() {
		return file
	}
	return "" // Existing saved results can still live beside older chats.
}
func (s *Session) MarkStopping() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credentialActivity(time.Now())
	s.Run.Status = "stopping"
}

func (s *Session) SetRun(state RunState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credentialActivity(time.Now())
	s.Run = state
}

// Credential grants never enter snapshots or durable chat state.
func (s *Session) CredentialApproved(name string, now time.Time, hours float64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed {
		return false
	}
	gap := s.credentialIdleGap
	if !s.credentialRunActive() && !s.credentialIdleSince.IsZero() {
		gap = max(gap, now.Sub(s.credentialIdleSince))
	}
	if hours > 0 && gap >= time.Duration(hours*float64(time.Hour)) {
		s.credentialGrants = nil
		s.credentialIdleGap = 0
	}
	return s.credentialGrants[name]
}
func (s *Session) EndJobCredentials() { s.mu.Lock(); s.credentialGrants = nil; s.mu.Unlock() }

func (s *Session) ApproveCredential(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Closed {
		return fmt.Errorf("credential %s not approved: chat closed", name)
	}
	if s.credentialGrants == nil {
		s.credentialGrants = map[string]bool{}
	}
	if len(s.credentialGrants) >= 4096 && !s.credentialGrants[name] {
		return fmt.Errorf("credential %s not approved: this chat has 4096 credential approvals; use Just once", name)
	}
	s.credentialGrants[name] = true
	return nil
}
func (s *Session) credentialActivity(now time.Time) {
	if len(s.credentialGrants) > 0 && !s.credentialRunActive() && !s.credentialIdleSince.IsZero() {
		s.credentialIdleGap = max(s.credentialIdleGap, now.Sub(s.credentialIdleSince))
	}
	s.credentialIdleSince = now
}
func (s *Session) credentialRunActive() bool {
	switch s.Run.Status {
	case "running", "queued", "paused", "stopping", "held":
		return true
	}
	return false
}
func (s *Session) UpdatePartial(partial string)   { s.mu.Lock(); s.Run.Partial = partial; s.mu.Unlock() }
func (s *Session) SetBudget(budget events.Budget) { s.mu.Lock(); s.Budget = budget; s.mu.Unlock() }
func (s *Session) ContextWindow() int             { s.mu.Lock(); defer s.mu.Unlock(); return s.Budget.NCtx }
func (s *Session) SetQueuedMessages(count int)    { s.mu.Lock(); s.queuedMessages = count; s.mu.Unlock() }

// SetQueuedMessageIDs and QueuedMessageIDs carry the queue across a
// restart: the messages were always durable in the journal, their PLACE in the queue
// was not.
func (s *Session) SetQueuedMessageIDs(ids []string) {
	s.mu.Lock()
	s.queuedMessageIDs = append([]string(nil), ids...)
	s.mu.Unlock()
}

func (s *Session) QueuedMessageIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.queuedMessageIDs...)
}
func (s *Session) RecordModelTurn() { s.mu.Lock(); s.modelTurns++; s.mu.Unlock() }
func (s *Session) RecordCompaction(delta int) {
	s.mu.Lock()
	s.compactionCount++
	s.compactionTokenDelta += delta
	s.mu.Unlock()
}

// RecordCompactionDelta adds an earlier mutation from the same compaction pass
// without turning that one pass into a second counted compaction.
func (s *Session) RecordCompactionDelta(delta int) {
	s.mu.Lock()
	s.compactionTokenDelta += delta
	s.mu.Unlock()
}
func (s *Session) RecordCompactionModel(prompt, completion int) {
	s.mu.Lock()
	s.compactionModelCalls++
	s.compactionPrompt += prompt
	s.compactionCompletion += completion
	s.mu.Unlock()
}
func (s *Session) SetToolTokens(schema, marginal map[string]int) {
	s.mu.Lock()
	s.SchemaTokens = schema
	s.MarginalTokens = marginal
	s.mu.Unlock()
}
func (s *Session) SetRunnable(ok bool, reason string) {
	if !ok && strings.TrimSpace(reason) == "" {
		reason = "chat is not runnable"
	}
	s.mu.Lock()
	if s.ReadOnlyHistory {
		ok, reason = false, "Read-only history"
	}
	s.Runnable, s.NotRunnableReason = ok, reason
	s.mu.Unlock()
}

// EnsureWorkspace is the last boundary before a run can reach tools. Scratch
// is disposable and is recreated in place; an operator-selected folder is
// never invented or redirected when it has disappeared.
func (s *Session) EnsureWorkspace() (ok bool, reason string, changed bool) {
	s.mu.Lock()
	workspace, scratch, readOnly, bound := s.Workspace, s.Scratch, s.ReadOnlyHistory, s.ProjectRouting
	s.mu.Unlock()
	if readOnly {
		return false, "Read-only history", false
	}

	if scratch {
		if err := os.MkdirAll(workspace, 0o700); err != nil {
			reason = fmt.Sprintf("scratch folder is unavailable: %s: %v", workspace, err)
			s.mu.Lock()
			changed = !s.WorkspaceMissing || s.Runnable || s.NotRunnableReason != reason
			s.WorkspaceMissing, s.Runnable, s.NotRunnableReason = true, false, reason
			s.mu.Unlock()
			return false, reason, changed
		}
		s.mu.Lock()
		changed = s.WorkspaceMissing || !s.Runnable || s.NotRunnableReason != ""
		s.WorkspaceMissing, s.Runnable, s.NotRunnableReason = false, true, ""
		s.mu.Unlock()
		return true, "", changed
	}

	info, err := os.Stat(workspace)
	reason = fmt.Sprintf("folder is missing or inaccessible: %s", workspace)
	available := err == nil && info.IsDir()
	if available && bound {
		canonical, resolveErr := finalPath(workspace)
		if resolveErr != nil || FileKey(canonical) != FileKey(workspace) {
			reason = "The selected folder could not be verified. Choose the folder again."
			available = false
		}
	}
	if available {
		s.mu.Lock()
		if s.WorkspaceMissing {
			changed = true
			s.WorkspaceMissing, s.Runnable, s.NotRunnableReason = false, true, ""
		}
		s.mu.Unlock()
		return true, "", changed
	}
	s.mu.Lock()
	changed = !s.WorkspaceMissing || s.Runnable || s.NotRunnableReason != reason
	s.WorkspaceMissing, s.Runnable, s.NotRunnableReason = true, false, reason
	s.mu.Unlock()
	return false, reason, changed
}

// KeepScheduledPrompt holds the current job's model input outside every snapshot and journal.
func (s *Session) KeepScheduledPrompt(id, prompt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduledMessageID, s.scheduledPrompt = id, prompt
}

func (s *Session) BeginOwnedSchedule(message events.Message, prompt string, required, unattended bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduledMessageFloor = len(s.Messages)
	s.scheduledMessageID, s.scheduledPrompt = message.ID, prompt
	s.scheduledSkillsRequired = required
	s.ownedSchedule, s.scheduleSilent = true, ""
	s.Unattended = unattended
	s.Messages = append(s.Messages, message)
}

func (s *Session) ExcludeFromOwnedSchedule(messageID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scheduleDeferred == nil {
		s.scheduleDeferred = make(map[string]bool)
	}
	s.scheduleDeferred[messageID] = true
}

func (s *Session) OwnedSchedule() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownedSchedule
}

// FirstRunHere is true once: for the first run of this chat since it was opened.
func (s *Session) FirstRunHere() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !s.ranHere
	s.ranHere = true
	return first
}

func (s *Session) SetScheduleSilent(answer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduleSilent = answer
}

func (s *Session) ScheduleSilent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scheduleSilent
}

func (s *Session) RequireScheduledSkills() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduledSkillsRequired = true
}

func (s *Session) ScheduledSkillsRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scheduledSkillsRequired
}

func (s *Session) ScheduledPrompt(message events.Message) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scheduledMessageID != "" && s.scheduledMessageID == message.ID {
		return s.scheduledPrompt
	}
	return message.Content
}

func (s *Session) ClearScheduledPrompt(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scheduledMessageID == id {
		s.scheduledMessageID, s.scheduledPrompt = "", ""
		s.scheduledSkillsRequired = false
		if s.scheduledMessageFloor > 0 || s.Origin != "scheduled" {
			s.Unattended = false
		}
		s.scheduledMessageFloor = 0
		s.ownedSchedule, s.scheduleSilent = false, ""
		s.scheduleDeferred = nil
	}
}

// AttachmentDigest identifies the bytes explicitly supplied in this chat, including
// extraction output. A same-named replacement does not inherit that permission.
func (s *Session) AttachmentDigest(resolved string) (string, bool) {
	if s.AttachmentOwner != nil {
		return s.AttachmentOwner.AttachmentDigest(resolved)
	}
	root, _ := s.WorkspaceLocation()
	rel, err := filepath.Rel(root, resolved)
	// Windows may expand the workspace's short name when opening a file.
	// Compare both resolved paths without holding the chat lock.
	if err != nil || strings.HasPrefix(rel, "..") {
		if !strings.EqualFold(filepath.Base(filepath.Dir(resolved)), "attachments") {
			return "", false
		}
		actual, rootErr := RealPath(root)
		if rootErr != nil {
			return "", true
		}
		rel, err = filepath.Rel(actual, resolved)
	}
	rel = filepath.ToSlash(rel)
	if err != nil || !strings.HasPrefix(strings.ToLower(rel), "attachments/") {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.Messages) - 1; i >= 0; i-- {
		if s.Messages[i].Role != "user" {
			continue
		}
		for _, file := range s.Messages[i].Attachments {
			if file.Path == rel || file.Path+".txt" == rel {
				if !file.UserAttached {
					return "", true
				}
				if file.Path == rel {
					return file.SHA256, true
				}
				return file.TextSHA256, true
			}
		}
	}
	return "", true
}

func (s *Session) MessagesCopy() []events.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.Message(nil), s.Messages...)
}

// RecentImagePaths finds the current user's raster attachments for a local edit.
func (s *Session) RecentImagePaths() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := max(s.scheduledMessageFloor, len(s.Messages)-64)
	for index := len(s.Messages) - 1; index >= start; index-- {
		message := s.Messages[index]
		if message.Role != "user" || s.scheduleDeferred[message.ID] {
			continue
		}
		var paths []any
		for _, attached := range message.Attachments {
			switch strings.ToLower(filepath.Ext(attached.Path)) {
			case ".png", ".jpg", ".jpeg", ".gif", ".webp":
				paths = append(paths, attached.Path)
			}
			if len(paths) > 4 {
				break
			}
		}
		return paths
	}
	return nil
}

// RunMessages retains only the new turn's model input during an owned schedule.
func (s *Session) RunMessages() []events.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.Messages[min(s.scheduledMessageFloor, len(s.Messages)):]
	result := make([]events.Message, 0, len(current))
	for _, message := range current {
		if !s.scheduleDeferred[message.ID] {
			result = append(result, message)
		}
	}
	return result
}

func (s *Session) ReplaceRunMessages(messages []events.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	floor := min(s.scheduledMessageFloor, len(s.Messages))
	deferred := make([]events.Message, 0, len(s.scheduleDeferred))
	for _, message := range s.Messages[floor:] {
		if s.scheduleDeferred[message.ID] {
			deferred = append(deferred, message)
		}
	}
	s.Messages = append(append(s.Messages[:floor], messages...), deferred...)
}
func (s *Session) ReplaceMessages(messages []events.Message) {
	s.mu.Lock()
	s.Messages = append([]events.Message(nil), messages...)
	s.mu.Unlock()
}

// MoveMessagesToEnd places queued user turns after the step that was in flight
// when they arrived. It updates one bounded slice once at the step boundary;
// submission itself remains O(1).
func (s *Session) MoveMessagesToEnd(ids []string) []events.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	kept := make([]events.Message, 0, len(s.Messages))
	movedByID := make(map[string]events.Message, len(ids))
	for _, message := range s.Messages {
		if wanted[message.ID] {
			movedByID[message.ID] = message
		} else {
			kept = append(kept, message)
		}
	}
	moved := make([]events.Message, 0, len(ids))
	for _, id := range ids {
		if message, ok := movedByID[id]; ok {
			moved = append(moved, message)
		}
	}
	s.Messages = append(kept, moved...)
	return append([]events.Message(nil), moved...)
}

func (s *Session) RemoveMessages(ids []string) []events.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	kept := make([]events.Message, 0, len(s.Messages))
	removedByID := make(map[string]events.Message, len(ids))
	for _, message := range s.Messages {
		if wanted[message.ID] {
			removedByID[message.ID] = message
		} else {
			kept = append(kept, message)
		}
	}
	removed := make([]events.Message, 0, len(ids))
	for _, id := range ids {
		if message, ok := removedByID[id]; ok {
			removed = append(removed, message)
		}
	}
	s.Messages = kept
	return removed
}

// SetRunPin records the message that starts the running turn. Compaction may
// never touch it or anything after it: that span is the task being answered.
// An empty id means no run is in flight and nothing is pinned.
func (s *Session) SetRunPin(id string) {
	s.mu.Lock()
	s.runPinID = id
	s.mu.Unlock()
}

// RunPin returns the pinned run-start message id, or "" when no run is in flight.
func (s *Session) RunPin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runPinID
}

// RunPinFromTail picks the first message of the newest block of user messages,
// which is what a run answers: one message normally, several when they queued.
// Harness history appended while the run starts does not move that pin.
//
// A chat with no user message pins its last message rather than returning "".
// An empty pin means "no run in flight, nothing protected", and degrading to
// that silently is the one failure that loses the task again.
func RunPinFromTail(messages []events.Message) string {
	if len(messages) == 0 {
		return ""
	}
	newestUser := -1
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role == "user" {
			newestUser = index
			break
		}
	}
	if newestUser < 0 {
		return messages[len(messages)-1].ID
	}
	first := newestUser
	for first > 0 && messages[first-1].Role == "user" {
		first--
	}
	return messages[first].ID
}

func (s *Session) DropLastMessage() (events.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.Messages) == 0 {
		return events.Message{}, false
	}
	last := s.Messages[len(s.Messages)-1]
	s.Messages = s.Messages[:len(s.Messages)-1]
	return last, true
}

type MessageCount struct {
	Tokens    int
	Estimated bool
}

func (s *Session) SetMessageCounts(values map[string]MessageCount) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.Messages {
		if value, ok := values[s.Messages[index].ID]; ok {
			s.Messages[index].Tokens = value.Tokens
			s.Messages[index].Estimated = value.Estimated
		}
	}
}

type scheduledRunKey struct{}

func WithScheduledRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledRunKey{}, true)
}
func IsScheduledRun(ctx context.Context) bool {
	scheduled, _ := ctx.Value(scheduledRunKey{}).(bool)
	return scheduled
}

func agentToolset(agent config.Agent) map[string]bool {
	enabled := map[string]bool{}
	for _, name := range config.FullToolset() {
		enabled[name] = false
	}
	for _, name := range agent.Toolset {
		enabled[name] = true
	}
	return enabled
}

// started says the chat has had a message: one sent, one queued, or a run.
func (s Snapshot) started() bool {
	if s.Run.LastRunID != "" || s.QueuedMessages > 0 || s.ModelTurns > 0 {
		return true
	}
	for _, message := range s.Messages {
		if message.Role == "user" {
			return true
		}
	}
	return false
}
