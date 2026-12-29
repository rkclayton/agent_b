package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/memory"
	"harness/internal/quietproc"
	"harness/internal/session"
)

func TestRememberSeparatesFactsFromWorkingHabitsInItsModelSchema(t *testing.T) {
	registry := New(NewRemember(nil, nil))
	schema, err := json.Marshal(registry.Schemas(map[string]bool{"remember": true}))
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{"repository and environment notes are facts any agent needs", "build tools, installed software, or paths", "work habits, preferences, and lessons in your notes or skills"} {
		if !strings.Contains(strings.ToLower(string(schema)), phrase) {
			t.Errorf("remember schema omits %q", phrase)
		}
	}
}

func memoryTools(t *testing.T) (*Remember, *Recall, *session.Session, string) {
	t.Helper()
	baseDir := t.TempDir()
	workspace := filepath.Join(baseDir, "workspace")
	cfg := config.Defaults(workspace)
	coder := config.Agent{Name: "coder", OwnerID: config.NewAgentOwnerID()}
	cfg.Agents = append(cfg.Agents, coder)
	cfg.Memory.Dir = filepath.Join(baseDir, "memory")
	manager := memory.New(baseDir, func() config.Config { return cfg }, nil)
	return NewRemember(manager, events.NewBus()), NewRecall(manager, nil), &session.Session{ID: "memory-test", AgentID: "coder", OwnerID: coder.OwnerID, Workspace: workspace}, baseDir
}

func TestRepositoryNoteLivesOutsideGitAndLoadsFromSubfolders32z(t *testing.T) {
	remember, _, item, base := memoryTools(t)
	repo, other := filepath.Join(base, "repo"), filepath.Join(base, "other")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := quietproc.Quiet(exec.Command("git", "init", "-q", repo))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s %v", output, err)
	}
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	before, err := os.ReadFile(excludePath)
	if err != nil {
		t.Fatal(err)
	}
	item.Workspace = filepath.Join(repo, "nested")
	item.Scratch = false
	item.Run.LastRunID = "r1"
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": "fixture repository fact", "scope": "repository"}); err != nil || !strings.HasPrefix(result, "ok:") {
		t.Fatalf("remember=%q %v", result, err)
	}
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": strings.Repeat("x", 600), "scope": "repository"}); err != nil || !strings.HasPrefix(result, "ok:") {
		t.Fatalf("600-character repo note=%q %v", result, err)
	}
	item.Run.LastRunID = "r2"
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": strings.Repeat("x", 800), "scope": "repository"}); err != nil || !strings.HasPrefix(result, "ok:") {
		t.Fatalf("800-character repo note result=%q err=%v", result, err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".agentb")); !os.IsNotExist(err) {
		t.Fatalf("remember created an application folder in the repo: %v", err)
	}
	manager := remember.memory
	content, err := os.ReadFile(manager.Path(repo))
	if err != nil || !strings.Contains(string(content), "fixture repository fact") {
		t.Fatalf("repo notes=%q %v", content, err)
	}
	exclude, _ := os.ReadFile(excludePath)
	if string(exclude) != string(before) {
		t.Fatalf("exclude=%q", exclude)
	}
	cmd = quietproc.Quiet(exec.Command("git", "-C", repo, "status", "--porcelain"))
	if output, err := cmd.CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("git status=%q %v", output, err)
	}
	block, _, err := manager.Load(context.Background(), filepath.Join(repo, "another"), "")
	if err != nil || !strings.Contains(block, "fixture repository fact") {
		t.Fatalf("same repo=%q %v", block, err)
	}
	if block, _, err = manager.Load(context.Background(), other, ""); err != nil || strings.Contains(block, "fixture repository fact") {
		t.Fatalf("other folder=%q %v", block, err)
	}
	if err := os.WriteFile(manager.Path(repo), []byte(strings.Repeat("bounded ", 1200)), 0o600); err != nil {
		t.Fatal(err)
	}
	if block, _, err = manager.Load(context.Background(), repo, ""); err != nil || !strings.Contains(block, "exceed 8 KB") || strings.Contains(block, "bounded bounded") {
		t.Fatalf("oversize pointer=%q %v", block, err)
	}
}

