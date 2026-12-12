package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/events"
	workspaceinfo "harness/internal/workspace"
)

func TestCredentialGrantIdleAndBound2ye(t *testing.T) {
	now := time.Now()
	for _, hours := range []float64{0, 4, 8} {
		s := &Session{Run: RunState{Status: "idle"}, credentialIdleSince: now.Add(-5 * time.Hour)}
		if err := s.ApproveCredential("example-api"); err != nil {
			t.Fatal(err)
		}
		if got := s.CredentialApproved("example-api", now, hours); got != (hours != 4) {
			t.Fatalf("hours=%v approved=%t", hours, got)
		}
	}
	s := &Session{Run: RunState{Status: "idle"}, credentialIdleSince: now.Add(-5 * time.Hour)}
	s.ApproveCredential("example-api")
	s.SetRun(RunState{Status: "running"})
	if s.CredentialApproved("example-api", now, 4) {
		t.Fatal("starting a run hid past idle")
	}
	s.ApproveCredential("example-api")
	s.credentialIdleSince = now.Add(-8 * time.Hour)
	if !s.CredentialApproved("example-api", now, 4) {
		t.Fatal("active run expired")
	}
	s.SetRun(RunState{Status: "idle"})
	s.Close()
	if s.CredentialApproved("example-api", now, 0) {
		t.Fatal("closed grant survived")
	}
	full := &Session{Run: RunState{Status: "running"}}
	for n := 0; n < 4096; n++ {
		if err := full.ApproveCredential(fmt.Sprintf("key-%d", n)); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	for n := 0; n < 1000000; n++ {
		if !full.CredentialApproved("key-4095", now, 4) {
			t.Fatal("grant lost")
		}
	}
	t.Logf("4096 grants, 1000000 lookups: %s", time.Since(start))
	if err := full.ApproveCredential("overflow"); err == nil {
		t.Fatal("unbounded grants")
	}
}

func TestNotRunnableAlwaysHasAReason2qr(t *testing.T) {
	item := &Session{Runnable: true}
	item.SetRunnable(false, "")
	if item.Snapshot().NotRunnableReason == "" {
		t.Fatal("SetRunnable(false) kept an empty reason")
	}
	if ok, reason := restoredConnectionRunnable("model", true, false, ""); ok || reason == "" {
		t.Fatalf("restored state = %v %q", ok, reason)
	}
}

func TestOutsideProjectNamedOrWorkedInLoadsRulesAndNotes2tt(t *testing.T) {
	base := t.TempDir()
	chat, repo := filepath.Join(base, "chat"), filepath.Join(base, "project")
	for _, dir := range []string{chat, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("project fixture rule"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(chat)
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: repo}}
	r := NewRegistry(events.NewBus(), nil, nil, 1, func() config.Config { return cfg })
	newChat := func() *Session {
		item := &Session{ID: "project", Workspace: chat, LastSeen: map[string]time.Time{}, LoadFolderMemory: func(folder string) (string, string, error) {
			if !SamePath(folder, repo) {
				t.Fatalf("loaded memory for %q, want %q", folder, repo)
			}
			return "project fixture note", filepath.Join(repo, ".agentb", "NOTES.md"), nil
		}}
		r.configureProjects(item)
		return item
	}
	named := newChat()
	named.TouchMentionedProjects("work in " + repo)
	if snapshot := named.Snapshot(); !strings.Contains(snapshot.ProjectContent, "project fixture rule") || !strings.Contains(named.CombinedMemory(), "project fixture note") || !SamePath(named.MemoryFolder(), repo) {
		t.Fatalf("named project=%+v memory=%q folder=%q", snapshot, named.CombinedMemory(), named.MemoryFolder())
	}
	worked := newChat()
	worked.Touch(filepath.Join(repo, "file.txt"))
	if !strings.Contains(worked.Snapshot().ProjectContent, "project fixture rule") || !strings.Contains(worked.CombinedMemory(), "project fixture note") {
		t.Fatalf("worked project did not load: %+v %q", worked.Snapshot(), worked.CombinedMemory())
	}
	cfg.Shell.TrustedFolders = nil
	untrusted := newChat()
	untrusted.TouchMentionedProjects("work in " + repo)
	if untrusted.Snapshot().ProjectContent != "" || strings.Contains(untrusted.CombinedMemory(), "project fixture note") {
		t.Fatalf("untrusted named project loaded: %+v %q", untrusted.Snapshot(), untrusted.CombinedMemory())
	}
}

// The run loop re-binds a session to its agent on every turn. It must re-bind
// to the connection that role runs on: a worker created on the c connection was
// switched to b on its first turn, so the real Go ran on the wrong model.

func TestNetworkBoundaryFollowsTheToolIdentity(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	cfg.Shell.ServiceAccount.Enabled = false
	if got := NetworkBoundary(cfg); got != "" {
		t.Fatalf("split-off boundary=%q", got)
	}
	cfg.Shell.ServiceAccount.Enabled = true
	got := NetworkBoundary(cfg)
	if !strings.HasPrefix(got, "Network boundary: service-context shell may reach loopback and the configured model server") {
		t.Fatalf("split-on boundary=%q", got)
	}
}

func TestNetworkBoundaryStaysStableUntilReopen(t *testing.T) {
	item := &Session{NetworkBoundary: "Network boundary: captured", NetworkBoundarySet: true}
	if !item.MarkNetworkBoundaryStale("") {
		t.Fatal("split change did not add a degraded note")
	}
	got := item.Snapshot()
	if got.NetworkBoundary != "Network boundary: captured" || len(got.DegradedNotes) != 1 || got.DegradedNotes[0] != staleNetworkBoundaryNote {
		t.Fatalf("stale session=%+v", got)
	}
	item.ReopenNetworkBoundary("")
	got = item.Snapshot()
	if got.NetworkBoundary != "" || !got.NetworkBoundarySet || len(got.DegradedNotes) != 0 {
		t.Fatalf("reopened session=%+v", got)
	}
}

func TestMediaCapabilitiesFollowConnectionAndToolset(t *testing.T) {
	textOnly := MediaCapabilities(config.Config{}, &config.Connection{}, map[string]bool{})
	if strings.Contains(textOnly, "Do not prefer SVG") {
		t.Fatalf("the media block still prefers a format by instruction: %q", textOnly)
	}
	for _, want := range []string{"sent as its OCR text", "The image tool is off"} {
		if !strings.Contains(textOnly, want) {
			t.Fatalf("text-only capabilities %q do not contain %q", textOnly, want)
		}
	}
	vision := config.Connection{AttachmentHandling: "native", ReadsImages: true}
	// item 345: a named image connection counts only when it is configured
	native := MediaCapabilities(config.Config{Images: config.Images{Connection: "pictures"}, Connections: []config.Connection{{ID: "pictures"}}}, &vision, map[string]bool{"run_script": true, "image": true})
	for _, want := range []string{"An attached image or PDF is included in the message", "generates through the selected provider", "edit support depends on the provider"} {
		if !strings.Contains(native, want) {
			t.Fatalf("native capabilities %q do not contain %q", native, want)
		}
	}
	automatic := MediaCapabilities(config.Config{}, &config.Connection{}, map[string]bool{"image": true})
	if !strings.Contains(automatic, "offline SVG illustrations") || strings.Contains(automatic, "System.Drawing") {
		t.Fatalf("automatic image capabilities: %q", automatic)
	}
}

func TestMediaCapabilitiesDescribeTheHarnessWhateverTheVerdict2wb(t *testing.T) {
	for _, verdict := range []string{"", config.VisionRejected, config.VisionAcceptsUnreadable, config.VisionReadsImages} {
		for _, reads := range []bool{false, true} {
			connection := config.Connection{AttachmentHandling: "auto", ReadsImages: reads, Capabilities: config.Capabilities{Vision: verdict}}
			text := MediaCapabilities(config.Config{}, &connection, map[string]bool{})
			if strings.Contains(text, "cannot see an attached image") || !strings.Contains(text, "if the server refuses one, its text is sent instead") {
				t.Fatalf("verdict=%q reads=%t capabilities=%q", verdict, reads, text)
			}
		}
	}
}

func TestSnapshotCarriesToolCallCounts(t *testing.T) {
	s := &Session{
		ToolsEnabled:   map[string]bool{"read_file": true},
		ToolCalls:      map[string]int{},
		SchemaTokens:   map[string]int{"read_file": 42},
		MarginalTokens: map[string]int{"read_file": 17},
	}
	s.IncrementToolCall("read_file")
	s.IncrementToolCall("read_file")
	s.IncrementToolCall("unknown")
	snapshot := s.Snapshot()
	if len(snapshot.Tools) != 1 || snapshot.Tools[0].Calls != 2 || snapshot.Tools[0].SchemaTokens != 42 || snapshot.Tools[0].MarginalTokens != 17 {
		t.Fatalf("snapshot tools=%+v", snapshot.Tools)
	}
}

func TestCreateLikePreservesToolsetButCreatesFreshScratch(t *testing.T) {
	logs, data, source := t.TempDir(), t.TempDir(), t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connection := &config.Connection{ID: "main", Label: "Coder", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Defaults(source)
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(data)
	manager := workspaceinfo.New(data, func(dir string) string { return filepath.Join(data, filepath.Base(dir)+".md") })
	registry.SetWorkspaceManager(manager)
	first, err := registry.Create("", connection.ID, source)
	if err != nil {
		t.Fatal(err)
	}
	first.ToggleTool("shell", true)
	second, err := registry.CreateLike(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := second.Snapshot()
	if !snapshot.Scratch || snapshot.WorkspaceDir == first.Snapshot().WorkspaceDir || !strings.HasPrefix(snapshot.WorkspaceDir, filepath.Join(data, "chats")) {
		t.Fatalf("scratch snapshot=%+v", snapshot)
	}
	if !second.EnabledTools()["shell"] {
		t.Fatal("source toolset was not preserved")
	}
}

func TestReservedFolderAndJournalIDsAreNeverIssued2ta(t *testing.T) {
	logs, data := t.TempDir(), t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connection := &config.Connection{ID: "main", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Defaults(data)
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(data)
	registry.ReserveChatIDs([]string{"main", "s2", "s8"})
	first, err := registry.Create("first", connection.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "main" || first.ID == "s2" || first.ID == "s8" {
		t.Fatalf("reserved id issued: %s", first.ID)
	}
}

func TestSnapshotCarriesRunAggregates(t *testing.T) {
	s := &Session{}
	s.RecordModelTurn()
	s.RecordModelTurn()
	s.RecordCompaction(-123)
	s.RecordCompactionModel(400, 50)
	snapshot := s.Snapshot()
	if snapshot.ModelTurns != 2 || snapshot.CompactionCount != 1 || snapshot.CompactionTokenDelta != -123 || snapshot.CompactionModelCalls != 1 || snapshot.CompactionPrompt != 400 || snapshot.CompactionCompletion != 50 {
		t.Fatalf("snapshot aggregates=%+v", snapshot)
	}
}

func TestToolsetFreezesAfterFirstModelTurn(t *testing.T) {
	s := &Session{ToolsEnabled: map[string]bool{"shell": false}}
	s.RecordModelTurn()
	if s.ToggleTool("shell", true) || s.ToolEnabled("shell") {
		t.Fatal("an established chat changed its tool schema")
	}
}

func TestVisualizationMigrationAddsOnlyAnAbsentToolToACompleteMap(t *testing.T) {
	legacy := map[string]bool{}
	for _, name := range config.FullToolset()[:19] {
		legacy[name] = true
	}
	upgradeVisualizationToolset(legacy)
	if !legacy["visualization"] {
		t.Fatal("complete previous list was not upgraded")
	}
	legacy["visualization"] = false
	upgradeVisualizationToolset(legacy)
	if legacy["visualization"] {
		t.Fatal("a saved explicit refusal was overwritten")
	}
	delete(legacy, "visualization")
	legacy["shell"] = false
	upgradeVisualizationToolset(legacy)
	if legacy["visualization"] {
		t.Fatal("a restricted profile was widened")
	}
}

func TestCloseIsDurableMetadataAndNeverStopsARun(t *testing.T) {
	running := &Session{Run: RunState{Status: "running"}}
	if err := running.Close(); err == nil || !strings.Contains(err.Error(), "stop the run before closing") || running.IsClosed() {
		t.Fatalf("running close err=%v closed=%t", err, running.IsClosed())
	}
	held := &Session{Run: RunState{Status: "held"}}
	if err := held.Close(); err == nil || held.IsClosed() {
		t.Fatalf("held close err=%v closed=%t", err, held.IsClosed())
	}
	idle := &Session{Run: RunState{Status: "idle"}}
	if err := idle.Close(); err != nil || !idle.Snapshot().Closed {
		t.Fatalf("idle close err=%v snapshot=%+v", err, idle.Snapshot())
	}
}

func TestRenameAuthorsPinUserAndLeaveAuxUnpinned(t *testing.T) {
	logs := t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	bus := events.NewBus()
	connection := &config.Connection{ID: "main", Label: "Coder", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Defaults(t.TempDir())
	registry := NewRegistry(bus, writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(t.TempDir())
	item, err := registry.Create("main", connection.ID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eventsOut, cancel := bus.Subscribe()
	defer cancel()
	if err := registry.RenameBy(item.ID, "C suggestion", "c"); err != nil {
		t.Fatal(err)
	}
	aux := <-eventsOut
	if aux.Type != events.SessionRenamed || aux.Data.(map[string]any)["by"] != "c" || item.Snapshot().NamePinned {
		t.Fatalf("aux event=%+v snapshot=%+v", aux, item.Snapshot())
	}
	if err := registry.Rename(item.ID, "User title"); err != nil {
		t.Fatal(err)
	}
	user := <-eventsOut
	if user.Data.(map[string]any)["by"] != "user" || !item.Snapshot().NamePinned {
		t.Fatalf("user event=%+v", user)
	}
	if err := registry.RenameBy(item.ID, "Ignored", "c"); err != nil {
		t.Fatal(err)
	}
	if item.Snapshot().Label != "User title" {
		t.Fatalf("pin lost: %+v", item.Snapshot())
	}
	if err := registry.Rename(item.ID, "null"); err == nil || item.Snapshot().Label != "User title" {
		t.Fatalf("literal null rename err=%v label=%q", err, item.Snapshot().Label)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	if err := registry.Rename(item.ID, "Closed title"); err != nil {
		t.Fatal(err)
	}
	if item.Snapshot().Label != "Closed title" {
		t.Fatalf("closed rename=%+v", item.Snapshot())
	}
}

func TestCreateLikeKeepsConnectionWorkspaceAndExactToolsetAfterClose(t *testing.T) {
	logs := t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	bus := events.NewBus()
	connection := &config.Connection{ID: "main", Label: "Coder", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Config{Context: config.GlobalContext{Accounting: "estimated"}}
	registry := NewRegistry(bus, writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(t.TempDir())
	first, err := registry.Create("", connection.ID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first.ToggleTool("shell", false)
	if err := registry.Close(first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := registry.CreateLike(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	want, got := first.Snapshot(), second.Snapshot()
	// By name, not by index: item 13 (v1.2.5) merged two tools into one, and a
	// position is not what this is about.
	shellEnabled := false
	for _, tool := range got.Tools {
		if tool.Name == "shell" {
			shellEnabled = tool.Enabled
		}
	}
	if got.AgentID != "coder" || got.ConnectionID != want.ConnectionID || !got.Scratch || got.Workspace == want.Workspace || got.AgentName != "Coder" || got.BConnection != "Coder" || shellEnabled {
		t.Fatalf("cloned session=%+v", got)
	}
	if len(registry.List()) != 2 || !registry.List()[0].Snapshot().Closed {
		t.Fatalf("closed session was discarded: %+v", registry.List())
	}
}

func TestRestoreKeepsChatConnectionAndUsesAgentDefaultForLegacyChats(t *testing.T) {
	logs := t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connections := map[string]*config.Connection{
		"server": {ID: "server", Label: "Acmeholding", Model: "main", Context: config.Context{NCtx: 32768}},
		"local":  {ID: "local", Label: "Local", Model: "local", Context: config.Context{NCtx: 32768}},
	}
	cfg := config.Config{Context: config.GlobalContext{Accounting: "estimated"}, Agents: []config.Agent{{Name: "Agent", B: "server", Toolset: config.FullToolset()}}}
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { value, ok := connections[id]; return value, ok }, 40, func() config.Config { return cfg })
	created := time.Now().UTC().Format(time.RFC3339Nano)
	for _, row := range []struct{ id, saved, want string }{{"s13", "server", "server"}, {"s15", "local", "local"}, {"s16", "", "server"}} {
		saved := Snapshot{ID: row.id, AgentID: "agent", ConnectionID: row.saved, Role: "b", CreatedAt: created, Workspace: t.TempDir(), Runnable: true, Run: RunState{Status: "idle"}}
		restored, restoreErr := registry.Restore(saved)
		if restoreErr != nil {
			t.Fatalf("restore %s: %v", row.id, restoreErr)
		}
		got := restored.Snapshot()
		if got.ConnectionID != row.want || !got.Runnable || got.NotRunnableReason != "" {
			t.Fatalf("restore %s = connection %q runnable=%v reason=%q", row.id, got.ConnectionID, got.Runnable, got.NotRunnableReason)
		}
	}
	duplicate := &config.Connection{ID: "server-reviewer", Label: "Acmeholding · Reviewer", AgentProfile: "reviewer", Model: "main", Context: config.Context{NCtx: 32768}}
	connections[duplicate.ID] = duplicate
	cfg.Connections = []config.Connection{*connections["server"], *duplicate}
	cfg.Agents = []config.Agent{{Name: "agent_b", Toolset: config.FullToolset()}, {Name: "Reviewer", Toolset: []string{"read_file"}}}
	migrated := Snapshot{ID: "migrated-shared", AgentID: "reviewer", ConnectionID: "server", Role: "b", CreatedAt: created, Workspace: t.TempDir(), Runnable: true, Run: RunState{Status: "idle"}}
	restored, err := registry.Restore(migrated)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.Snapshot(); got.ConnectionID != "server" || got.AgentID != "reviewer" {
		t.Fatalf("shared legacy chat restored to connection=%q profile=%q", got.ConnectionID, got.AgentID)
	}
}

func TestRestoreUnknownConnectionIsNeverRunnable(t *testing.T) {
	writers, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	cfg := config.Config{Context: config.GlobalContext{Accounting: "estimated"}, Agents: []config.Agent{{Name: "Agent", B: "server", Toolset: config.FullToolset()}}}
	registry := NewRegistry(events.NewBus(), writers, func(string) (*config.Connection, bool) { return nil, false }, 40, func() config.Config { return cfg })
	saved := Snapshot{ID: "missing", AgentID: "agent", ConnectionID: "retired", Role: "b", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Workspace: t.TempDir(), Runnable: true, Run: RunState{Status: "idle"}}
	restored, err := registry.Restore(saved)
	if err != nil {
		t.Fatal(err)
	}
	got := restored.Snapshot()
	if got.Runnable || got.ConnectionID != "retired" || got.NotRunnableReason != "connection retired no longer exists" {
		t.Fatalf("unknown connection restore = runnable=%v reason=%q", got.Runnable, got.NotRunnableReason)
	}
}

func TestSkillFolderResolvesForReadsAndApprovedWrites2vh(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skills")
	path := filepath.Join(root, "demo", "SKILL.md")
	item := &Session{Workspace: t.TempDir(), SkillsRoot: root}
	if got, err := item.ReadRoot(path); err != nil || got != root {
		t.Fatalf("read root=%q err=%v", got, err)
	}
	if got, err := item.WriteRoot(path); err != nil || got != root {
		t.Fatalf("write root=%q err=%v", got, err)
	}
}

func TestSkillStateLimitAtFullBound(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skill-state")
	dir := filepath.Join(root, "price-watch")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, "full.bin")
	file, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	if err = file.Truncate(SkillStateLimit); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	s := &Session{SkillStateRoot: root}
	if writeRoot, writeErr := s.WriteRoot(full); writeErr != nil || writeRoot != root {
		t.Fatalf("state write root=%q err=%v", writeRoot, writeErr)
	}
	later := &Session{SkillStateRoot: root, Workspace: t.TempDir()}
	if readRoot, readErr := later.ReadRoot(full); readErr != nil || readRoot != root {
		t.Fatalf("later state read root=%q err=%v", readRoot, readErr)
	}
	if _, err = s.ReserveSkillStateWrite(filepath.Join(dir, "one-more"), 1); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("over-limit err=%v", err)
	}
	commit, err := s.ReserveSkillStateWrite(full, SkillStateLimit)
	if err != nil {
		t.Fatalf("same-size replacement: %v", err)
	}
	commit(true)
}

func TestScheduledChatStartsInItsCollisionResolvedFolder2za(t *testing.T) {
	root := t.TempDir()
	chats := filepath.Join(root, "chats")
	stamp := time.Now()
	for _, folder := range []string{chats, filepath.Join(chats, "Scheduled")} {
		if _, err := chatstore.New(folder).Create("main", "fixture job", stamp); err != nil {
			t.Fatal(err)
		}
	}
	writers, err := events.NewWriters(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	cfg := config.Defaults(root)
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { return cfg.Connection(id) }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(root)
	item, err := registry.CreateScheduled("fixture job", cfg.DefaultAgentID(), true)
	if err != nil {
		t.Fatal(err)
	}
	if item.ID == "main" || item.Origin != "scheduled" || filepath.Dir(item.Workspace) != filepath.Join(chats, "Scheduled") {
		t.Fatalf("scheduled state: %s %s", item.ID, item.Workspace)
	}
	meta, err := chatstore.ReadMetadata(item.Workspace)
	if err != nil || meta.ID != item.ID || meta.Label != "fixture job" {
		t.Fatalf("metadata=%+v err=%v", meta, err)
	}
	if err := os.WriteFile(filepath.Join(item.Workspace, "fixture-output"), []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectTouchOnlyAnnouncesLoadedInstructions307(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	empty := filepath.Join(root, "empty")
	withFile := filepath.Join(root, "repo")
	appData := filepath.Join(base, "app-data")
	profile := filepath.Join(base, "profile")
	for _, dir := range []string{empty, withFile, appData, profile} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	instructions := filepath.Join(withFile, "AGENT_B.md")
	if err := os.WriteFile(instructions, []byte("Follow the fixture convention."), 0o600); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	stream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	registry := &Registry{bus: bus}
	registry.SetDataRoot(appData)
	registry.SetProfileRoot(profile)
	item := &Session{ID: "fixture", Workspace: root}
	touch := registry.projectTouch(item)
	for _, dir := range []string{appData, profile} {
		privateFile := filepath.Join(dir, "AGENT_B.md")
		if err := os.WriteFile(privateFile, []byte("Private fixture instruction."), 0o600); err != nil {
			t.Fatal(err)
		}
		touch(privateFile)
	}
	touch(empty)
	touch(withFile)
	touch(withFile)
	hasFile := false
	for {
		select {
		case event := <-stream:
			if event.Type != events.ProjectInstructions {
				continue
			}
			files, _ := event.Data.(map[string]any)["files"].([]string)
			if len(files) != 1 || files[0] != instructions || hasFile {
				t.Fatalf("project instruction event files=%v, previously loaded=%t", files, hasFile)
			}
			hasFile = true
		default:
			if !hasFile {
				t.Fatal("missing project instruction event")
			}
			if strings.Contains(item.Snapshot().ProjectContent, "Private fixture instruction") {
				t.Fatal("app data or profile instructions entered the chat")
			}
			return
		}
	}
}

// Item 30j: a phone's message reopens a chat the PC had closed. The PC page, still holding
// the chat as closed, asks to reopen it when he clicks it; that must open it, not refuse.
func TestReopeningAChatAPhoneAlreadyReopenedSucceeds30j(t *testing.T) {
	logs, source := t.TempDir(), t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connection := &config.Connection{ID: "main", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Defaults(source)
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	item, err := registry.Create("", connection.ID, source)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.BeginSubmission(item.ID, true); err != nil { // the phone's message
		t.Fatal(err)
	}
	if err := registry.Reopen(item.ID); err != nil { // his click, from a page that saw it closed
		t.Fatalf("reopening a chat that is already open was refused: %v", err)
	}
	if item.IsClosed() {
		t.Fatal("the chat is still closed")
	}
}

// Item 30u: an old scratch folder still holding an id keeps that id from being
// issued again, or one id ends up in two places and is not restored.
func TestOldScratchFolderIDIsNeverIssued30u(t *testing.T) {
	logs, data := t.TempDir(), t.TempDir()
	writers, err := events.NewWriters(logs)
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	connection := &config.Connection{ID: "main", Context: config.Context{NCtx: 32768, ReserveOutput: 8192}, Capabilities: config.Capabilities{Streaming: true, ToolCalls: true, OverflowBehavior: "error"}}
	cfg := config.Defaults(data)
	registry := NewRegistry(events.NewBus(), writers, func(id string) (*config.Connection, bool) { return connection, id == connection.ID }, 40, func() config.Config { return cfg })
	registry.SetProfileRoot(data)
	if err := os.MkdirAll(filepath.Join(data, "scratch", "s2"), 0o700); err != nil {
		t.Fatal(err)
	}
	allocated, err := registry.AllocateChatID()
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{allocated: true}
	for index := 0; index < 2; index++ {
		item, err := registry.Create("", connection.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		ids[item.ID] = true
	}
	if ids["s2"] || len(ids) != 3 {
		t.Fatalf("issued ids %v", ids)
	}
}
