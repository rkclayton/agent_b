package web

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/profiles"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/stats"
	"harness/internal/tools"
)

func TestSettingsShowsAndRemovesAgentRecords742(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Reviewer", OwnerID: config.NewAgentOwnerID(), Private: true})
	path := filepath.Join(root, "harness.json")
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Data: root, Profile: root}, events.NewBus())
	memories := memory.New(root, server.ConfigSnapshot, nil)
	server.SetWorkspaceState(nil, memories)
	for _, name := range []string{"Review checklist", "Fixture handoff"} {
		if _, err := memories.SaveRecord("reviewer", name, "Saved text for "+name, "", false); err != nil {
			t.Fatal(err)
		}
	}
	index, err := memories.RecordIndex("reviewer", "")
	if err != nil || !strings.Contains(index, "Review checklist") {
		t.Fatalf("initial index %q: %v", index, err)
	}
	type row struct{ Name, Text, Reference, Issue string }
	read := func(id string) (int, []row) {
		t.Helper()
		w := httptest.NewRecorder()
		server.agentMemoryShared(w, httptest.NewRequest("GET", "/api/agent-memory/shared?view=facts&records=body&agent_id="+id, nil))
		var result struct {
			RecordCount int `json:"record_count"`
			Records     []row
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 {
			t.Fatalf("memory view %d: %s (%v)", w.Code, w.Body, err)
		}
		return result.RecordCount, result.Records
	}
	count, records := read("reviewer")
	if count != 2 || len(records) != 2 || records[0].Name != "Fixture handoff" || records[1].Text != "Saved text for Review checklist" {
		t.Fatalf("stored records were omitted: %d %+v", count, records)
	}
	if count, _ := read("agent_b"); count != 0 {
		t.Fatal("the other agent saw private records")
	}
	remove := func(id string) int {
		t.Helper()
		request, _ := json.Marshal(map[string]any{"agent_id": id, "reference": records[1].Reference, "confirm": true})
		w := httptest.NewRecorder()
		server.agentMemoryRemove(w, httptest.NewRequest("POST", "/api/agent-memory/remove", strings.NewReader(string(request))))
		return w.Code
	}
	if got := remove("agent_b"); got != 400 {
		t.Fatalf("wrong owner removal status %d", got)
	}
	if got := remove("reviewer"); got != 200 {
		t.Fatalf("record removal status %d", got)
	}
	if _, err := memories.OpenRecord("reviewer", "", "Review checklist", 0); !os.IsNotExist(err) {
		t.Fatalf("removed record still on disk: %v", err)
	}
	index, err = memories.RecordIndex("reviewer", "")
	if err != nil || strings.Contains(index, "Review checklist") || !strings.Contains(index, "Fixture handoff") {
		t.Fatalf("index after removal %q: %v", index, err)
	}
	ownerRecords := filepath.Join(memories.Dir(), "owners", cfg.Agents[1].OwnerID, "records")
	files, err := filepath.Glob(filepath.Join(ownerRecords, "*.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("remaining record files %v: %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("bad record header\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := memories.SaveRecord("reviewer", "Last good note", "This record can be read.", "", false); err != nil {
		t.Fatal(err)
	}
	count, records = read("reviewer")
	if count != 2 || len(records) != 2 || records[0].Name != "Fixture handoff" || records[0].Issue == "" || records[1].Text != "This record can be read." {
		t.Fatalf("read error hid saved records: %d %+v", count, records)
	}
}

func TestSettingsMemoryOriginFollowsTheRememberArgument744(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	bus := events.NewBus()
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	memories := memory.New(root, server.ConfigSnapshot, nil)
	server.SetWorkspaceState(nil, memories)
	profile := server.ConfigSnapshot().Agents[0]
	chat := &session.Session{ID: "fixture", AgentID: profile.StableID(), OwnerID: profile.OwnerID, Workspace: root}
	remember := tools.NewRemember(memories, bus)
	for _, args := range []map[string]any{
		{"destination": "memory", "note": "Use ISO dates in reports", "user_requested": true},
		{"destination": "memory", "note": "Reconcile the report total"},
		{"destination": "record", "name": "Requested handoff", "note": "Include the draft", "user_requested": true},
		{"destination": "record", "name": "Learned workflow", "note": "Check the manifest"},
	} {
		if _, err := remember.Call(t.Context(), chat, args); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := memories.WriteNote(memories.SharedPath(), memory.Write{Note: "Operator's own note", Scope: "user"}); err != nil {
		t.Fatal(err)
	}
	otherStore := filepath.Join(memories.Dir(), "owners", profile.OwnerID, "notes.md.records")
	if err := os.WriteFile(otherStore, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.settingsMemoryView(w, profile.StableID(), "", true)
	var result struct {
		Facts              []memory.Fact
		Records            []memory.SettingsRecord
		RecordsUnavailable bool `json:"records_unavailable"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || !result.RecordsUnavailable {
		t.Fatalf("memory view %d: %s (%v)", w.Code, w.Body, err)
	}
	origins := make(map[string]bool)
	for _, fact := range result.Facts {
		origins[fact.Text] = fact.UserRequested
		if fact.Text == "Reconcile the report total" && fact.SavedBy != profile.Name {
			t.Fatalf("saved by %q instead of %q", fact.SavedBy, profile.Name)
		}
	}
	for _, record := range result.Records {
		origins[record.Name] = record.UserRequested
	}
	want := map[string]bool{"Use ISO dates in reports": true, "Reconcile the report total": false, "Operator's own note": true, "Requested handoff": true, "Learned workflow": false}
	if !maps.Equal(origins, want) {
		t.Fatalf("memory origins %+v, want %+v", origins, want)
	}
}

func TestSkillEditorOwned784(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, events.NewBus())
	server.SetWorkspaceState(nil, memory.New(root, server.ConfigSnapshot, nil))
	profile := server.ConfigSnapshot().Agents[0]
	owner := skills.OwnerRoot(server.agentSkillsBase(), profile.OwnerID)
	if _, err := skills.WriteOwned(owner, "check", "---\nname: check\ndescription: Old instructions\n---\nCheck.\n"); err != nil {
		t.Fatal(err)
	}
	id := profile.StableID()
	if !strings.Contains(server.Index(id), "Old instructions") {
		t.Fatal("missing original index")
	}
	edit := func(action, revision string) skills.Document {
		req, err := json.Marshal(map[string]any{"action": action, "agent_id": id, "name": "check", "revision": revision, "description": "Revised instructions", "files": map[string]string{"SKILL.md": "Updated."}})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		server.skillEditor(w, httptest.NewRequest(http.MethodPost, "/api/skills/editor", strings.NewReader(string(req))))
		var doc skills.Document
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return doc
	}
	first := edit("open", "")
	next := edit("save", first.Revision)
	if next.Instructions != "Updated." || strings.Contains(server.CachedSkillIndex(id), "Old instructions") || !strings.Contains(server.Index(id), "Revised instructions") {
		t.Fatal("owned edit or index refresh failed")
	}
}

func TestOwnedSkillMenuSwitchOnlyChangesTheOwnedSkill744(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	path := filepath.Join(root, "harness.json")
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Data: root, Profile: root}, events.NewBus())
	server.SetWorkspaceState(nil, memory.New(root, server.ConfigSnapshot, nil))
	profile := server.ConfigSnapshot().Agents[0]
	owner := skills.OwnerRoot(server.agentSkillsBase(), profile.OwnerID)
	const name = "report-check"
	if _, err := skills.WriteOwned(owner, name, "---\nname: report-check\ndescription: Agent checklist\n---\nCheck the report.\n"); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(server.profileRoot(), "skills", name)
	if err := os.MkdirAll(shared, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("---\nname: report-check\ndescription: Shared checklist\n---\nShared instructions.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	toggle := func(enabled bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"action": "enable", "name": skills.OwnedSettingPrefix + name, "agent_id": profile.StableID(), "enabled": enabled})
		w := httptest.NewRecorder()
		server.skillsEndpoint(w, httptest.NewRequest("POST", "/api/skills", strings.NewReader(string(body))))
		if w.Code != 200 {
			t.Fatalf("skill switch %d: %s", w.Code, w.Body)
		}
		index := server.Index(profile.StableID())
		if strings.Contains(index, "Agent checklist") != enabled || !strings.Contains(index, "Shared checklist") {
			t.Fatalf("skill switch changed the wrong index: %s", index)
		}
	}
	toggle(false)
	toggle(true)
}

func TestAgentOwnedSkillsAndInstructionApproval3aj(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents[0].Prompt = "Original instructions"
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Reviewer", OwnerID: config.NewAgentOwnerID(), Toolset: config.FullToolset()})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Data: root, Profile: root}, bus)
	memories := memory.New(root, server.ConfigSnapshot, nil)
	server.SetWorkspaceState(nil, memories)
	runner := agent.NewRunner(bus, tools.New(), nil, cfg.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	chat := &session.Session{ID: "chat", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, Workspace: root, Run: session.RunState{RunID: "run", Status: "running"}, AgentSkillsBase: server.agentSkillsBase()}
	other := &session.Session{ID: "other", AgentID: "reviewer", OwnerID: cfg.Agents[1].OwnerID, Workspace: t.TempDir(), AgentSkillsBase: server.agentSkillsBase()}
	tool := tools.AgentSkill{Change: server.ChangeAgentSkill}
	const content = "---\nname: fixture-skill\ndescription: Check a fixture.\n---\nRead the fixture.\n"
	result := tool.CallDetailed(t.Context(), chat, map[string]any{"action": "write", "name": "fixture-skill", "text": content})
	if result.Err != nil || result.Metadata["agent_skill_name"] != "fixture-skill" {
		t.Fatal(result.Err)
	}
	skillRoot := skills.OwnerRoot(server.agentSkillsBase(), chat.OwnerID)
	skillPath := filepath.Join(skillRoot, "fixture-skill", "SKILL.md")
	for _, item := range []struct {
		name string
		want bool
	}{{"agent_b", true}, {"reviewer", false}} {
		if strings.Contains(server.Index(item.name), "fixture-skill") != item.want {
			t.Fatal("wrong owner for skill index", item.name)
		}
	}
	for _, item := range []*session.Session{chat, {AgentID: chat.AgentID, OwnerID: chat.OwnerID, AgentSkillsBase: chat.AgentSkillsBase}, {Role: "e", AgentID: chat.AgentID, OwnerID: chat.OwnerID, AgentSkillsBase: chat.AgentSkillsBase}} {
		readRoot, err := item.ReadRoot(skillPath)
		if err != nil || readRoot != skillRoot {
			t.Fatal("owner or its helper could not open its skill", err)
		}
	}
	readRoot, err := other.ReadRoot(skillPath)
	if err != nil || readRoot == skillRoot {
		t.Fatal("another agent got the owner's skill scope", err)
	}
	changes, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	const next = "Check the retained sheet first."
	propose := func(decision string) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, _, err := server.ChangeAgentSkill(t.Context(), chat, "propose_instructions", "", next)
			done <- err
		}()
		for event := range changes {
			if event.Type != events.ApprovalRequired {
				continue
			}
			data := event.Data.(map[string]any)
			args := data["args"].(map[string]any)
			before, _ := server.ConfigSnapshot().AgentByOwnerID(chat.OwnerID)
			if args["before"] != "Original instructions" || args["after"] != next || before.Prompt == next {
				t.Fatal("proposal did not show both versions before saving")
			}
			if runner.Gate().Decide(chat.ID, "instruction-edit-run", "session") == nil {
				t.Fatal("a one-proposal approval accepted a chat grant")
			}
			if err := runner.Gate().Decide(chat.ID, "instruction-edit-run", decision); err != nil {
				t.Fatal(err)
			}
			break
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	propose("deny")
	if agent, _ := server.ConfigSnapshot().AgentByOwnerID(chat.OwnerID); agent.Prompt != "Original instructions" {
		t.Fatal("dismiss changed instructions")
	}
	propose("once")
	if agent, _ := server.ConfigSnapshot().AgentByOwnerID(chat.OwnerID); agent.Prompt != next {
		t.Fatal("Apply did not save the instructions")
	}
	if agent, _ := server.ConfigSnapshot().AgentByOwnerID(other.OwnerID); agent.Prompt != "" {
		t.Fatal("Apply changed another agent")
	}
	response := httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"owned-share","agent_id":"agent_b","name":"fixture-skill"}`)))
	if response.Code != http.StatusOK || !strings.Contains(server.Index("reviewer"), "skill:/fixture-skill/SKILL.md") {
		t.Fatalf("skill did not move to shared: %s", response.Body)
	}
	if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
		t.Fatal("shared move left an owned copy", err)
	}
}

// item 3am: one agent saves notes and writes a skill; its Activity counts and lists them and
// the other agent's shows neither.
func TestActivityShowsOnlyWhatEachAgentLearned3am(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Reviewer", OwnerID: config.NewAgentOwnerID(), Toolset: config.FullToolset()})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Data: root, Profile: root}, bus)
	memories := memory.New(root, server.ConfigSnapshot, nil)
	server.SetWorkspaceState(nil, memories)
	manager := stats.New(root, session.NewRegistry(bus, nil, nil, 0, nil), bus)
	server.SetStats(manager)
	if err := os.MkdirAll(filepath.Dir(memories.SharedPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memories.SharedPath(), []byte("- 2026-01-01 The person typed this.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remember := tools.NewRemember(memories, bus)
	remember.SetLearned(server.Learned)
	chat := &session.Session{ID: "chat", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, Workspace: root, Run: session.RunState{RunID: "run", Status: "running"}, AgentSkillsBase: server.agentSkillsBase()}
	save := func(args map[string]any) {
		t.Helper()
		if _, err := remember.Call(t.Context(), chat, args); err != nil {
			t.Fatal(err)
		}
	}
	save(map[string]any{"note": "Beans go in bed A", "destination": "memory", "subject": "Beans", "fact": "bed"})
	save(map[string]any{"note": "Beans go in bed B", "destination": "memory", "subject": "Beans", "fact": "bed"})
	save(map[string]any{"note": "Beans go in bed B", "destination": "memory", "subject": "Beans", "fact": "bed"})
	save(map[string]any{"note": "Row one. Row two.", "destination": "record", "name": "Rows"})
	const content = "---\nname: fixture-skill\ndescription: Check a fixture.\n---\nRead the fixture.\n"
	for range 2 {
		if _, _, err := server.ChangeAgentSkill(t.Context(), chat, "write", "fixture-skill", content); err != nil {
			t.Fatal(err)
		}
	}
	type answer struct {
		Learned  learnedNow             `json:"learned"`
		Learning []stats.LearningChange `json:"learning"`
	}
	read := func(agent string) (value answer) {
		t.Helper()
		response := httptest.NewRecorder()
		server.stats(response, httptest.NewRequest(http.MethodGet, "/api/stats/"+agent, nil))
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil || response.Code != http.StatusOK {
			t.Fatal(response.Code, response.Body, err)
		}
		return value
	}
	kinds := func(value answer) string {
		var list []string
		for _, change := range value.Learning {
			list = append(list, change.Kind+"="+change.Name)
		}
		return strings.Join(list, "; ")
	}
	own := read("agent_b")
	if own.Learned.Notes != 2 || own.Learned.Skills != 1 || own.Learned.YoursNotes != 1 {
		t.Fatalf("counts on disk: %+v", own.Learned)
	}
	if got, want := kinds(own), "note added=Beans go in bed A; note changed=Beans go in bed B; note added=Rows; skill added=fixture-skill; skill changed=fixture-skill"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if own.Learning[0].Chat != "chat" || own.Learning[0].At == "" {
		t.Fatalf("a change lost its chat or time: %+v", own.Learning[0])
	}
	if other := read("reviewer"); other.Learned.Notes != 0 || other.Learned.Skills != 0 || len(other.Learning) != 0 || other.Learned.YoursNotes != 1 {
		t.Fatalf("another agent's page shows it: %+v", other)
	}
	// The person removes the note from the OTHER agent's view of the shared notes: it is
	// still written down for the agent that wrote it.
	facts, err := memories.Facts("reviewer", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		body, _ := json.Marshal(map[string]any{"agent_id": "reviewer", "reference": fact.Reference, "confirm": true})
		response := httptest.NewRecorder()
		server.agentMemoryRemove(response, httptest.NewRequest(http.MethodPost, "/api/agent-memory/remove", strings.NewReader(string(body))))
		if response.Code != http.StatusOK {
			t.Fatal(response.Body)
		}
	}
	if err := manager.Clear(chat.OwnerID); err != nil {
		t.Fatal(err)
	}
	own = read("agent_b")
	if own.Learned.Notes != 1 || own.Learned.YoursNotes != 0 || !strings.HasSuffix(kinds(own), "; note removed=Beans go in bed B") || len(own.Learning) != 6 {
		t.Fatalf("after removal and Clear stats: %+v", own)
	}
	if other := read("reviewer"); len(other.Learning) != 0 {
		t.Fatalf("the removal went to the wrong agent: %+v", other.Learning)
	}
}

func TestAgentSkillsAtTheirFullBound3aj(t *testing.T) {
	root := skills.OwnerRoot(filepath.Join(t.TempDir(), "owners"), config.NewAgentOwnerID())
	for index := 0; index < 64; index++ {
		name := "skill-" + strconv.Itoa(index)
		intro := "---\nname: " + name + "\ndescription: Check the fixture.\n---\n"
		if _, err := skills.WriteOwned(root, name, intro+strings.Repeat("x", 64*1024-len(intro))); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := skills.OwnedCatalog(root)
	if len(list) != 64 {
		t.Fatalf("owned catalog got %d skills at the bound", len(list))
	}
	if _, err := skills.WriteOwned(root, "overflow", "---\nname: overflow\ndescription: Extra.\n---\n"); err == nil {
		t.Fatal("the owned catalog exceeded its count bound")
	}
}

func TestProfilesEndpointCreatesRenamesAndSwitches(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	manager, _, err := profiles.Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: manager.Root(manager.Active())}, events.NewBus())
	server.SetProfiles(manager)
	var switched string
	server.SetProfileChanged(func(value string) error { switched = value; return nil })

	response := profileCall(t, server, `{"action":"create","name":"Second"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("create: %d %s", response.Code, response.Body.String())
	}
	response = profileCall(t, server, `{"action":"switch","name":"Second"}`)
	if response.Code != http.StatusOK || manager.Active() != "Second" || switched != manager.Root("Second") {
		t.Fatalf("switch: %d active=%q callback=%q body=%s", response.Code, manager.Active(), switched, response.Body.String())
	}
	response = profileCall(t, server, `{"action":"rename","name":"Second","new_name":"Work"}`)
	if response.Code != http.StatusOK || manager.Active() != "Work" {
		t.Fatalf("rename: %d active=%q body=%s", response.Code, manager.Active(), response.Body.String())
	}
	state := server.snapshot()
	profilesState := state["profiles"].(map[string]any)
	if profilesState["active"] != "Work" {
		t.Fatalf("state profiles=%+v", profilesState)
	}
}

func TestChatSkillRequestRaisesTheExistingCard2pc(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", Toolset: config.FullToolset()})
	configPath := filepath.Join(root, "harness.json")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	server := newTestServer(t, &cfg, configPath, t.TempDir(), RuntimeRoots{Data: root, Profile: root}, bus)
	runner := agent.NewRunner(bus, tools.New(), nil, cfg.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	source := filepath.Join(t.TempDir(), "report-kit")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: report-kit\ndescription: Builds invented fixture reports.\n---\nProcedure.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chat := &session.Session{ID: "chat", Workspace: workspace, Run: session.RunState{RunID: "run"}}
	tool := tools.AgentSkill{Change: server.ChangeAgentSkill, Add: server.AddSkillFromChat}
	add := func(path string) (string, error) {
		detail := tool.CallDetailed(context.Background(), chat, map[string]any{"action": "add", "path": path})
		return detail.Content, detail.Err
	}
	offer := func(path, name, decision string) (map[string]any, string) {
		eventsCh, unsubscribe := bus.Subscribe()
		defer unsubscribe()
		done := make(chan string, 1)
		go func() { detail, _ := add(path); done <- detail }()
		event := <-eventsCh
		data := event.Data.(map[string]any)
		if err := runner.Gate().Decide(chat.ID, "skill-proposal-"+name, decision); err != nil {
			t.Fatal(err)
		}
		return data, <-done
	}
	eventsCh, unsubscribe := bus.Subscribe()
	done := make(chan string, 1)
	go func() { detail, _ := add(source); done <- detail }()
	event := <-eventsCh
	data := event.Data.(map[string]any)
	if err := runner.Gate().Decide(chat.ID, "skill-proposal-report-kit", "once"); err != nil {
		t.Fatal(err)
	}
	unsubscribe()
	card, detail := data, <-done
	if card["name"] != "Add skill report-kit?" || !strings.Contains(card["args"].(map[string]any)["skill_md"].(string), "Builds invented") || detail != "skill report-kit added" {
		t.Fatalf("card=%+v detail=%q", card, detail)
	}
	state := server.skillState()
	if len(state) != 1 || !state[0].Enabled || state[0].Source != "added in chat from "+source || !strings.Contains(server.Index(cfg.DefaultAgentID()), "report-kit | Builds invented fixture reports.") {
		t.Fatalf("skills=%+v", state)
	}
	review, _ := server.skillCatalog("review")
	if len(review) != 1 || review[0].Enabled {
		t.Fatalf("chat-added skill should be off for the other profile: %+v", review)
	}
	declined := filepath.Join(t.TempDir(), "declined-skill")
	_ = os.MkdirAll(declined, 0o700)
	_ = os.WriteFile(filepath.Join(declined, "SKILL.md"), []byte("---\nname: declined-skill\ndescription: Must not be copied.\n---\n"), 0o600)
	before, _ := os.ReadFile(filepath.Join(root, "skills", "report-kit", "SKILL.md"))
	_, detail = offer(declined, "declined-skill", "deny")
	after, _ := os.ReadFile(filepath.Join(root, "skills", "report-kit", "SKILL.md"))
	_, copiedErr := os.Stat(filepath.Join(root, "skills", "declined-skill"))
	if detail != "skill proposal declined" || string(before) != string(after) || !os.IsNotExist(copiedErr) {
		t.Fatalf("decline changed profile: %q", detail)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	_ = os.MkdirAll(bad, 0o700)
	_ = os.WriteFile(filepath.Join(bad, "SKILL.md"), []byte("---\nname: BAD\ndescription: invalid\n---\n"), 0o600)
	missing := filepath.Join(t.TempDir(), "missing")
	_ = os.MkdirAll(missing, 0o700)
	for path, want := range map[string]string{missing: "SKILL.md is missing", bad: "name must be"} {
		if got, err := add(path); err == nil || got != "" || !strings.Contains(err.Error(), want) {
			t.Fatalf("invalid %s: %q %v", path, got, err)
		}
	}
	if got, err := add("skills/report-kit"); err == nil || got != "" {
		t.Fatalf("a relative path was accepted: %q", got)
	}
	prompt, _ := os.ReadFile(filepath.Join("..", "..", "prompts", "system.md"))
	if strings.Contains(string(prompt), "as a skill") {
		t.Fatal("the system prompt still teaches the sentence")
	}
	writeSkill, _ := os.ReadFile(filepath.Join("..", "skills", "included", "write-skill", "SKILL.md"))
	if text := string(writeSkill); !strings.Contains(text, "Call `agent_skill` with `action` set to `add`") || strings.Contains(text, "as a skill`") {
		t.Fatalf("write-skill does not end by sending its folder to the card")
	}
}

func TestChatSkillProposalReplacesAUserSkillButNeverAnIncludedSkill2u9(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Skills = map[string]config.SkillSetting{"report-kit": {Enabled: false, Source: "old"}}
	configPath := filepath.Join(root, "harness.json")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(root, "skills", "report-kit")
	if err := os.MkdirAll(stored, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stored, "SKILL.md"), []byte("---\nname: report-kit\ndescription: Old description.\n---\nold\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stored, "old-only.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "replacement")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: report-kit\ndescription: New description.\n---\nnew\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "new-only.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	server := newTestServer(t, &cfg, configPath, t.TempDir(), RuntimeRoots{Data: root, Profile: root}, bus)
	runner := agent.NewRunner(bus, tools.New(), nil, cfg.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	chat := &session.Session{ID: "chat", Role: "b", Workspace: t.TempDir(), Run: session.RunState{RunID: "run"}}
	add := func(path string) (string, error) { return server.AddSkillFromChat(context.Background(), chat, path) }
	offer := func(decision string) (map[string]any, string) {
		eventsCh, unsubscribe := bus.Subscribe()
		defer unsubscribe()
		done := make(chan string, 1)
		go func() { detail, _ := add(source); done <- detail }()
		event := <-eventsCh
		data := event.Data.(map[string]any)
		if err := runner.Gate().Decide(chat.ID, "skill-proposal-report-kit", decision); err != nil {
			t.Fatal(err)
		}
		return data, <-done
	}
	before, _ := os.ReadFile(filepath.Join(stored, "SKILL.md"))
	card, detail := offer("deny")
	afterDecline, _ := os.ReadFile(filepath.Join(stored, "SKILL.md"))
	if card["name"] != "Replace skill report-kit?" || detail != "skill proposal declined" || string(afterDecline) != string(before) {
		t.Fatalf("card=%+v detail=%q", card, detail)
	}
	_, detail = offer("approve")
	after, _ := os.ReadFile(filepath.Join(stored, "SKILL.md"))
	if detail != "skill report-kit replaced" || !strings.Contains(string(after), "New description") || cfg.Agents[0].Skills["report-kit"].Enabled {
		t.Fatalf("detail=%q skill=%q setting=%+v", detail, after, cfg.Agents[0].Skills["report-kit"])
	}
	if _, err := os.Stat(filepath.Join(stored, "old-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("old file remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stored, "new-only.txt")); err != nil {
		t.Fatalf("new file missing: %v", err)
	}

	included := filepath.Join(root, "skills", ".included", "write-skill")
	if err := os.MkdirAll(included, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(included, "SKILL.md"), []byte("---\nname: write-skill\ndescription: Included.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shipped := filepath.Join(t.TempDir(), "write-skill")
	if err := os.MkdirAll(shipped, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shipped, "SKILL.md"), []byte("---\nname: write-skill\ndescription: Replacement.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := add(shipped); err == nil || err.Error() != "skill proposal refused: included skill \"write-skill\" cannot be replaced" {
		t.Fatalf("included=%q %v", got, err)
	}

	for _, role := range []string{"c", "e"} {
		chat.Role = role
		if got, err := add(source); err == nil || got != "" {
			t.Fatalf("role %s raised proposal: %q %v", role, got, err)
		}
	}
}

func TestSkillImportUsesNormalizedPathAndArrivesOnForSelectedAgent2u7(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", Toolset: config.FullToolset()})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	manager, _, err := profiles.Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: manager.Root(manager.Active())}, events.NewBus())
	server.SetProfiles(manager)
	source := filepath.Join(t.TempDir(), "report-kit")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: report-kit\ndescription: Builds invented fixture reports.\n---\nProcedure.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"action":"import","path":` + strconv.Quote(`  "`+source+`" `) + `}`
	response := httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(body)))
	if response.Code != 200 {
		t.Fatalf("import=%d %s", response.Code, response.Body.String())
	}
	state := server.skillState()
	if len(state) != 1 || !state[0].Enabled || !strings.Contains(state[0].Source, source) {
		t.Fatalf("state=%+v", state)
	}
	review, _ := server.skillCatalog("review")
	if len(review) != 1 || review[0].Enabled {
		t.Fatalf("new skill should be off for the other agent: %+v", review)
	}
	server.skillsEndpoint(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"rescan"}`)))
	if !server.skillState()[0].Enabled {
		t.Fatalf("rescan state=%+v", server.skillState())
	}
	restarted, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	reopened, _, err := profiles.Open(root, path, restarted)
	if err != nil {
		t.Fatal(err)
	}
	afterRestart := newTestServer(t, restarted, path, t.TempDir(), RuntimeRoots{Data: root, Profile: reopened.Root(reopened.Active())}, events.NewBus())
	if !afterRestart.skillState()[0].Enabled {
		t.Fatal("selected agent skill did not stay on after restart")
	}
	review, _ = afterRestart.skillCatalog("review")
	if review[0].Enabled {
		t.Fatalf("other agent skill came on after restart: %+v", review)
	}
}

func TestSkillImportErrorsNameTheTriedPath2pe(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), t.TempDir(), RuntimeRoots{Data: root, Profile: root}, events.NewBus())
	noSkill := t.TempDir()
	for _, tried := range []string{"", filepath.Join(root, "missing"), noSkill} {
		body := `{"action":"import","path":` + strconv.Quote(tried) + `}`
		response := httptest.NewRecorder()
		server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(body)))
		var result struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &result)
		if response.Code != 400 || !strings.Contains(result.Error, displaySkillPath(tried)) || strings.Contains(result.Error, "open SKILL.md") {
			t.Errorf("tried=%q decoded=%q want=%q response=%d %s", tried, result.Error, displaySkillPath(tried), response.Code, response.Body.String())
		}
	}
}