func TestRepositoryNoteUsesTheChatProjectAndRefusesAmbiguity2tt(t *testing.T) {
	remember, _, item, base := memoryTools(t)
	first, second := filepath.Join(base, "first-project"), filepath.Join(base, "second-project")
	for _, root := range []string{first, second} {
		if err := os.MkdirAll(filepath.Join(root, ".git", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	item.ProjectRouting, item.ProjectRoots, item.Run.LastRunID = true, []string{first}, "r1"
	sharedBefore, _ := os.ReadFile(remember.memory.TargetPath(item.AgentID))
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": "fixture project fact", "scope": "repository"}); err != nil || !strings.HasPrefix(result, "ok:") {
		t.Fatalf("one project=%q %v", result, err)
	}
	if data, err := os.ReadFile(remember.memory.Path(first)); err != nil || !strings.Contains(string(data), "fixture project fact") {
		t.Fatalf("project notes=%q %v", data, err)
	}
	if sharedAfter, _ := os.ReadFile(remember.memory.TargetPath(item.AgentID)); string(sharedAfter) != string(sharedBefore) {
		t.Fatalf("shared notes changed: before=%q after=%q", sharedBefore, sharedAfter)
	}
	item.ProjectRoots, item.Run.LastRunID = []string{first, second}, "r2"
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": "ambiguous fact", "scope": "repository"}); err != nil || !strings.Contains(result, first) || !strings.Contains(result, second) {
		t.Fatalf("ambiguous=%q %v", result, err)
	}
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": "chosen fact", "scope": "repository", "project": filepath.Base(second)}); err != nil || !strings.HasPrefix(result, "ok:") {
		t.Fatalf("chosen=%q %v", result, err)
	}
	if data, err := os.ReadFile(remember.memory.Path(second)); err != nil || !strings.Contains(string(data), "chosen fact") {
		t.Fatalf("chosen notes=%q %v", data, err)
	}
	item.ProjectRoots, item.Run.LastRunID = nil, "r3"
	if result, err := remember.Call(context.Background(), item, map[string]any{"note": "nowhere fact", "scope": "repository"}); err != nil || !strings.Contains(result, "no project is in scope") {
		t.Fatalf("no project=%q %v", result, err)
	}
}

func TestLegacyRepositoryNotesMigrateOnce32z(t *testing.T) {
	remember, recall, item, base := memoryTools(t)
	repo := filepath.Join(base, "repo")
	item.Workspace = filepath.Join(repo, "nested")
	legacy := filepath.Join(repo, ".agentb", "NOTES.md")
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	for path, body := range map[string]string{legacy: "- first legacy note\r\n- second legacy note\r\n", exclude: ".agentb/\r\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := recall.Call(context.Background(), item, map[string]any{"scope": "repository"})
	if err != nil || !strings.Contains(got, "first legacy note") || !strings.Contains(got, "second legacy note") {
		t.Fatalf("legacy recall=%q %v", got, err)
	}
	item.Run.LastRunID = "r1"
	if _, err := remember.Call(context.Background(), item, map[string]any{"scope": "repository", "note": "third new note"}); err != nil {
		t.Fatal(err)
	}
	if count, err := remember.memory.Count(repo); err != nil || count != 3 {
		t.Fatalf("adopted notes=%d %v", count, err)
	}
	if err := remember.memory.Clear(repo); err != nil {
		t.Fatal(err)
	}
	if count, err := remember.memory.Count(repo); err != nil || count != 0 {
		t.Fatalf("cleared notes were imported again=%d %v", count, err)
	}
	for path, want := range map[string]string{legacy: "- first legacy note\r\n- second legacy note\r\n", exclude: ".agentb/\r\n"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("repository file changed: %q %v", got, err)
		}
	}
}

func TestRememberHasNoPerRunWriteCount2vf(t *testing.T) {
	remember, _, item, _ := memoryTools(t)
	item.Run.LastRunID, item.Run.Turn, item.ToolsEnabled = "r30", 1, map[string]bool{"remember": true}
	registry := New(remember)
	for index := range 7 {
		if _, ok := registry.Call(context.Background(), item, "remember", map[string]any{"note": fmt.Sprintf("preference %d", index), "scope": "user"}); !ok {
			t.Fatalf("note %d refused", index+1)
		}
	}
}

