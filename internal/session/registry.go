package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	workspaceinfo "harness/internal/workspace"
)

type deferredChat struct {
	entry ListEntry
	load  func()
	once  sync.Once
}

type issuedIDs struct {
	Chat int64 `json:"chat"`
	Run  int64 `json:"run"`
}

type Registry struct {
	profileGate      sync.RWMutex
	deferred         map[string]*deferredChat
	mu               sync.Mutex
	sessions         map[string]*Session
	issued, savedIDs issuedIDs
	loadedIDs        bool
	connections      func(string) (*config.Connection, bool)
	bus              *events.Bus
	writers          *events.Writers
	config           func() config.Config
	memory           func(context.Context, string, string) (string, string, error)
	agentMemory      func(context.Context, string, string) (string, string, error)
	// the machine layer takes no id — it is one layer for the box.
	machineMemory     func(context.Context, string) (string, string, error)
	workspaces        *workspaceinfo.Manager
	skillsRoot        string
	skillStateRoot    string
	operatorRoot      string
	scratchRoot       string
	chatRoot          string
	dataRoot          string
	profileRoot       string
	repositoryGrant   func(string) error
	repositoryRevoke  func(string) error
	registeredFolders map[string]bool
}

func NewRegistry(bus *events.Bus, writers *events.Writers, connections func(string) (*config.Connection, bool), _ int, settings func() config.Config) *Registry {
	return &Registry{deferred: map[string]*deferredChat{}, sessions: map[string]*Session{}, connections: connections, bus: bus, writers: writers, config: settings}
}
func (r *Registry) SetMemoryLoader(loader func(context.Context, string, string) (string, string, error)) {
	r.memory = loader
}
func (r *Registry) SetAgentMemoryLoader(loader func(context.Context, string, string) (string, string, error)) {
	r.agentMemory = loader
}
func (r *Registry) SetMachineMemoryLoader(loader func(context.Context, string) (string, string, error)) {
	r.machineMemory = loader
}
func (r *Registry) SetWorkspaceManager(manager *workspaceinfo.Manager) { r.workspaces = manager }

// SwitchProfile replaces the idle registry's storage namespace in place. The
// scheduler and runner retain this registry pointer, so changing profiles does
// not restart the process or leave either component writing to the old root.
func (r *Registry) SwitchProfile(writers *events.Writers, memory, agentMemory func(context.Context, string, string) (string, string, error), manager *workspaceinfo.Manager, profileRoot string) error {
	r.profileGate.Lock()
	defer r.profileGate.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.sessions {
		entry := item.listEntry()
		if entry.QueuedMessages > 0 || (entry.IsRunning() && entry.Status != "held") {
			return fmt.Errorf("stop the run first")
		}
	}
	r.sessions = map[string]*Session{}
	r.deferred = map[string]*deferredChat{}
	r.writers = writers
	r.memory, r.agentMemory, r.workspaces = memory, agentMemory, manager
	r.setProfileRootLocked(profileRoot)
	return nil
}

func (r *Registry) ReserveChatIDs(ids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		r.reserveChatIDLocked(id)
	}
}

func (r *Registry) reserveChatIDLocked(id string) {
	if id == "main" {
		r.issued.Chat = max(r.issued.Chat, 1)
	} else if suffix, ok := strings.CutPrefix(id, "s"); ok {
		if value, err := strconv.ParseInt(suffix, 10, 64); err == nil {
			r.issued.Chat = max(r.issued.Chat, value)
		}
	}
}

func (r *Registry) loadIssuedIDsLocked() error {
	if r.loadedIDs || r.profileRoot == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(r.profileRoot, "issued-ids.json"))
	if err == nil {
		var saved issuedIDs
		if err := json.Unmarshal(data, &saved); err != nil || saved.Chat < 0 || saved.Run < 0 {
			r.noteIDStorageError("id_record_read", "invalid_args", nil)
			return fmt.Errorf("profile ID record is invalid")
		}
		r.savedIDs = saved
		r.issued.Chat = max(r.issued.Chat, saved.Chat)
		r.issued.Run = max(r.issued.Run, saved.Run)
	} else if os.IsNotExist(err) {
		// An upgraded profile may still have scratch folders from older releases.
		entries, scanErr := os.ReadDir(r.scratchRoot)
		if scanErr != nil && !os.IsNotExist(scanErr) {
			return r.noteIDStorageError("id_record_read", "internal", scanErr)
		}
		for _, entry := range entries {
			r.reserveChatIDLocked(entry.Name())
		}
	} else {
		return r.noteIDStorageError("id_record_read", "internal", err)
	}
	r.loadedIDs = true
	return nil
}

func (r *Registry) saveIssuedIDsLocked(next issuedIDs) error {
	if r.profileRoot != "" && next != r.savedIDs {
		file, err := os.CreateTemp(r.profileRoot, ".issued-ids-*")
		if err != nil {
			return r.noteIDStorageError("id_record_prepare", "internal", err)
		}
		defer os.Remove(file.Name())
		err = json.NewEncoder(file).Encode(next)
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			return r.noteIDStorageError("id_record_write", "internal", err)
		}
		if err := os.Rename(file.Name(), filepath.Join(r.profileRoot, "issued-ids.json")); err != nil {
			return r.noteIDStorageError("id_record_replace", "internal", err)
		}
		r.savedIDs = next
	}
	r.issued = next
	return nil
}

func (r *Registry) noteIDStorageError(step, class string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		class = "denied"
	}
	r.bus.Publish(events.New(events.Error, "", "", map[string]any{"where": step, "class": class}))
	return err
}

// PersistIDFloor saves IDs discovered at startup before their last journal can be deleted.
func (r *Registry) PersistIDFloor(runFloor int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.loadIssuedIDsLocked(); err != nil {
		return err
	}
	next := r.issued
	next.Run = max(next.Run, runFloor)
	return r.saveIssuedIDsLocked(next)
}

func (r *Registry) AllocateRunID(floor int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.loadIssuedIDsLocked(); err != nil {
		return "", err
	}
	next := r.issued
	next.Run = max(next.Run, floor)
	if next.Run == math.MaxInt64 {
		return "", fmt.Errorf("run IDs exhausted")
	}
	next.Run++
	if err := r.saveIssuedIDsLocked(next); err != nil {
		return "", err
	}
	return fmt.Sprintf("r%d", next.Run), nil
}

// AllocateChatID takes the next chat id the way a new chat does (item 30u).
func (r *Registry) AllocateChatID() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.allocateChatIDLocked(false)
}

func (r *Registry) allocateChatIDLocked(allowMain bool) (string, error) {
	if err := r.loadIssuedIDsLocked(); err != nil {
		return "", err
	}
	next := r.issued
	if next.Chat == 0 && allowMain {
		next.Chat = 1
		if err := r.saveIssuedIDsLocked(next); err != nil {
			return "", err
		}
		return "main", nil
	}
	next.Chat = max(next.Chat, 1)
	for next.Chat < math.MaxInt64 {
		next.Chat++
		id := fmt.Sprintf("s%d", next.Chat)
		if r.scratchRoot != "" {
			if _, err := os.Lstat(filepath.Join(r.scratchRoot, id)); !os.IsNotExist(err) {
				if err != nil {
					return "", err
				}
				continue
			}
		}
		if err := r.saveIssuedIDsLocked(next); err != nil {
			return "", err
		}
		return id, nil
	}
	return "", fmt.Errorf("chat IDs exhausted")
}
func (r *Registry) SetDataRoot(root string) { r.dataRoot = root }

func (r *Registry) SetProfileRoot(root string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setProfileRootLocked(root)
}

func (r *Registry) setProfileRootLocked(root string) {
	if root != "" {
		root = filepath.Clean(root)
	}
	if r.profileRoot != root {
		r.issued, r.savedIDs, r.loadedIDs = issuedIDs{}, issuedIDs{}, false
		r.registeredFolders = nil
	}
	r.profileRoot = root
	r.scratchRoot = filepath.Join(r.profileRoot, "scratch")
	r.chatRoot = filepath.Join(r.profileRoot, "chats")
}
func (r *Registry) SetSkillsRoot(root string)     { r.skillsRoot = filepath.Clean(root) }
func (r *Registry) SetSkillStateRoot(root string) { r.skillStateRoot = filepath.Clean(root) }
func (r *Registry) SetOperatorRoot(root string)   { r.operatorRoot = filepath.Clean(root) }
func (r *Registry) SetRepositoryAccess(grant, revoke func(string) error) {
	r.repositoryGrant = grant
	r.repositoryRevoke = revoke
}
func (r *Registry) Create(label, agentID, workspace string) (*Session, error) {
	return r.create(label, agentID, workspace, nil, "b", "")
}
func (r *Registry) CreateScheduled(label, agentID string, unattended bool) (*Session, error) {
	return r.create(label, agentID, "", nil, "b", "scheduled", unattended)
}