func TestAnyFolderAddsOnlyPickedSkillsAndRemoveClearsEveryProfile2u7(t *testing.T) {
	root, picked := t.TempDir(), t.TempDir()
	profile := filepath.Join(root, "profile")
	if err := os.MkdirAll(filepath.Join(profile, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSkill := func(relative, name, description string) string {
		dir := filepath.Join(picked, relative)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: " + description + "\n---\nProcedure.\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	writeSkill("one", "one", "First skill.")
	writeSkill(filepath.Join("middle", "two"), "two", "Second skill.")
	writeSkill(filepath.Join("deep", "more", "three"), "three", "Third skill.")
	cfg := config.Defaults(root)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", Toolset: config.FullToolset()})
	configPath := filepath.Join(root, "harness.json")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, configPath, t.TempDir(), RuntimeRoots{Data: root, Profile: profile}, events.NewBus())
	preview, err := server.discoverSkillFolder(picked)
	if err != nil || len(preview.Rows) != 3 {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	if _, err := os.Stat(filepath.Join(profile, "skills", "one")); !os.IsNotExist(err) {
		t.Fatalf("preview copied a skill: %v", err)
	}
	body := `{"action":"import-many","agent_id":"agent_b","path":` + strconv.Quote(picked) + `,"include":["skill:one","skill:three"]}`
	response := httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(body)))
	if response.Code != 200 {
		t.Fatalf("add=%d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(profile, "skills", "two")); !os.IsNotExist(err) {
		t.Fatalf("unticked skill was copied: %v", err)
	}
	selected, _ := server.skillCatalog("agent_b")
	review, _ := server.skillCatalog("review")
	if len(selected) != 2 || !selected[0].Enabled || !selected[1].Enabled || review[0].Enabled || review[1].Enabled {
		t.Fatalf("selected=%+v review=%+v", selected, review)
	}
	response = httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"remove","agent_id":"agent_b","name":"one"}`)))
	if response.Code != 200 {
		t.Fatalf("remove=%d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(profile, "skills", "one")); !os.IsNotExist(err) || strings.Contains(server.Index("agent_b"), "one |") || strings.Contains(server.Index("review"), "one |") {
		t.Fatalf("removed skill survived: stat=%v selected=%q review=%q", err, server.Index("agent_b"), server.Index("review"))
	}
}

func TestReplacingSkillPreservesEveryProfileSwitchAndIncludedCannotReplace2u7(t *testing.T) {
	root, profile := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "skills", "stored"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := []byte("---\nname: stored\ndescription: Old.\n---\n")
	if err := os.WriteFile(filepath.Join(profile, "skills", "stored", "SKILL.md"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	picked := filepath.Join(t.TempDir(), "stored")
	if err := os.MkdirAll(picked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(picked, "SKILL.md"), []byte("---\nname: stored\ndescription: New.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	cfg.Agents[0].Skills = map[string]config.SkillSetting{"stored": {Enabled: false}}
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", Toolset: config.FullToolset(), Skills: map[string]config.SkillSetting{"stored": {Enabled: true}}})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: profile}, events.NewBus())
	body := `{"action":"import-many","agent_id":"agent_b","path":` + strconv.Quote(picked) + `,"include":["skill:stored"]}`
	response := httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(body)))
	updated, _ := os.ReadFile(filepath.Join(profile, "skills", "stored", "SKILL.md"))
	if response.Code != 200 || !strings.Contains(string(updated), "description: New.") || cfg.Agents[0].Skills["stored"].Enabled || !cfg.Agents[1].Skills["stored"].Enabled {
		t.Fatalf("replace=%d updated=%q agents=%+v", response.Code, updated, cfg.Agents)
	}
	response = httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"enable","agent_id":"agent_b","name":"stored","enabled":true}`)))
	if response.Code != 200 || !cfg.Agents[0].Skills["stored"].Enabled || !cfg.Agents[1].Skills["stored"].Enabled {
		t.Fatalf("profile-only toggle=%d agents=%+v", response.Code, cfg.Agents)
	}
	included := filepath.Join(profile, "skills", ".included", "shipped")
	if err := os.MkdirAll(included, 0o700); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"replace","name":"shipped","path":`+strconv.Quote(picked)+`}`)))
	if response.Code != 400 || !strings.Contains(response.Body.String(), "cannot be replaced") {
		t.Fatalf("included replace=%d %s", response.Code, response.Body.String())
	}
}

func TestSkillsMasterPersistsWithoutChangingIndividualChoices(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents[0].Skills = map[string]config.SkillSetting{"report": {Enabled: true}, "review": {Enabled: false}}
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Review", Toolset: config.FullToolset(), Skills: map[string]config.SkillSetting{"review": {Enabled: true}}})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Data: root, Profile: root}, events.NewBus())
	for _, enabled := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"master","agent_id":"agent_b","enabled":`+strconv.FormatBool(enabled)+`}`))
		response := httptest.NewRecorder()
		server.skillsEndpoint(response, request)
		if response.Code != 200 {
			t.Fatalf("save: %d %s", response.Code, response.Body.String())
		}
		restored, _, _, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if restored.AgentSkillsDisabled("agent_b") == enabled || restored.AgentSkillsDisabled("review") {
			t.Fatal("the master setting did not persist independently")
		}
		if !restored.Agents[0].Skills["report"].Enabled || restored.Agents[0].Skills["review"].Enabled || !restored.Agents[1].Skills["review"].Enabled {
			t.Fatal("a master switch changed a saved individual choice")
		}
	}
}