func TestRememberTargetSeparatesWorkspaceAndAgentMemory(t *testing.T) {
	remember, recall, item, _ := memoryTools(t)
	if _, err := remember.Call(context.Background(), item, map[string]any{"note": "project fact", "scope": "repository"}); err != nil {
		t.Fatal(err)
	}
	if _, err := remember.Call(context.Background(), item, map[string]any{"note": "operator preference", "scope": "user"}); err != nil {
		t.Fatal(err)
	}
	value, err := recall.Call(context.Background(), item, nil)
	if err != nil || !strings.Contains(value, "Folder memory:\n") || !strings.Contains(value, "project fact") || !strings.Contains(value, "Agent memory:\n") || !strings.Contains(value, "operator preference") {
		t.Fatalf("recall=%q err=%v", value, err)
	}
	properties := remember.Schema()["properties"].(map[string]any)
	if properties["scope"] != nil || properties["destination"] == nil {
		t.Fatalf("memory destination schema: %v", properties)
	}
	if required := remember.Schema()["required"].([]string); len(required) != 1 || required[0] != "note" {
		t.Fatalf("required=%v", required)
	}
}

func TestRecallReadsRememberEntryAndRememberStillDetectsDuplicate(t *testing.T) {
	remember, recall, item, _ := memoryTools(t)
	ctx := context.Background()
	result, err := remember.Call(ctx, item, map[string]any{"note": "prefer focused tests first", "scope": "user"})
	if err != nil || !strings.HasPrefix(result, "ok: noted as user; active next session.; memory:") {
		t.Fatalf("remember.Call() = %q, %v", result, err)
	}
	result, err = recall.Call(ctx, item, nil)
	if err != nil || !strings.Contains(result, " prefer focused tests first") {
		t.Fatalf("recall.Call() = %q, %v", result, err)
	}
	result, err = remember.Call(ctx, item, map[string]any{"note": "prefer focused tests first", "scope": "user"})
	if err != nil || !strings.HasPrefix(result, "ok: already noted; memory:") {
		t.Fatalf("duplicate remember.Call() = %q, %v", result, err)
	}
}

func TestRememberUpdatesSharedLegacyFactFromPrivateAgent(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Agents = append(cfg.Agents, config.Agent{Name: "Reviewer", OwnerID: config.NewAgentOwnerID(), Private: true})
	manager := memory.New(root, func() config.Config { return cfg }, nil)
	write := func(path, sentence string) {
		t.Helper()
		if _, err := manager.WriteNote(path, memory.Write{Note: sentence, Scope: "user"}); err != nil {
			t.Fatal(err)
		}
	}
	write(manager.SharedPath(), "Gateway address was gateway-old.example.test")
	write(manager.AgentPath("reviewer"), "Reviewer gateway address is different.example.test")
	agent := &session.Session{ID: "private-chat", AgentID: "reviewer", OwnerID: cfg.Agents[1].OwnerID, Workspace: root, ToolsEnabled: map[string]bool{"recall": true, "remember": true}}
	recall := NewRecall(manager, nil)
	remember := NewRemember(manager, events.NewBus())
	registry := New(recall, remember)
	read := registry.CallDetailed(t.Context(), agent, "recall", map[string]any{"query": "Gateway address"})
	var result struct {
		Entries []recallEntry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(read.Content), &result); err != nil || !read.OK {
		t.Fatalf("registered recall: %+v, %v", read, err)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("recall returned %d entries", len(result.Entries))
	}
	reference, privateReference := "", ""
	for _, entry := range result.Entries {
		if entry.Store == "shared" {
			reference = entry.Reference
		} else if entry.Store == "private" {
			privateReference = entry.Reference
		}
	}
	if reference == "" {
		t.Fatal("the shared result has no reference")
	}
	update := map[string]any{"note": "Use gateway-new.example.test", "scope": "user", "reference": reference, "subject": "Gateway", "fact": "Address"}
	for _, want := range []string{"ok: updated the existing user fact", "ok: the fact already has that value"} {
		outcome := registry.CallDetailed(t.Context(), agent, "remember", update)
		if !outcome.OK || !strings.HasPrefix(outcome.Content, want+"; memory:") {
			t.Fatalf("registered update: %+v, want %s", outcome, want)
		}
	}
	other := &session.Session{ID: "other-chat", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, Workspace: root, ToolsEnabled: map[string]bool{"recall": true, "remember": true}}
	if privateReference == "" || registry.CallDetailed(t.Context(), other, "remember", map[string]any{"scope": "user", "note": "cross-profile write", "reference": privateReference}).OK {
		t.Fatal("a shared agent can write to the private store")
	}
	recall = NewRecall(memory.New(root, func() config.Config { return cfg }, nil), nil)
	plain, err := recall.Call(context.Background(), other, nil)
	if err != nil || !strings.Contains(plain, "gateway-new.example.test") || strings.Contains(plain, "gateway-old.example.test") || strings.Contains(plain, "different.example.test") {
		t.Fatalf("other agent recall: %q, %v", plain, err)
	}
	history, err := recall.Call(context.Background(), other, map[string]any{"history": reference})
	if err != nil || strings.Count(history, "gateway-old.example.test") != 1 {
		t.Fatalf("history: %s, %v", history, err)
	}
	private, err := manager.ReadAgent("reviewer")
	if err != nil || !strings.Contains(private, "different.example.test") || strings.Contains(private, "gateway-new.example.test") {
		t.Fatalf("private store: %s, %v", private, err)
	}
	if _, err := manager.RemoveFact(other.AgentID, root, reference); err != nil {
		t.Fatal(err)
	}
	if _, err := remember.Call(context.Background(), agent, update); !errors.Is(err, memory.ErrNoteNotFound) {
		t.Fatalf("deleted reference reused: %v", err)
	}
}