func (r *Registry) CreateRole(label, agentID, workspace, role string) (*Session, error) {
	return r.create(label, agentID, workspace, nil, role, "")
}
func (r *Registry) CreateOperatorRole(label, agentID, workspace, role string) (*Session, error) {
	return r.create(label, agentID, workspace, nil, role, "operator")
}
func (r *Registry) CreateLike(sourceID string) (*Session, error) {
	return r.createLike(sourceID, "")
}
func (r *Registry) CreateOperatorLike(sourceID string) (*Session, error) {
	return r.createLike(sourceID, "operator")
}
func (r *Registry) createLike(sourceID, createdBy string) (*Session, error) {
	source, ok := r.Get(sourceID)
	if !ok {
		return nil, fmt.Errorf("source session not found")
	}
	snapshot := source.Snapshot()
	enabled := make(map[string]bool, len(snapshot.Tools))
	for _, tool := range snapshot.Tools {
		enabled[tool.Name] = tool.Enabled
	}
	agentID := snapshot.AgentID
	agent, found := r.config().AgentByOwnerID(snapshot.OwnerID)
	if found {
		agentID = config.AgentID(agent.Name)
	}
	if !found {
		agentID = r.config().DefaultAgentID()
		if agentID == "" {
			agentID = snapshot.ConnectionID
		}
	}
	return r.create("", agentID, "", enabled, "b", createdBy)
}

// Restore rehydrates a retained chat into a fresh operational tape. The
// retained transcript is the authority; the new session.created event seeds
// this launch's discardable projector and log generation from that state.
func (r *Registry) Restore(saved Snapshot) (*Session, error) {
	return r.RestoreWithTranscript(saved, nil)
}

// RestoreWithTranscript is Restore carrying the chat's visible transcript, as
// projected from its retained journal, in the session.created event. A restore
// opens a new log generation with no predecessor, so without it the projector
// starts the chat empty while its messages come back whole.
func (r *Registry) RestoreWithTranscript(saved Snapshot, transcript any, fileWorkspaces ...map[int]string) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if saved.ID == "" {
		return nil, fmt.Errorf("restore session: missing id")
	}
	if _, exists := r.sessions[saved.ID]; exists {
		return nil, fmt.Errorf("restore session %s: duplicate id", saved.ID)
	}
	agentID := saved.AgentID
	if agentID == "" && saved.ConnectionID != "" {
		if legacy, found := r.config().ProfileForConnection(saved.ConnectionID); found {
			agentID = config.AgentID(legacy.Name)
		}
	}
	agent, ok := r.resolveAgent(agentID)
	if saved.OwnerID != "" {
		agent, ok = r.config().AgentByOwnerID(saved.OwnerID)
	}
	if !ok && saved.OwnerID == "" {
		return nil, fmt.Errorf("restore session %s: unknown agent %s", saved.ID, agentID)
	}
	if !ok {
		agent = &config.Agent{Name: firstNonempty(saved.AgentName, agentID)}
		saved.ReadOnlyHistory = true
	}
	if saved.OwnerID == "" || saved.OwnerID != agent.OwnerID {
		saved.AgentMemoryContent, saved.AgentMemoryPath = "", ""
	}
	createdAt, err := time.Parse(time.RFC3339Nano, saved.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("restore session %s created_at: %w", saved.ID, err)
	}
	logPath, err := r.writers.OpenSession(saved.ID)
	if err != nil {
		return nil, err
	}
	run := saved.Run
	if run.Status != "idle" {
		run.Status, run.RunID, run.QueuePosition, run.Partial = "idle", "", 0, ""
		run.LastStopReason = "aborted_mid_run"
	}
	tools, calls := map[string]bool{}, map[string]int{}
	schemaTokens, marginalTokens := map[string]int{}, map[string]int{}
	for _, tool := range saved.Tools {
		tools[tool.Name], calls[tool.Name] = tool.Enabled, tool.Calls
		schemaTokens[tool.Name], marginalTokens[tool.Name] = tool.SchemaTokens, tool.MarginalTokens
	}
	if saved.RestoreConfiguredTools {
		tools = agentToolset(*agent)
	} else if !agent.ToolsetCustomized && agentToolset(*agent)["visualization"] {
		upgradeVisualizationToolset(tools)
	}
	role := "b"
	readOnlyHistory := saved.ReadOnlyHistory || saved.Role == "c" || saved.Role == "d"
	connectionID := saved.ConnectionID
	var connection *config.Connection
	var connectionFound bool
	if connectionID == "" {
		connectionID = agent.ConnectionFor(role)
		connection, connectionFound = r.agentConnection(config.AgentID(agent.Name), role)
		if connectionFound {
			connectionID = connection.ID
		}
	} else {
		connection, connectionFound = r.connections(connectionID)
	}
	connectionRunnable, connectionReason := restoredConnectionRunnable(connectionID, connectionFound, saved.Runnable, saved.NotRunnableReason)
	workspace := firstNonempty(saved.WorkspaceDir, saved.Workspace)
	workspaceMissing, runnable, notRunnableReason := saved.WorkspaceMissing, connectionRunnable, connectionReason
	if saved.Scratch && !readOnlyHistory {
		if r.chatRoot != "" {
			store := chatstore.New(r.chatRoot)
			legacy := filepath.Join(r.scratchRoot, saved.ID)
			var migrated bool
			workspace, migrated, err = store.Migrate(legacy, saved.ID, saved.Label, createdAt)
			if os.IsNotExist(err) {
				workspace, err = store.Create(saved.ID, saved.Label, createdAt)
			}
			if err != nil {
				return nil, fmt.Errorf("restore chat storage: %w", err)
			}
			if migrated {
				log.Printf("migrated chat %s from %s to %s", saved.ID, legacy, workspace)
			}
		} else if r.scratchRoot != "" {
			workspace = filepath.Join(r.scratchRoot, saved.ID)
		}
		if err := os.MkdirAll(workspace, 0o700); err != nil {
			workspaceMissing, runnable = true, false
			notRunnableReason = fmt.Sprintf("scratch folder is unavailable: %s: %v", workspace, err)
		} else {
			workspaceMissing = false
			if connectionFound {
				runnable, notRunnableReason = true, ""
			}
		}
	} else if info, statErr := os.Stat(workspace); statErr != nil || !info.IsDir() {
		workspaceMissing, runnable = true, false
		notRunnableReason = fmt.Sprintf("folder is missing: %s", workspace)
	} else if workspaceMissing {
		workspaceMissing, runnable, notRunnableReason = false, connectionRunnable, connectionReason
	}
	if readOnlyHistory {
		runnable, notRunnableReason = false, "Read-only history"
	}
	connectionLabel := saved.BConnection
	if connectionFound {
		connectionLabel = connection.Label
	}
	s := &Session{
		ID: saved.ID, Label: saved.Label, OwnerID: saved.OwnerID, AgentID: config.AgentID(agent.Name), ConnectionID: connectionID,
		AgentName: saved.AgentName, BConnection: connectionLabel, Role: role, SkillsRoot: r.skillsRoot, SkillStateRoot: r.skillStateRoot, OperatorRoot: r.operatorRoot, PromptAddendum: agent.Prompt, NetworkBoundary: saved.NetworkBoundary, NetworkBoundarySet: saved.NetworkBoundarySet, MediaCapabilities: saved.MediaCapabilities, MediaCapabilitiesSet: saved.MediaCapabilitiesSet,
		Workspace: workspace, WorkspaceMissing: workspaceMissing, Scratch: saved.Scratch,
		ProjectBlock: saved.ProjectContent, ProjectFiles: append([]string(nil), saved.ProjectFiles...), ProjectNotes: append([]string(nil), saved.ProjectNotes...), ProjectRoots: append([]string(nil), saved.ProjectRoots...),
		Run: run, ToolsEnabled: tools, ToolCalls: calls, LastSeen: map[string]time.Time{}, CreatedAt: createdAt,
		Closed: saved.Closed, ReadOnlyHistory: readOnlyHistory, NamePinned: saved.NamePinned, Origin: saved.Origin, Owner: saved.Owner, Messages: append([]events.Message(nil), saved.Messages...), Budget: saved.Budget,
		tasks:               append([]events.TaskItem(nil), saved.Tasks...),
		externalContentSeen: saved.ExternalContentSeen,
		outsideSource:       saved.OutsideSource,
		untrustedConfirmOff: saved.UntrustedConfirmOff,
		modelOverride:       saved.ModelOverride,
		pendingModel:        saved.PendingModel,
		LogPath:             logPath, Runnable: runnable, NotRunnableReason: notRunnableReason,
		toolResultDirectory: r.writers.ToolResultDirectory(saved.ID),
		retainedResults:     r.writers.RetainedResults(),
		LoadFolderMemory:    r.folderLoader(connectionID), MemoryBlock: saved.MemoryContent, MemoryPath: saved.MemoryPath, AgentMemoryBlock: saved.AgentMemoryContent, AgentMemoryPath: saved.AgentMemoryPath,
		SchemaTokens: schemaTokens, MarginalTokens: marginalTokens, queuedMessages: saved.QueuedMessages, queuedMessageIDs: append([]string(nil), saved.QueuedMessageIDs...),
		modelTurns: saved.ModelTurns, compactionCount: saved.CompactionCount, compactionTokenDelta: saved.CompactionTokenDelta,
		compactionModelCalls: saved.CompactionModelCalls, compactionPrompt: saved.CompactionPrompt, compactionCompletion: saved.CompactionCompletion,
	}
	if !s.NetworkBoundarySet {
		s.NetworkBoundary = NetworkBoundary(r.config())
		s.NetworkBoundarySet = true
	}
	if !s.MediaCapabilitiesSet {
		s.MediaCapabilities = MediaCapabilities(r.config(), connection, tools)
		s.MediaCapabilitiesSet = true
	}
	if r.workspaces != nil && !s.WorkspaceMissing {
		r.configureProjects(s)
	}
	r.sessions[s.ID] = s
	r.reserveChatIDLocked(s.ID)
	data := map[string]any{"workspace_dir": s.Workspace, "session": s.SnapshotUnlocked(), "restored": true}
	if transcript != nil {
		data["chat"] = transcript
	}
	if len(fileWorkspaces) > 0 && len(fileWorkspaces[0]) > 0 {
		data["tool_workspaces"] = fileWorkspaces[0]
	}
	r.bus.Publish(events.New(events.SessionCreated, s.ID, "", data))
	return s, nil
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
func (r *Registry) create(label, agentID, workspace string, enabled map[string]bool, role, createdBy string, unattended ...bool) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createLocked(label, agentID, workspace, enabled, role, createdBy, unattended...)
}