// Item 30r upgrade replay: a skill the removed Hermes import wrote — its folder
// under the profile's skills, its manifest beside them and its setting saved as
// imported from a folder — is still listed, loads and runs its script.
func TestSkillFromRemovedImportStillListedAndRuns30r(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "profile")
	destination := filepath.Join(profile, "skills", "report-kit")
	files := map[string]string{
		"skills/report-kit/SKILL.md":        "---\nname: report-kit\ndescription: Builds reports.\n---\nRun scripts/run.ps1.\n",
		"skills/report-kit/scripts/run.ps1": "Write-Output 'stub-ok'",
		".hermes-import.json":               `{"files":{"skills/report-kit/SKILL.md":{"source":"a","destination":"b"}}}` + "\n",
	}
	for name, body := range files {
		path := filepath.Join(profile, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(root)
	cfg.Agents[0].Skills = map[string]config.SkillSetting{"report-kit": {Enabled: true, Source: "imported from folder"}}
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), t.TempDir(), RuntimeRoots{Data: root, Profile: profile}, events.NewBus())
	response := httptest.NewRecorder()
	server.skillsEndpoint(response, httptest.NewRequest(http.MethodPost, "/api/skills", strings.NewReader(`{"action":"rescan"}`)))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"name":"report-kit"`) {
		t.Fatalf("rescan=%d %s", response.Code, response.Body.String())
	}
	listed := false
	for _, item := range server.skillState() {
		listed = listed || (item.Name == "report-kit" && item.Enabled)
	}
	if !listed || !strings.Contains(server.Index(cfg.DefaultAgentID()), "report-kit | Builds reports.") {
		t.Fatalf("skill not listed on: %+v index=%s", server.skillState(), server.Index(cfg.DefaultAgentID()))
	}
	if body, _, _, err := skills.Load(filepath.Join(profile, "skills"), filepath.Join(profile, "skill-state"), "report-kit"); err != nil || !strings.Contains(body, "Run scripts/run.ps1.") {
		t.Fatalf("load=%q err=%v", body, err)
	}
	if runtime.GOOS == "windows" {
		run := quietproc.Quiet(exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-File", filepath.Join(destination, "scripts", "run.ps1")))
		run.Dir = destination
		if output, err := run.CombinedOutput(); err != nil || !strings.Contains(string(output), "stub-ok") {
			t.Fatalf("script=%q err=%v", output, err)
		}
	}
}

func TestProfileSwitchRefusesLiveRun(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	manager, _, err := profiles.Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Create("Second"); err != nil {
		t.Fatal(err)
	}
	writers, err := events.NewWriters(filepath.Join(manager.Root(manager.Active()), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	bus := events.NewBus()
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: manager.Root(manager.Active())}, bus)
	server.SetProfiles(manager)
	registry := session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot)
	server.SetRegistry(registry)
	item, err := registry.Create("live", cfg.DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	item.SetRun(session.RunState{Status: "running"})
	response := profileCall(t, server, `{"action":"switch","name":"Second"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "stop the run first") {
		t.Fatalf("response: %d %s", response.Code, response.Body.String())
	}
}