func TestRememberRejectsAnAmbiguousRecalledReference(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	manager := memory.New(root, func() config.Config { return cfg }, nil)
	if _, err := manager.WriteNote(manager.SharedPath(), memory.Write{Note: "Fixture fact", Scope: "user"}); err != nil {
		t.Fatal(err)
	}
	chat := &session.Session{ID: "fixture", AgentID: "agent_b", OwnerID: cfg.Agents[0].OwnerID, ToolsEnabled: map[string]bool{"remember": true}}
	facts, err := manager.Facts(chat.AgentID, "", false)
	if err != nil || len(facts) != 1 || facts[0].Reference == "" {
		t.Fatalf("fixture fact: %v, %v", facts, err)
	}
	original, err := os.ReadFile(manager.SharedPath())
	if err != nil {
		t.Fatal(err)
	}
	duplicate := append(append([]byte(nil), original...), original...)
	if err := os.WriteFile(manager.SharedPath(), duplicate, 0o600); err != nil {
		t.Fatal(err)
	}
	registry := New(NewRemember(manager, events.NewBus()))
	result := registry.CallDetailed(t.Context(), chat, "remember", map[string]any{"scope": "user", "note": "Changed fact", "reference": facts[0].Reference})
	if result.OK || !strings.Contains(result.Content, "ambiguous") {
		t.Fatalf("duplicate reference accepted: %+v", result)
	}
	after, err := os.ReadFile(manager.SharedPath())
	if err != nil || string(after) != string(duplicate) {
		t.Fatalf("ambiguous update wrote to the store: %v", err)
	}
}

func TestRememberReportsTrimAndRecallReturnsNewestFirst2vi(t *testing.T) {
	remember, recall, item, _ := memoryTools(t)
	remember.cfg = func() config.Config {
		cfg := config.Defaults(item.Workspace)
		cfg.Memory.MaxTokens = 40
		return cfg
	}
	ctx := context.Background()
	first := strings.Repeat("first durable fact ", 6)
	second := strings.Repeat("newest durable fact ", 3)
	if _, err := remember.Call(ctx, item, map[string]any{"note": first, "scope": "user"}); err != nil {
		t.Fatal(err)
	}
	result, err := remember.Call(ctx, item, map[string]any{"note": second, "scope": "user"})
	if err != nil || !strings.Contains(result, "Moved to records:") {
		t.Fatalf("remember=%q err=%v", result, err)
	}
	recalled, err := recall.Call(ctx, item, nil)
	if err != nil || strings.Contains(recalled, strings.TrimSpace(first)) || !strings.Contains(recalled, strings.TrimSpace(second)) {
		t.Fatalf("recall=%q err=%v", recalled, err)
	}

	remember.cfg = func() config.Config {
		cfg := config.Defaults(item.Workspace)
		cfg.Memory.MaxTokens = 1000
		return cfg
	}
	third := "third and newest"
	if _, err := remember.Call(ctx, item, map[string]any{"note": third, "scope": "user"}); err != nil {
		t.Fatal(err)
	}
	recalled, err = recall.Call(ctx, item, nil)
	if err != nil || strings.Index(recalled, third) > strings.Index(recalled, second) {
		t.Fatalf("recall is not newest first: %q err=%v", recalled, err)
	}
}