func (r *Registry) createLocked(label, agentID, workspace string, enabled map[string]bool, role, createdBy string, unattended ...bool) (*Session, error) {
	agent, ok := r.resolveAgent(agentID)
	if !ok {
		return nil, fmt.Errorf("agent_id: unknown agent %s", agentID)
	}
	agentID = config.AgentID(agent.Name)
	if role == "" {
		role = "b"
	}
	if role != "b" {
		return nil, fmt.Errorf("role must be b")
	}
	connectionID := agent.ConnectionFor(role)
	connection, ok := r.config().AgentConnection(agentID, role)
	if !ok {
		connection, ok = r.connections(connectionID)
	}
	if !ok {
		if connectionID == "" {
			return nil, fmt.Errorf("agent_id: %s has no model connection assigned", agent.Name)
		}
		return nil, fmt.Errorf("agent_id: %s connection %s was not found", role, connectionID)
	}
	connectionID = connection.ID
	id, err := r.allocateChatIDLocked(createdBy != "scheduled" && len(r.sessions) == 0)
	if err != nil {
		return nil, fmt.Errorf("reserve chat ID: %w", err)
	}
	createdAt := time.Now().UTC()
	// a chat with no name has NO NAME. It used to be called
	// after its own id - s14 - which told the operator nothing and was never
	// something he wrote. The tab reads "new chat" until his first message
	// names it.
	scratch := workspace == ""
	if scratch {
		if r.chatRoot == "" {
			return nil, fmt.Errorf("chat storage is unavailable")
		}
		var createErr error
		root := r.chatRoot
		if createdBy == "scheduled" {
			root = filepath.Join(root, "Scheduled")
		}
		workspace, createErr = chatstore.New(root).Create(id, label, createdAt)
		if createErr != nil {
			return nil, createErr
		}
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, err
	}
	setup := workspaceinfo.Setup{Dir: abs}
	if r.workspaces != nil {
		setup, err = r.workspaces.Inspect(abs, r.excludeProjectPath(abs, scratch))
		if err != nil {
			return nil, err
		}
		abs = setup.Dir
	}
	logPath, err := r.writers.OpenSession(id)
	if err != nil {
		return nil, err
	}
	runnable, reason := runnable(connection, r.config().Context.Accounting)
	tools := enabled
	if tools == nil {
		tools = agentToolset(*agent)
	}
	memoryBlock, memoryPath := "", ""
	if r.memory != nil {
		memoryBlock, memoryPath, err = r.folderMemory(scratch, abs, agent.B)
		if err != nil {
			return nil, err
		}
	}
	agentMemoryBlock, agentMemoryPath := "", ""
	if r.agentMemory != nil {
		agentMemoryBlock, agentMemoryPath, err = r.agentMemory(context.Background(), agent.OwnerID, agent.B)
		if err != nil {
			return nil, err
		}
	}
	// the machine layer, loaded the same way and under the same budget.
	// It takes no id, because there is one machine.
	machineMemoryBlock, machineMemoryPath := "", ""
	if r.machineMemory != nil {
		machineMemoryBlock, machineMemoryPath, err = r.machineMemory(context.Background(), agent.B)
		if err != nil {
			return nil, err
		}
	}
	settings := r.config()
	session := &Session{LoadFolderMemory: r.folderLoader(connectionID), ID: id, Label: label, OwnerID: agent.OwnerID, AgentID: agentID, ConnectionID: connectionID, AgentName: agent.Name, BConnection: connection.Label, Role: role, SkillsRoot: r.skillsRoot, SkillStateRoot: r.skillStateRoot, OperatorRoot: r.operatorRoot, PromptAddendum: agent.Prompt, NetworkBoundary: NetworkBoundary(settings), NetworkBoundarySet: true, MediaCapabilities: MediaCapabilities(settings, connection, tools), MediaCapabilitiesSet: true, Workspace: abs, WorkspaceMissing: setup.Missing, Scratch: scratch, ProjectBlock: setup.Instructions.Block, ProjectFiles: setup.Instructions.Files, ProjectNotes: setup.Instructions.Notes, Run: RunState{Status: "idle"}, ToolsEnabled: tools, ToolCalls: map[string]int{}, LastSeen: map[string]time.Time{}, CreatedAt: createdAt, LogPath: logPath, Runnable: runnable, NotRunnableReason: reason, DegradedNotes: degradedFeatures(connection, settings.Context.Accounting), MemoryBlock: memoryBlock, MemoryPath: memoryPath, AgentMemoryBlock: agentMemoryBlock, AgentMemoryPath: agentMemoryPath, MachineMemoryBlock: machineMemoryBlock, MachineMemoryPath: machineMemoryPath, MemoryMaxTokens: settings.Memory.MaxTokens, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}, toolResultDirectory: r.writers.ToolResultDirectory(id)}
	session.retainedResults = r.writers.RetainedResults()
	if r.workspaces != nil && !setup.Missing {
		r.configureProjects(session)
	}
	if createdBy == "scheduled" {
		session.Origin = "scheduled"
		session.Unattended = len(unattended) > 0 && unattended[0]
	}
	session.Messages = []events.Message{}
	session.Budget = initialBudget(connection)
	r.sessions[id] = session
	r.bus.Publish(events.New(events.SessionCreated, id, "", map[string]any{"workspace_dir": abs, "session": session.Snapshot(), "created_by": createdBy}))
	if len(setup.Instructions.Files) > 0 {
		r.bus.Publish(events.New(events.ProjectInstructions, id, "", map[string]any{"block": setup.Instructions.Block, "files": setup.Instructions.Files, "tokens": setup.Instructions.Tokens, "notes": setup.Instructions.Notes, "lazy": false}))
	}
	return session, nil
}

func NetworkBoundary(settings config.Config) string {
	if !settings.Shell.ServiceAccount.Enabled {
		return ""
	}
	reachable := "loopback and the configured model server"
	if len(settings.Shell.AllowedModelRanges) > 0 {
		reachable += ", plus the user-configured ranges " + strings.Join(settings.Shell.AllowedModelRanges, ", ")
	}
	if settings.Shell.AllowLocalNetwork && len(settings.Shell.ConfirmedLocalSubnets) > 0 {
		reachable += ", plus the user-confirmed LAN subnets " + strings.Join(settings.Shell.ConfirmedLocalSubnets, ", ")
	}
	return "Network boundary: service-context shell may reach " + reachable + "; fetch_url may reach any address this PC reaches except this Agent_b listener; when another target is needed, offer Run as you for approval under the user's non-elevated identity."
}