func TestConfigUpdatePersistsAgentsInActiveProfile(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Alpha", OwnerID: config.NewAgentOwnerID()})
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	manager, _, err := profiles.Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	first := manager.Active()
	if err := manager.Create("Second"); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: manager.Root(manager.Active())}, events.NewBus())
	server.SetProfiles(manager)
	agents := append([]config.Agent(nil), cfg.Agents...)
	agents[1].Name = "Persisted agent"
	body, err := json.Marshal(map[string]any{"agents": agents})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("config update: %d %s", response.Code, response.Body.String())
	}
	if got := profileCall(t, server, `{"action":"switch","name":"Second"}`); got.Code != http.StatusOK {
		t.Fatalf("switch second: %d %s", got.Code, got.Body.String())
	}
	if got := profileCall(t, server, `{"action":"switch","name":"`+first+`"}`); got.Code != http.StatusOK {
		t.Fatalf("switch back: %d %s", got.Code, got.Body.String())
	}
	if cfg.Agents[1].Name != "Persisted agent" || cfg.Agents[1].OwnerID != agents[1].OwnerID {
		t.Fatalf("active profile agent was not persisted: %+v", cfg.Agents)
	}
}

func profileCall(t *testing.T, server *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/profiles", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code == http.StatusOK {
		var value map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
	}
	return response
}