func TestRememberSavesAndRecallsRepositoryGateNote2ve(t *testing.T) {
	remember, recall, item, _ := memoryTools(t)
	note := "The repository CI gate says do not bypass tools/check-release.mjs."
	result, err := remember.Call(context.Background(), item, map[string]any{"note": note, "scope": "repository"})
	if err != nil || !strings.HasPrefix(result, "ok: noted as repository; active next session.; memory:") {
		t.Fatalf("remember=%q err=%v", result, err)
	}
	if recalled, err := recall.Call(context.Background(), item, nil); err != nil || !strings.Contains(recalled, note) {
		t.Fatalf("recall=%q err=%v", recalled, err)
	}
}

func TestRecallEmptyStoreIgnoresModelSuppliedPath(t *testing.T) {
	_, recall, item, baseDir := memoryTools(t)
	outside := filepath.Join(baseDir, "outside.md")
	if err := os.WriteFile(outside, []byte("outside secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := recall.Call(context.Background(), item, map[string]any{"path": outside})
	if err != nil || result != "No saved notes for this folder." {
		t.Fatalf("recall.Call() = %q, %v", result, err)
	}
	if strings.Contains(result, "outside secret") {
		t.Fatal("recall read model-supplied path")
	}
}

func TestRecallSchemaExposesNoPath(t *testing.T) {
	_, recall, _, _ := memoryTools(t)
	properties, ok := recall.Schema()["properties"].(map[string]any)
	_, path := properties["path"]
	id, typed := properties["id"].(map[string]any)
	if !ok || path || len(properties) != 7 || !typed || id["type"] != "string" || properties["archive"] == nil || properties["name"] == nil || properties["query"] == nil || properties["offset"] == nil || properties["limit"] == nil || properties["history"] == nil {
		t.Fatalf("recall properties = %#v, want id, name, query, offset, limit, archive and history only", recall.Schema()["properties"])
	}
}

func TestRememberToolsBlockByteDelta(t *testing.T) {
	legacy := map[string]any{"type": "function", "function": map[string]any{
		"name": "remember", "description": "Save note as durable workspace memory for future sessions. Call recall first to avoid duplicates; unlike recall, remember writes.",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{"note": map[string]any{"type": "string"}}, "required": []string{"note"}},
	}}
	current := map[string]any{"type": "function", "function": map[string]any{
		"name": "remember", "description": (&Remember{}).Description(), "parameters": (&Remember{}).Schema(),
	}}
	before, err := json.Marshal([]any{legacy})
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal([]any{current})
	if err != nil {
		t.Fatal(err)
	}
	// Item 2kt: the description states the durable/transient boundary before a
	// call and names the cost of falling through to the agent layer. Item 2jf
	// rewrote it to carry scope and replaces. 2vf removed the per-run cap and its
	// schema wording. The pin is why that move has to be deliberate. 2tt adds
	// project selection and 2tu documents distinctive fragment replacement. 35h
	// adds removal by reference and says a plain note needs no subject or fact key.
	// Item 36s removes the description sentences its fact and reference arguments already say: 839.
	// Item 35v describes note, project and replaces and removes repeated usage guidance.
	// Item 37b adds the verified project evidence selector.
	// Item 3ak describes which facts belong in shared memory and what an agent keeps for itself.
	// Block 744 adds the optional user-requested origin bit.
	const wantDelta = 1468
	if delta := len(after) - len(before); delta != wantDelta {
		t.Fatalf("remember tools-block byte delta=%d, want %d", delta, wantDelta)
	}
	t.Logf("remember tools-block byte delta: +%d (%d to %d)", wantDelta, len(before), len(after))
}

// (b): the scope decides the layer, and an unscoped note is refused rather than
// routed by a default. A default is how the folder layer filled up with facts
// about the operator.
func TestScopeDecidesTheLayerAndIsRequired2jf(t *testing.T) {
	remember, _, item, _ := memoryTools(t)
	ctx := context.Background()
	if result, _ := remember.Call(ctx, item, map[string]any{"note": "unscoped"}); !strings.Contains(result, "stored record") {
		t.Errorf("an unscoped note was accepted: %q", result)
	}
	if result, _ := remember.Call(ctx, item, map[string]any{"note": "bad scope", "scope": "folder"}); !strings.Contains(result, "not one of user, repository or environment") {
		t.Errorf("the old vocabulary was accepted: %q", result)
	}
	// user and environment follow the agent; repository follows the folder.
	for scope, layer := range map[string]string{"user": "agent", "environment": "agent", "repository": "folder"} {
		if got := layerFor(scope); got != layer {
			t.Errorf("scope %q routes to %q, want %q", scope, got, layer)
		}
	}
}