// MediaCapabilities is captured when a chat opens so its capability claims
// follow that chat's connection and toolset without changing mid-session.
func MediaCapabilities(settings config.Config, connection *config.Connection, enabled map[string]bool) string {
	render := "Raster rendering from code is unavailable because run_script is not enabled."
	if enabled["run_script"] {
		render = "You can render PNG or JPEG files from code with run_script using Windows PowerShell System.Drawing; files written in the workspace are delivered when the run ends."
	}
	// 2wb: what the harness does with an attachment, never the probe's verdict.
	read := "An attached image is sent as its OCR text; an attached PDF is included in the message; if the server refuses one, its text is sent instead."
	if connection != nil && connection.NativeImageInput() {
		read = "An attached image or PDF is included in the message; if the server refuses one, its text is sent instead."
	} else if connection != nil && !connection.NativeDocumentInput() {
		read = "An attached image or PDF is sent as its extracted text."
	}
	makePictures := "Making pictures is not set up."
	chatConnection := ""
	if connection != nil {
		chatConnection = connection.ID
	}
	if _, found := config.ResolveImageBackend(settings, chatConnection); enabled["image"] && found { // item 345
		makePictures = "You can make and change pictures with the image tool."
	}
	// item 34y: no format preference by instruction (approved 2026-12-06).
	return "Image capabilities: " + render + " " + read + " " + makePictures
}

func (r *Registry) excludeProjectPath(workspace string, scratch bool) func(string) bool {
	profile := r.profileRoot
	return func(path string) bool {
		if scratch && PathWithin(workspace, path) {
			return false
		}
		return (r.dataRoot != "" && PathWithin(r.dataRoot, path)) || (profile != "" && PathWithin(profile, path))
	}
}

func (r *Registry) projectTouch(item *Session) func(string) {
	exclude := r.excludeProjectPath(item.Workspace, item.Scratch)
	return func(relative string) {
		snapshot := item.Snapshot()
		root := snapshot.WorkspaceDir
		target := filepath.FromSlash(relative)
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		if exclude(target) {
			return
		}
		info, statErr := os.Stat(target)
		if statErr == nil && !info.IsDir() {
			target = filepath.Dir(target)
		}
		project := memory.RepoRoot(target)
		if project == "" {
			project = target
		}
		if exclude(project) {
			return
		}
		addition, loadErr := workspaceinfo.LoadInstructions(project, "", exclude)
		if loadErr != nil {
			r.bus.Publish(events.New(events.Error, item.ID, "", map[string]any{"where": "project_instructions", "message": loadErr.Error()}))
			return
		}
		memoryBlock := ""
		if item.LoadFolderMemory != nil {
			memoryBlock, _, _ = item.LoadFolderMemory(project)
		}
		newRoot := item.appendProjectRoot(project, memoryBlock)
		if item.AppendProject(addition.Block, addition.Files, addition.Notes) {
			r.bus.Publish(events.New(events.ProjectInstructions, item.ID, "", map[string]any{"block": addition.Block, "files": addition.Files, "tokens": addition.Tokens, "notes": addition.Notes, "roots": item.Snapshot().ProjectRoots, "lazy": true}))
		} else if newRoot {
			r.bus.Publish(events.New(events.SessionUpdated, item.ID, "", map[string]any{"project_roots": item.Snapshot().ProjectRoots}))
		}
	}
}

type folderSelection struct {
	path       string
	registered bool
}

type FolderChange struct {
	NextPath *string `json:"next_path,omitempty"`
	Problem  string  `json:"problem,omitempty"`
}

func (s *Session) folderChangeLocked() FolderChange {
	change := FolderChange{Problem: s.folderProblem}
	if s.pendingFolder != nil {
		path := s.pendingFolder.path
		change.NextPath = &path
	}
	return change
}