// Item 2m0 (e) and its acceptance: two profiles, a write through each route,
// and the machine file's per-profile sections unchanged.
//
// This is the test rel-1.20.0 did not have, and the defect it would have caught
// is that EVERY writer of the machine file marshals the live configuration,
// which is the merge. A route that came to change a connection wrote whichever
// profile was active into the machine's defaults as a side effect.
func TestMachineFileKeepsItsOwnPerProfileSections2m0(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	path := filepath.Join(root, "harness.json")
	cfg.Chat.TextSize = "" // the machine's default: unset
	cfg.Agents = []config.Agent{{Name: "Coder", B: "local", Toolset: config.FullToolset()}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	manager, _, err := profiles.Open(root, path, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, t.TempDir(), RuntimeRoots{Data: root, Profile: manager.Root(manager.Active())}, events.NewBus())
	server.SetProfiles(manager)

	// The active profile takes an opinion about a per-profile setting.
	cfg.Chat.TextSize = "large"
	if err := manager.SaveActive(); err != nil {
		t.Fatal(err)
	}

	// A MACHINE write, through the boundary every machine-scoped route now uses.
	// Nothing about it concerns typography.
	next := cfg
	next.Shell.AskUntrustedOperator = new(bool)
	if err := server.saveMachineConfig(next); err != nil {
		t.Fatal(err)
	}
	onDisk, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Chat.TextSize != nil && onDisk.Chat.TextSize != "" {
		t.Errorf("a machine write carried the profile's text size into the machine file: %q", onDisk.Chat.TextSize)
	}
	if onDisk.Shell.ConfirmUntrustedOperator() {
		t.Error("the machine write did not land")
	}

	// A PER-PROFILE write, through the other boundary: it must land, and it must
	// land in the PROFILE rather than in the machine file. (c)'s rejected fix
	// failed exactly here -- it preserved the machine file's sections from disk
	// and dropped this write entirely.
	cfg.Agents[0].Prompt = "Use the fixture convention."
	if err := server.saveProfileConfig(cfg); err != nil {
		t.Fatal(err)
	}
	settings, err := manager.Settings(manager.Active())
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) == 0 || settings.Agents[0].Prompt != "Use the fixture convention." {
		t.Errorf("the agent-role write did not reach the profile: %+v", settings.Agents)
	}
	if onDisk, _, _, err := config.Load(path); err != nil {
		t.Fatal(err)
	} else if onDisk.Chat.TextSize != nil && onDisk.Chat.TextSize != "" {
		t.Errorf("the per-profile write carried typography into the machine file: %q", onDisk.Chat.TextSize)
	}

	// And a second profile still inherits the MACHINE's value rather than the
	// first profile's, which is the consequence all of this exists to protect.
	if err := manager.Create("Second"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Switch("Second"); err != nil {
		t.Fatal(err)
	}
	if cfg.Chat.TextSize != "" {
		t.Errorf("the second profile inherited the first profile's text size: %q", cfg.Chat.TextSize)
	}
}

func TestFontFamiliesShipFirstCacheAndRefresh2rg(t *testing.T) {
	calls := 0
	server := &Server{fontState: fontState{loader: func() ([]string, error) {
		calls++
		if calls == 1 {
			return []string{"Zulu", "arial", "IBM Plex Sans", "Arial", " beta "}, nil
		}
		return []string{"Gamma"}, nil
	}}}
	first, err := server.fontFamilies(false)
	if err != nil {
		t.Fatal(err)
	}
	wantFirst := []string{"IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic", "Arial", "beta", "Zulu"}
	if strings.Join(first, "|") != strings.Join(wantFirst, "|") {
		t.Fatalf("families = %#v, want %#v", first, wantFirst)
	}
	first[0] = "mutated caller copy"
	cached, err := server.fontFamilies(false)
	if err != nil || calls != 1 || cached[0] != "IBM Plex Sans" {
		t.Fatalf("cache result=%#v calls=%d err=%v", cached, calls, err)
	}
	refreshed, err := server.fontFamilies(true)
	if err != nil || calls != 2 || strings.Join(refreshed, "|") != "IBM Plex Sans|Atkinson Hyperlegible|OpenDyslexic|Gamma" {
		t.Fatalf("refresh result=%#v calls=%d err=%v", refreshed, calls, err)
	}
}