func (r *Registry) FolderChange(id string) (FolderChange, bool) {
	item, ok := r.Get(id)
	if !ok {
		return FolderChange{}, false
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	return item.folderChangeLocked(), true
}

func (r *Registry) SetFolder(id, folder string) (Snapshot, FolderChange, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item := r.sessions[id]
	if item == nil {
		return Snapshot{}, FolderChange{}, fmt.Errorf("chat not found")
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	if !item.canChangeFolderLocked() {
		return Snapshot{}, FolderChange{}, fmt.Errorf("this chat's folder is fixed")
	}
	choice := folderSelection{path: folder}
	if folder != "" {
		if !filepath.IsAbs(folder) {
			return Snapshot{}, FolderChange{}, fmt.Errorf("choose an existing folder")
		}
		path, refusal := RepositoryRegistration(r.dataRoot, folder)
		if refusal != "" {
			return Snapshot{}, FolderChange{}, fmt.Errorf("%s", refusal)
		}
		registered, err := r.folderRegisteredLocked(path)
		if err != nil {
			return Snapshot{}, FolderChange{}, err
		}
		choice = folderSelection{path: path, registered: registered}
	}
	if (choice.path == "" && item.Scratch) || (choice.path != "" && !item.Scratch && SamePath(item.Workspace, choice.path)) {
		item.pendingFolder, item.folderProblem = nil, ""
		return item.SnapshotUnlocked(), FolderChange{}, nil
	}
	if err := item.checkFolderAttachmentsLocked(); err != nil {
		return Snapshot{}, FolderChange{}, err
	}
	if item.folderUsers > 0 || runInProgress(item.Run.Status) {
		item.pendingFolder, item.folderProblem = &choice, ""
		return item.SnapshotUnlocked(), item.folderChangeLocked(), nil
	}
	if item.submitting > 0 {
		return Snapshot{}, FolderChange{}, fmt.Errorf("wait for the current submission or upload to finish")
	}
	if err := r.bindFolderLocked(item, choice); err != nil {
		return Snapshot{}, FolderChange{}, err
	}
	item.pendingFolder, item.folderProblem = nil, ""
	return item.SnapshotUnlocked(), FolderChange{}, nil
}

func (s *Session) canChangeFolderLocked() bool {
	return !s.Closed && !s.ReadOnlyHistory && s.Owner != "phone" && s.Origin != "scheduled"
}

func (s *Session) checkFolderAttachmentsLocked() error {
	dir, err := os.Open(filepath.Join(s.Workspace, "attachments"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the current folder contains attachments")
	}
	defer dir.Close()
	if entries, err := dir.Readdirnames(1); len(entries) != 0 || !errors.Is(err, io.EOF) {
		return fmt.Errorf("the current folder contains attachments")
	}
	return nil
}

// ApplyPendingFolder runs before the scheduler dispatches the next run.
func (r *Registry) ApplyPendingFolder(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	item := r.sessions[id]
	if item == nil {
		return nil
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	if item.pendingFolder == nil || item.folderUsers > 0 || runInProgress(item.Run.Status) || item.submitting > 0 {
		return nil
	}
	choice := *item.pendingFolder
	item.pendingFolder = nil
	if !item.canChangeFolderLocked() {
		item.folderProblem = "This chat's folder is fixed."
		return errors.New(item.folderProblem)
	}
	if err := item.checkFolderAttachmentsLocked(); err != nil {
		item.folderProblem = err.Error()
		return err
	}
	if err := r.bindFolderLocked(item, choice); err != nil {
		item.folderProblem = err.Error()
		return err
	}
	return nil
}

func (r *Registry) bindFolderLocked(item *Session, choice folderSelection) error {
	id, folder := item.ID, choice.path
	scratch := folder == ""
	var err error
	if scratch {
		store := chatstore.New(r.chatRoot)
		entry, exists, findErr := store.Find(id)
		if findErr != nil {
			return findErr
		}
		folder = entry.Path
		if !exists {
			folder, err = store.Create(id, item.Label, item.CreatedAt)
			if err != nil {
				return err
			}
		}
	} else {
		path, refusal := RepositoryRegistration(r.dataRoot, folder)
		if refusal != "" {
			return fmt.Errorf("%s", refusal)
		}
		if !SamePath(path, choice.path) {
			return fmt.Errorf("the folder changed. Choose it again.")
		}
		if choice.registered {
			registered, regErr := r.folderRegisteredLocked(folder)
			if regErr != nil {
				return regErr
			}
			if !registered {
				return fmt.Errorf("access to the next folder was removed. Choose a folder.")
			}
		}
	}
	setup := workspaceinfo.Setup{Dir: folder}
	if r.workspaces != nil {
		setup, err = r.workspaces.Inspect(folder, r.excludeProjectPath(folder, scratch))
		if err != nil {
			return err
		}
	}
	memoryBlock, memoryPath := "", ""
	if r.memory != nil {
		memoryBlock, memoryPath, err = r.folderMemory(scratch, setup.Dir, item.ConnectionID)
		if err != nil {
			return err
		}
	}
	newRegistration := false
	if !scratch {
		registered, err := r.folderRegisteredLocked(folder)
		if err != nil {
			return err
		}
		if _, err := r.addRepositoryLocked(folder); err != nil {
			return err
		}
		newRegistration = !registered
	}
	var projectRoots []string
	if project := memory.RepoRoot(setup.Dir); r.workspaces != nil && !setup.Missing && project != "" {
		projectRoots = []string{project}
	}
	_, err = r.bus.PublishWithError(events.New(events.WorkspaceBound, id, "", map[string]any{
		"workspace_dir": setup.Dir, "workspace_missing": setup.Missing, "scratch": scratch,
		"project_content": setup.Instructions.Block, "project_files": setup.Instructions.Files, "project_notes": setup.Instructions.Notes,
		"project_roots": projectRoots, "memory_path": memoryPath, "memory_content": memoryBlock,
	}))
	if err != nil {
		if newRegistration {
			err = errors.Join(err, r.removeRepositoryLocked(folder))
		}
		return fmt.Errorf("save the chat's folder: %w", err)
	}
	item.Workspace, item.Scratch, item.WorkspaceMissing = setup.Dir, scratch, setup.Missing
	item.ProjectBlock, item.ProjectFiles, item.ProjectNotes = setup.Instructions.Block, setup.Instructions.Files, setup.Instructions.Notes
	item.ProjectRoots, item.ProjectMemoryBlocks = projectRoots, nil
	item.MemoryBlock, item.MemoryPath = memoryBlock, memoryPath
	item.ProjectRouting, item.ProjectTouch, item.ProjectAllowed = false, nil, nil
	if r.workspaces != nil && !setup.Missing {
		r.configureProjects(item)
	}
	if len(setup.Instructions.Files) > 0 {
		r.bus.Publish(events.New(events.ProjectInstructions, id, "", map[string]any{"block": setup.Instructions.Block, "files": setup.Instructions.Files, "tokens": setup.Instructions.Tokens, "notes": setup.Instructions.Notes, "lazy": false}))
	}
	return nil
}

func (r *Registry) configureProjects(item *Session) {
	item.ProjectRouting = true
	item.ProjectTouch = r.projectTouch(item)
	workspaceProject := memory.RepoRoot(item.Workspace)
	if len(item.ProjectRoots) == 0 {
		if workspaceProject != "" {
			item.ProjectRoots = append(item.ProjectRoots, workspaceProject)
		}
	}
	if item.LoadFolderMemory != nil {
		for _, root := range item.ProjectRoots {
			if workspaceProject != "" && SamePath(root, workspaceProject) {
				continue
			}
			if block, _, err := item.LoadFolderMemory(root); err == nil && block != "" {
				item.ProjectMemoryBlocks = append(item.ProjectMemoryBlocks, block)
			}
		}
	}
	item.ProjectAllowed = func(path string) bool {
		if r.config == nil {
			return false
		}
		real, err := RealPath(path)
		if err != nil {
			return false
		}
		for _, entry := range r.config().Shell.TrustedFolders {
			trusted, trustErr := RealPath(entry.Path)
			if trustErr == nil && PathWithin(trusted, real) {
				return true
			}
		}
		return false
	}
}
func (r *Registry) ClearWorkspaceMemory(workspace string) {
	for _, s := range r.List() {
		if strings.EqualFold(filepath.Clean(s.Workspace), filepath.Clean(workspace)) {
			s.mu.Lock()
			s.MemoryBlock = ""
			s.mu.Unlock()
		}
	}
}
func (r *Registry) ClearAgentMemory(agentID string) {
	for _, s := range r.List() {
		if s.AgentID == agentID {
			s.mu.Lock()
			s.AgentMemoryBlock = ""
			s.mu.Unlock()
		}
	}
}
func (r *Registry) RemoveAgentMemoryNote(agentID, note string) {
	for _, s := range r.List() {
		if s.AgentID != agentID {
			continue
		}
		s.mu.Lock()
		lines := strings.Split(s.AgentMemoryBlock, "\n")
		kept := lines[:0]
		for _, line := range lines {
			if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")) != strings.TrimSpace(note) {
				kept = append(kept, line)
			}
		}
		content := strings.Join(kept, "\n")
		changed := content != s.AgentMemoryBlock
		s.AgentMemoryBlock = content
		s.mu.Unlock()
		if changed {
			r.bus.Publish(events.New(events.SessionUpdated, s.ID, "", map[string]any{"agent_memory_content": content}))
		}
	}
}
func (r *Registry) DeferChat(entry ListEntry, load func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deferred[entry.ID] = &deferredChat{entry: entry, load: load}
}

func (r *Registry) Has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[id] != nil || r.deferred[id] != nil
}

func (r *Registry) Get(id string) (*Session, bool) {
	r.mu.Lock()
	item, deferred := r.sessions[id], r.deferred[id]
	r.mu.Unlock()
	if item != nil || deferred == nil {
		return item, item != nil
	}
	r.profileGate.RLock()
	defer r.profileGate.RUnlock()
	r.mu.Lock()
	current := r.deferred[id]
	r.mu.Unlock()
	if current == deferred {
		deferred.once.Do(func() {
			deferred.load()
			r.mu.Lock()
			delete(r.deferred, id)
			r.mu.Unlock()
		})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	item = r.sessions[id]
	return item, item != nil
}

// ApplyMirrored keeps the operational session in step with externally journalled
// events so that, after ownership moves here, the next model turn sees the same chat.
func (r *Registry) ApplyMirrored(event events.Event) error {
	item, ok := r.Get(event.SessionID)
	if !ok {
		return fmt.Errorf("session not found")
	}
	item.mu.Lock()
	defer item.mu.Unlock()
	raw, _ := json.Marshal(event.Data)
	var data struct {
		events.MessageAppendData
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &data)
	switch event.Type {
	case events.MessageAppended:
		if attached := data.Message.Attachments; len(attached) > 0 {
			item.externalContentSeen = true
			item.outsideSource = events.AttachedFileSource(attached[len(attached)-1].Path)
		}
		item.Messages = append(item.Messages, data.Message)
		if data.Reply != nil {
			item.Messages = append(item.Messages, *data.Reply)
		}
	case events.RunStarted:
		item.Run.Status, item.Run.RunID = "running", event.RunID
	case events.RunStopped, events.RunAborted:
		item.Run.Status, item.Run.RunID, item.Run.LastStopReason = "idle", "", data.Reason
	}
	return nil
}

func (r *Registry) SetMirrorOwner(id, owner string) error {
	item, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	item.mu.Lock()
	item.Owner = owner
	item.mu.Unlock()
	r.bus.Publish(events.New(events.SessionUpdated, id, "", map[string]any{"owner": owner}))
	return nil
}
func (r *Registry) Label(id string) string {
	if s, ok := r.Get(id); ok {
		return s.Label
	}
	return id
}

// ConnectionInUse names the chat holding a connection. the LABEL comes
// back with the id, because "in use by session s12" tells the user nothing he can
// act on — he knows his chats by their names, not by their ids.
func (r *Registry) ConnectionInUse(connectionID string) (string, bool) {
	id, _, used := r.ConnectionHolder(connectionID)
	return id, used
}

// ConnectionHolder returns the id and the label of the chat holding a connection.
// ConnectionHolder names an OPEN chat using a connection, which is what can block
// removing it.
//
// the settings journey found this by walking it: a CLOSED chat held the
// connection too, so "in use by the chat main — close that chat first" was returned
// for a chat that was already closed, and the connection could never be removed. The
// operator has 33 closed chats. Close-is-not-delete keeps a closed chat's
// binding as a RECORD of what it used, not as a claim on it; a closed chat that is
// reopened onto a connection that is gone already says so and offers to rebind.
func (r *Registry) ConnectionHolder(connectionID string) (string, string, bool) {
	for _, item := range r.List() {
		if item.ConnectionID != connectionID || item.IsClosed() {
			continue
		}
		return item.ID, item.Snapshot().Label, true
	}
	return "", "", false
}
func (r *Registry) ConnectionRunnable(connectionID string) (bool, string) {
	if connectionID == "" {
		return false, "this chat has no connection"
	}
	connection, ok := r.connections(connectionID)
	if !ok {
		return false, "connection " + connectionID + " no longer exists"
	}
	return runnable(connection, r.config().Context.Accounting)
}
func (r *Registry) AgentRunnable(agentID string) (bool, string) {
	return r.AgentRoleRunnable(agentID, "b")
}
func (r *Registry) AgentRoleRunnable(agentID, role string) (bool, string) {
	agent, ok := r.resolveAgent(agentID)
	if !ok {
		return false, "unknown agent " + agentID
	}
	if role != "b" {
		return false, "role must be b"
	}
	connection, ok := r.config().AgentConnection(agentID, role)
	if !ok {
		if agent.ConnectionFor(role) == "" {
			return false, "No model connection assigned"
		}
		return false, "connection for " + agentID + " no longer exists"
	}
	return runnable(connection, r.config().Context.Accounting)
}
func (r *Registry) resolveAgent(id string) (*config.Agent, bool) {
	cfg := r.config()
	if agent, ok := cfg.Agent(id); ok {
		return agent, true
	}
	for i := range cfg.Agents {
		if cfg.Agents[i].B == id {
			agent := cfg.Agents[i]
			return &agent, true
		}
	}
	for _, candidate := range cfg.Connections {
		if config.AgentID(candidate.Label) == id {
			// item 36j: an agent made for a connection thinks, as the shipped agent does
			return &config.Agent{Name: candidate.Label, B: candidate.ID, Toolset: config.FullToolset(), Thinking: true}, true
		}
	}
	if connection, ok := r.connections(id); ok {
		return &config.Agent{Name: connection.Label, B: connection.ID, Toolset: config.FullToolset(), Thinking: true}, true
	}
	return nil, false
}

func (r *Registry) agentConnection(agentID, role string) (*config.Connection, bool) {
	if connection, ok := r.config().AgentConnection(agentID, role); ok {
		return connection, true
	}
	agent, ok := r.resolveAgent(agentID)
	if !ok {
		return nil, false
	}
	return r.connections(agent.ConnectionFor(role))
}
func (r *Registry) List() []*Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	values := make([]*Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		values = append(values, s)
	}
	sort.Slice(values, func(i, j int) bool { return values[i].ID < values[j].ID })
	return values
}

// ListEntries reads just the registry fields needed to list or locate a chat.
func (r *Registry) ListEntries() []ListEntry {
	r.mu.Lock()
	items := make([]*Session, 0, len(r.sessions))
	entries := make([]ListEntry, 0, len(r.sessions)+len(r.deferred))
	for _, item := range r.sessions {
		items = append(items, item)
	}
	for id, item := range r.deferred {
		if r.sessions[id] == nil {
			entries = append(entries, item.entry)
		}
	}
	r.mu.Unlock()
	for _, item := range items {
		entries = append(entries, item.listEntry())
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return entries
}

// ReconcileChatHomes follows chat.json identities after Explorer moves them.
func (r *Registry) ReconcileChatHomes(entries []chatstore.Entry) {
	for _, entry := range entries {
		id, path := entry.Metadata.ID, entry.Path
		r.mu.Lock()
		item := r.sessions[id]
		if deferred := r.deferred[id]; deferred != nil && deferred.entry.Scratch {
			deferred.entry.Workspace = path
		}
		r.mu.Unlock()
		if item == nil {
			continue
		}
		item.mu.Lock()
		moved := item.Scratch && filepath.Clean(item.Workspace) != filepath.Clean(path)
		if moved {
			item.Workspace, item.WorkspaceMissing = path, false
		}
		item.mu.Unlock()
		if moved {
			r.bus.Publish(events.New(events.SessionUpdated, id, "", map[string]any{"session_id": id, "workspace": path}))
		}
	}
}
func (r *Registry) Rename(id, label string) error { return r.RenameBy(id, label, "user") }
func (r *Registry) RenameBy(id, label, by string) error {
	s, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	label = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(label, "\r", " "), "\n", " "))
	if label == "" {
		return fmt.Errorf("label is required")
	}
	if strings.EqualFold(label, "null") {
		return fmt.Errorf("label cannot be null")
	}
	if len([]rune(label)) > 80 {
		label = string([]rune(label)[:80])
	}
	if by == "aux" {
		by = "c"
	}
	if by != "user" && by != "c" {
		return fmt.Errorf("rename author is invalid")
	}
	s.mu.Lock()
	if by == "c" && s.NamePinned {
		s.mu.Unlock()
		return nil
	}
	s.Label = label
	if by == "user" {
		s.NamePinned = true
	}
	s.mu.Unlock()
	r.bus.Publish(events.New(events.SessionRenamed, id, "", map[string]any{"session_id": id, "label": label, "by": by}))
	return nil
}
func (r *Registry) SetConnection(id, connectionID string) error {
	if _, ok := r.connections(connectionID); !ok {
		return fmt.Errorf("connection_id: unknown connection %s", connectionID)
	}
	profile, ok := r.config().ProfileForConnection(connectionID)
	if !ok {
		return fmt.Errorf("connection_id: connection %s names an unknown agent profile", connectionID)
	}
	return r.SetAgent(id, config.AgentID(profile.Name))
}

func (r *Registry) SetAgent(id, agentID string) error {
	return r.setAgentConnection(id, agentID, "", true)
}

// AgentDefault is the PendingModel word for "use the agent's default".
const AgentDefault = "agent-default"

// SetChatModel is "Model for this chat" (item 345): a connection id keeps the
// chat's agent, tools and prompt and routes the chat to that model; "" or
// AgentDefault returns it to the agent's default. A running chat keeps its
// current model for this run and records the choice as pending.
func (r *Registry) SetChatModel(id, connectionID string) (pending bool, err error) {
	item, ok := r.Get(id)
	if !ok {
		return false, fmt.Errorf("session not found")
	}
	if connectionID == AgentDefault {
		connectionID = ""
	}
	if connectionID != "" {
		connection, ok := r.connections(connectionID)
		if !ok {
			return false, fmt.Errorf("connection_id: unknown connection %s", connectionID)
		}
		if runnable, reason := runnable(connection, r.config().Context.Accounting); !runnable {
			return false, fmt.Errorf("connection_id: %s", reason)
		}
	}
	if item.IsRunning() {
		word := connectionID
		if word == "" {
			word = AgentDefault
		}
		item.mu.Lock()
		item.pendingModel = word
		item.mu.Unlock()
		r.publishModelChoice(item)
		return true, nil
	}
	if err := r.setAgentConnection(id, item.AgentIDCopy(), connectionID, false); err != nil {
		return false, err
	}
	item.mu.Lock()
	item.modelOverride, item.pendingModel = connectionID != "", ""
	item.mu.Unlock()
	r.publishModelChoice(item)
	return false, nil
}

// ApplyPendingModel applies a choice made during a run, once the run has ended.
func (r *Registry) ApplyPendingModel(id string) error {
	item, ok := r.Get(id)
	if !ok {
		return nil
	}
	item.mu.Lock()
	pending := item.pendingModel
	item.mu.Unlock()
	if pending == "" || item.IsRunning() {
		return nil
	}
	_, err := r.SetChatModel(id, pending)
	return err
}

func (r *Registry) publishModelChoice(item *Session) {
	snapshot := item.Snapshot()
	r.bus.Publish(events.New(events.SessionUpdated, snapshot.ID, "", map[string]any{"session_id": snapshot.ID,
		"model_override": snapshot.ModelOverride, "pending_model": snapshot.PendingModel}))
}

// RebindConnection changes the chat's route while retaining its agent.
func (r *Registry) RebindConnection(id, connectionID string) error {
	item, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	return r.setAgentConnection(id, item.AgentIDCopy(), connectionID, false)
}

func (r *Registry) setAgentConnection(id, agentID, connectionID string, selectAgent bool) error {
	s, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	agent, ok := r.resolveAgent(agentID)
	if !ok {
		return fmt.Errorf("agent_id: unknown agent %s", agentID)
	}
	snapshot := s.Snapshot()
	ownerID := snapshot.OwnerID
	if selectAgent {
		ownerID = agent.OwnerID
	}
	if snapshot.ReadOnlyHistory {
		return fmt.Errorf("read-only history")
	}
	var connection *config.Connection
	if connectionID != "" {
		connection, ok = r.connections(connectionID)
	} else {
		connectionID = agent.ConnectionFor(snapshot.Role)
		connection, ok = r.agentConnection(config.AgentID(agent.Name), snapshot.Role)
	}
	if !ok {
		return fmt.Errorf("agent_id: %s connection %s was not found", snapshot.Role, connectionID)
	}
	connectionID = connection.ID
	agentID = config.AgentID(agent.Name)
	runnable, reason := runnable(connection, r.config().Context.Accounting)
	if !runnable {
		return fmt.Errorf("agent_id: %s", reason)
	}
	s.mu.Lock()
	if s.Closed {
		s.mu.Unlock()
		return fmt.Errorf("session is closed")
	}
	if s.Run.Status != "idle" {
		s.mu.Unlock()
		return fmt.Errorf("session is running")
	}
	workspace, scratch := s.Workspace, s.Scratch
	s.mu.Unlock()
	memoryBlock, memoryPath := "", ""
	if r.memory != nil {
		var err error
		memoryBlock, memoryPath, err = r.folderMemory(scratch, workspace, connectionID)
		if err != nil {
			return err
		}
	}
	agentMemoryBlock, agentMemoryPath := "", ""
	if r.agentMemory != nil {
		var err error
		agentMemoryBlock, agentMemoryPath, err = r.agentMemory(context.Background(), ownerID, connectionID)
		if err != nil {
			return err
		}
	}
	enabled := map[string]bool{}
	if snapshot.AgentID == agentID && connectionID != snapshot.ConnectionID {
		for _, tool := range snapshot.Tools {
			enabled[tool.Name] = tool.Enabled
		}
	} else {
		for _, name := range config.FullToolset() {
			enabled[name] = false
		}
		for _, name := range agent.Toolset {
			enabled[name] = true
		}
	}
	s.mu.Lock()
	s.AgentID, s.OwnerID, s.ConnectionID, s.AgentName, s.BConnection = agentID, ownerID, connectionID, agent.Name, connection.Label
	s.LoadFolderMemory = r.folderLoader(connectionID)
	s.PromptAddendum, s.ToolsEnabled = agent.Prompt, enabled
	s.MediaCapabilities, s.MediaCapabilitiesSet = MediaCapabilities(r.config(), connection, enabled), true
	s.Runnable, s.NotRunnableReason = true, ""
	s.MemoryBlock, s.MemoryPath, s.AgentMemoryBlock, s.AgentMemoryPath, s.Budget = memoryBlock, memoryPath, agentMemoryBlock, agentMemoryPath, initialBudget(connection)
	s.mu.Unlock()
	data := map[string]any{"session_id": id, "agent_id": agentID, "owner_id": ownerID, "connection_id": connectionID, "agent_name": agent.Name, "b_connection": connection.Label, "runnable": true, "not_runnable_reason": "", "memory_path": memoryPath, "memory_content": memoryBlock, "agent_memory_path": agentMemoryPath, "agent_memory_content": agentMemoryBlock}
	if snapshot.AgentID != agentID {
		data["notice"] = "Agent changed from " + snapshot.AgentName + " to " + agent.Name + "."
	}
	r.bus.Publish(events.New(events.SessionUpdated, id, "", data))
	return nil
}

func (r *Registry) ApplyAgentBinding(agentID string) error {
	return r.applyAgentProfile(agentID, false)
}

// RefreshAgentProfile applies a profile edit to idle chats on their saved model.
func (r *Registry) RefreshAgentProfile(agentID string) error {
	return r.applyAgentProfile(agentID, true)
}

func (r *Registry) applyAgentProfile(agentID string, keepConnection bool) error {
	agent, ok := r.resolveAgent(agentID)
	if !ok {
		return fmt.Errorf("agent_id: unknown agent %s", agentID)
	}
	for _, item := range r.List() {
		snapshot := item.Snapshot()
		if snapshot.OwnerID != agent.OwnerID || snapshot.Closed || (agent.OwnerID == "" && snapshot.AgentID != agentID) {
			continue
		}
		if snapshot.Run.Status == "running" || snapshot.Run.Status == "stopping" {
			return fmt.Errorf("agent_id: session %s is running", snapshot.ID)
		}
		if snapshot.ModelOverride && !keepConnection {
			continue // item 345: a chat with its own model keeps it when the default changes
		}
		connection, ok := r.agentConnection(agentID, snapshot.Role)
		if (keepConnection || snapshot.ModelOverride) && snapshot.ConnectionID != "" && (!ok || connection.ID != snapshot.ConnectionID) {
			connection, ok = r.connections(snapshot.ConnectionID)
		}
		connectionID := ""
		if ok {
			connectionID = connection.ID
		}
		if !ok {
			return fmt.Errorf("agent_id: %s connection %s was not found", snapshot.Role, connectionID)
		}
		if runnable, reason := runnable(connection, r.config().Context.Accounting); !runnable {
			return fmt.Errorf("agent_id: %s", reason)
		}
		memoryBlock, memoryPath := snapshot.MemoryContent, snapshot.MemoryPath
		if r.memory != nil {
			var err error
			memoryBlock, memoryPath, err = r.folderMemory(snapshot.Scratch, snapshot.Workspace, connectionID)
			if err != nil {
				return err
			}
		}
		agentMemoryBlock, agentMemoryPath := snapshot.AgentMemoryContent, snapshot.AgentMemoryPath
		if r.agentMemory != nil {
			var err error
			agentMemoryBlock, agentMemoryPath, err = r.agentMemory(context.Background(), agent.OwnerID, connectionID)
			if err != nil {
				return err
			}
		}
		item.ApplyAgentConfig(agentID, *agent, *connection)
		item.mu.Lock()
		item.Runnable, item.NotRunnableReason = true, ""
		item.MemoryBlock, item.MemoryPath = memoryBlock, memoryPath
		item.AgentMemoryBlock, item.AgentMemoryPath = agentMemoryBlock, agentMemoryPath
		item.Budget = initialBudget(connection)
		item.mu.Unlock()
		r.bus.Publish(events.New(events.SessionUpdated, item.ID, "", map[string]any{
			"session_id": item.ID, "agent_id": agentID, "owner_id": agent.OwnerID, "connection_id": connectionID,
			"agent_name": agent.Name, "b_connection": connection.Label, "runnable": true,
			"not_runnable_reason": "", "memory_path": memoryPath, "memory_content": memoryBlock,
			"agent_memory_path": agentMemoryPath, "agent_memory_content": agentMemoryBlock,
		}))
	}
	return nil
}

func (r *Registry) ApplyAgentToolset(agentID string, enabled map[string]bool) {
	for _, item := range r.List() {
		if item.AgentID != agentID {
			continue
		}
		item.applyUnfrozenToolset(enabled)
	}
}

func upgradeVisualizationToolset(enabled map[string]bool) {
	current := config.FullToolset()
	if len(enabled) != len(current)-1 {
		return
	}
	for _, name := range current[:len(current)-1] {
		if !enabled[name] {
			return
		}
	}
	enabled["visualization"] = true
}
func (r *Registry) Reset(id string) (string, error) {
	s, ok := r.Get(id)
	if !ok {
		return "", fmt.Errorf("session not found")
	}
	if s.ReadOnlyHistory {
		return "", fmt.Errorf("read-only history")
	}
	if s.IsRunning() {
		return "", fmt.Errorf("session is running")
	}
	if s.IsClosed() {
		return "", fmt.Errorf("session is closed")
	}
	path, predecessor, err := r.writers.RotateSession(id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.Messages = nil
	s.tasks = nil
	s.externalContentSeen, s.untrustedInTurn = false, false
	s.outsideSource, s.untrustedConfirmOff = "", false
	s.ToolCalls = map[string]int{}
	s.queuedMessages = 0
	s.modelTurns = 0
	s.compactionCount = 0
	s.compactionTokenDelta = 0
	s.compactionModelCalls = 0
	s.compactionPrompt = 0
	s.compactionCompletion = 0
	s.LogPath = path
	s.Run = RunState{Status: "idle"}
	if r.memory != nil {
		block, memoryPath, loadErr := r.folderMemory(s.Scratch, s.Workspace, s.ConnectionID)
		if loadErr != nil {
			s.mu.Unlock()
			return "", loadErr
		}
		s.MemoryBlock, s.MemoryPath = block, memoryPath
	}
	if r.agentMemory != nil {
		block, path, loadErr := r.agentMemory(context.Background(), s.OwnerID, s.ConnectionID)
		if loadErr != nil {
			s.mu.Unlock()
			return "", loadErr
		}
		s.AgentMemoryBlock, s.AgentMemoryPath = block, path
	}
	s.mu.Unlock()
	data := map[string]any{"session_id": id, "log_path": path}
	if predecessor.Offset > 0 {
		data["predecessor"] = map[string]any{"generation": predecessor.Generation, "offset": predecessor.Offset}
	}
	r.bus.Publish(events.New(events.SessionReset, id, "", data))
	return path, nil
}

func (r *Registry) DropLastMessage(id string) (events.Message, error) {
	s, ok := r.Get(id)
	if !ok {
		return events.Message{}, fmt.Errorf("session not found")
	}
	if s.ReadOnlyHistory {
		return events.Message{}, fmt.Errorf("read-only history")
	}
	if s.IsRunning() {
		return events.Message{}, fmt.Errorf("session is running")
	}
	if s.IsClosed() {
		return events.Message{}, fmt.Errorf("session is closed")
	}
	message, ok := s.DropLastMessage()
	if !ok {
		return events.Message{}, fmt.Errorf("session has no messages")
	}
	r.bus.Publish(events.New(events.MessageRemoved, id, "", map[string]any{
		"id": message.ID, "reason": "operator_repair",
	}))
	return message, nil
}
func (r *Registry) Close(id string) error {
	s, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	if err := s.Close(); err != nil {
		return err
	}
	r.bus.Publish(events.New(events.SessionClosed, id, "", map[string]any{"session_id": id}))
	return nil
}

func (r *Registry) Reopen(id string) error {
	s, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("session not found")
	}
	s.mu.Lock()
	if s.deleting {
		s.mu.Unlock()
		return fmt.Errorf("session is being deleted")
	}
	// Already open — a phone's message reopened it, or another window did — is what the
	// caller wanted; a page that still saw it closed opens it rather than failing (30j).
	if !s.Closed {
		s.mu.Unlock()
		return nil
	}
	s.Closed = false
	s.mu.Unlock()
	s.ReopenNetworkBoundary(NetworkBoundary(r.config()))
	r.bus.Publish(events.New(events.SessionReopened, id, "", map[string]any{"session_id": id}))
	return nil
}

// BeginSubmission reserves a submission and, when requested, reopens the chat in
// the same locked transition. Close therefore cannot slip between reopen and the
// scheduler taking responsibility for the message.
func (r *Registry) BeginSubmission(id string, reopen bool) (*Session, error) {
	s, ok := r.Get(id)
	if !ok {
		return nil, fmt.Errorf("session not found")
	}
	r.mu.Lock()
	if r.sessions[id] != s {
		r.mu.Unlock()
		return nil, fmt.Errorf("session not found")
	}
	s.mu.Lock()
	if s.deleting {
		s.mu.Unlock()
		r.mu.Unlock()
		return nil, fmt.Errorf("session is being deleted")
	}
	if s.ReadOnlyHistory {
		s.mu.Unlock()
		r.mu.Unlock()
		return nil, fmt.Errorf("read-only history")
	}
	if !s.Scratch && r.profileRoot != "" && r.workspaces != nil {
		allowed, err := r.folderRegisteredLocked(s.Workspace)
		if err != nil || !allowed {
			s.mu.Unlock()
			r.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("access to this folder was removed")
		}
	}
	wasClosed := s.Closed
	if wasClosed && !reopen {
		s.mu.Unlock()
		r.mu.Unlock()
		return nil, fmt.Errorf("session is closed")
	}
	s.Closed = false
	s.submitting++
	s.mu.Unlock()
	r.mu.Unlock()
	if wasClosed {
		s.ReopenNetworkBoundary(NetworkBoundary(r.config()))
		r.bus.Publish(events.New(events.SessionReopened, id, "", map[string]any{"session_id": id}))
	}
	return s, nil
}

func (r *Registry) Delete(id string) (events.SessionInventory, error) {
	r.mu.Lock()
	s, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return events.SessionInventory{}, fmt.Errorf("session not found")
	}
	s.mu.Lock()
	if !s.Closed || s.deleting || s.submitting > 0 || runInProgress(s.Run.Status) {
		s.mu.Unlock()
		r.mu.Unlock()
		return events.SessionInventory{}, fmt.Errorf("session must be idle and closed before deletion")
	}
	s.deleting = true
	s.mu.Unlock()
	r.mu.Unlock()
	inventory, err := r.writers.DeleteSession(id)
	if err != nil {
		s.mu.Lock()
		s.deleting = false
		s.mu.Unlock()
		return events.SessionInventory{}, err
	}
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
	return inventory, nil
}

// Archive detaches an idle chat without deleting its durable journal or folder.
func (r *Registry) Archive(id string) error {
	r.mu.Lock()
	s, ok := r.sessions[id]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("session not found")
	}
	if s.IsRunning() {
		r.mu.Unlock()
		return fmt.Errorf("session is running")
	}
	r.mu.Unlock()
	if !s.IsClosed() {
		if err := r.Close(id); err != nil {
			return err
		}
	}
	if err := r.writers.CloseSession(id); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
	return nil
}

// a capability finding gates the FEATURE that needs it, not
// the chat. A probe that could not get an answer - a busy GPU, a timeout, a 503
// - used to be recorded as a server that cannot call tools, and that finding
// then stopped every run with "connection not runnable". A chat the user can
// still talk in is not unrunnable because one capability is missing.
//
// "Not runnable" now means exactly what it says: there is no endpoint or no
// model name, so there is nothing to send a request to. Everything else - no
// tool calling, no streaming, a truncating server, no /tokenize for exact
// accounting - degrades the feature and says so, which is what the honest
// degradation rule has always asked for.
func runnable(connection *config.Connection, accounting string) (bool, string) {
	if reason := config.ConnectionSetupReason(connection); reason != "" {
		return false, reason
	}
	return true, ""
}

// degradedFeatures lists what this connection cannot do, for the strip to say once
// rather than for the run to refuse.
func degradedFeatures(connection *config.Connection, accounting string) []string {
	c := connection.Capabilities
	var notes []string
	if connection.Context.NCtx == 0 {
		notes = append(notes, "context length unknown")
	}
	if !c.ToolCalls {
		notes = append(notes, "tools off · connection reports no tool calling")
	}
	if c.OverflowBehavior == "truncate" {
		notes = append(notes, "server truncates context")
	}
	if !c.Streaming {
		notes = append(notes, "streaming unavailable")
	}
	if accounting == "exact" && !c.Tokenize {
		notes = append(notes, "exact accounting requested but this server has no /tokenize")
	}
	return notes
}

func initialBudget(connection *config.Connection) events.Budget {
	nctx := connection.Context.NCtx
	ceiling := nctx - connection.Context.OutputReserve()
	if ceiling < 0 {
		ceiling = 0
	}
	return events.Budget{
		NCtx: nctx, Reserve: connection.Context.OutputReserve(), Ceiling: ceiling,
		Mode: "estimated", Estimated: true, EstimatedCategories: []string{},
		Categories:       map[string]int{"system": 0, "project": 0, "workspace_memory": 0, "agent_memory": 0, "tools": 0, "history": 0, "files": 0, "results": 0, "fetched": 0, "summary": 0},
		ToolSchemaTokens: map[string]int{}, ToolMarginalTokens: map[string]int{},
	}
}

func (r *Registry) RefreshRunnable() {
	for _, item := range r.List() {
		ok, reason := r.ConnectionRunnable(item.ConnectionID)
		item.SetRunnable(ok, reason)
	}
}

func restoredConnectionRunnable(connectionID string, found, savedRunnable bool, savedReason string) (bool, string) {
	if connectionID == "" {
		return false, "this chat has no connection"
	}
	if !found {
		return false, "connection " + connectionID + " no longer exists"
	}
	if !savedRunnable && strings.TrimSpace(savedReason) == "" {
		return false, "chat was saved without a runnable connection"
	}
	return savedRunnable, savedReason
}

// folderMemory loads a chat's folder memory layer. A scratch folder has no
// layer of its own: a scratch chat's folder memory is the layers of
// its project roots, loaded at run start.
func (r *Registry) folderMemory(scratch bool, workspace, connectionID string) (string, string, error) {
	if scratch || r.memory == nil {
		return "", "", nil
	}
	return r.memory(context.Background(), workspace, connectionID)
}

// folderLoader loads one folder's layer for a chat on connectionID.
func (r *Registry) folderLoader(connectionID string) func(string) (string, string, error) {
	return func(folder string) (string, string, error) {
		if r.memory == nil {
			return "", "", nil
		}
		return r.memory(context.Background(), folder, connectionID)
	}
}

func (r *Registry) SubmittedRequest(sessionID, requestID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writers.SubmittedRequest(sessionID, requestID)
}
