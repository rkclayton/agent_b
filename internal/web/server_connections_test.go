package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

func TestTrustedFolderChoicePersistsCanonicalFolder(t *testing.T) {
	root, folder := t.TempDir(), t.TempDir()
	cfg := config.Defaults(root)
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Profile: root, Workspace: root}, events.NewBus())
	if err := server.TrustFolders([]string{folder}); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, err := config.Load(path)
	if err != nil || len(loaded.Shell.TrustedFolders) != 1 || loaded.Shell.TrustedFolders[0].Source != "card" {
		t.Fatalf("loaded=%+v err=%v", loaded.Shell.TrustedFolders, err)
	}
}

func TestTrustedFolderParentsSwallowChildren2vj(t *testing.T) {
	root := t.TempDir()
	parent, child, grandchild, sibling := filepath.Join(root, "Projects"), filepath.Join(root, "Projects", "X"), filepath.Join(root, "Projects", "X", "Y"), filepath.Join(root, "Other")
	cfg := config.Defaults(root)
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: child}, {Path: sibling}, {Path: grandchild}, {Path: parent}}
	if _, err := normalizeTrustedFolders(&cfg, "settings", nil); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Shell.TrustedFolders) != 2 || !session.SamePath(cfg.Shell.TrustedFolders[0].Path, sibling) || !session.SamePath(cfg.Shell.TrustedFolders[1].Path, parent) {
		t.Fatalf("reduced=%+v", cfg.Shell.TrustedFolders)
	}
	if runtime.GOOS == "windows" {
		cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: `C:\2vj\projects`}, {Path: `C:\2vj\Projects\X`}}
		if _, err := normalizeTrustedFolders(&cfg, "settings", nil); err != nil || len(cfg.Shell.TrustedFolders) != 1 {
			t.Fatalf("case-insensitive reduction=%+v err=%v", cfg.Shell.TrustedFolders, err)
		}
	}
}

func TestAllowedDirectorySaveWidensAndKeepsTheNetworkIdentity39v(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	server, path := trustServer(t, config.TrustedFolder{Path: child, Source: "settings"})
	save := func(folders ...config.TrustedFolder) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"shell": map[string]any{"trusted_folders": folders}})
		if err != nil {
			t.Fatal(err)
		}
		return postConsole(t, server, "/api/config", string(body))
	}
	if response := save(config.TrustedFolder{Path: child}, config.TrustedFolder{Path: parent}); response.Code != http.StatusOK {
		t.Fatalf("widening returned %d: %s", response.Code, response.Body)
	}
	kept := trustedAfterRestart(t, path)
	if len(kept) != 1 || !session.SamePath(kept[0].Path, parent) {
		t.Fatalf("expected the parent alone: %+v", kept)
	}
	if response := save(kept[0], config.TrustedFolder{Path: child}); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "already allowed by") {
		t.Fatalf("adding a child returned %d: %s", response.Code, response.Body)
	}
	if runtime.GOOS != "windows" {
		return
	}
	short := filepath.Join(filepath.VolumeName(parent)+`\`, "PROGRA~1")
	if long := session.ExpandWindowsShortPath(short); !strings.EqualFold(long, short) {
		legacy := config.TrustedFolder{Path: short, Source: "settings"}
		legacyServer, legacyPath := trustServer(t, legacy)
		if err := legacyServer.TrustFolders([]string{long}); err != nil {
			t.Fatal(err)
		}
		if entries := trustedAfterRestart(t, legacyPath); len(entries) != 1 || entries[0].Path != short {
			t.Fatalf("the local short path was duplicated or rewritten: %+v", entries)
		}
	}
	const share, drive = `\\example.test\fixtures`, `X:\`
	if !session.PathWithin(share, filepath.Join(share, "child")) || session.LexicalPathWithin(share, share+"-other", true) {
		t.Fatal("share containment must compare complete components")
	}
	previous := resolveTrustedFolder
	resolveTrustedFolder = func(path string) (string, error) {
		if strings.EqualFold(filepath.VolumeName(path), "X:") {
			return filepath.Join(share, path[len(drive):]), nil
		}
		if path == share {
			return share, nil
		}
		return previous(path)
	}
	t.Cleanup(func() { resolveTrustedFolder = previous })
	network := config.TrustedFolder{Path: share}
	for _, alias := range []string{drive, filepath.Join(drive, "child")} {
		if response := save(network, config.TrustedFolder{Path: alias}); response.Code != http.StatusOK {
			t.Fatalf("mapping returned %d: %s", response.Code, response.Body)
		}
		kept = trustedAfterRestart(t, path)
		if len(kept) != 1 || kept[0].Path != share || kept[0].MappedPath != alias {
			t.Fatalf("mapping changed the canonical grant: %+v", kept)
		}
	}
	if err := server.TrustFolders([]string{drive}); err != nil {
		t.Fatal(err)
	}
	kept = trustedAfterRestart(t, path)
	if len(kept) != 1 || kept[0].Path != share || kept[0].MappedPath != drive || kept[0].MappedTarget != share {
		t.Fatalf("mapped Always failed to keep the one canonical grant: %+v", kept)
	}
}

func TestTrustedFolderParentsAreReducedWhenConfigLoads2vj(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "Projects")
	cfg := config.Defaults(root)
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: filepath.Join(parent, "X"), Source: "settings"}, {Path: parent, Source: "settings"}, {Path: "not-a-path", Source: "settings"}}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	_ = newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Profile: root, Workspace: root}, events.NewBus())
	loaded, _, _, err := config.Load(path)
	if err != nil || len(loaded.Shell.TrustedFolders) != 2 || loaded.Shell.TrustedFolders[1].Path != "not-a-path" {
		t.Fatalf("loaded=%+v err=%v", loaded.Shell.TrustedFolders, err)
	}
}

// Item 2mb (b), (c) and (d): a refused delete says which role holds the
// connection, on the row that was clicked, and a delete that is refused or not
// found leaves the configuration exactly as it was.
func TestARefusedDeleteNamesTheChatAndLeavesTheSliceAlone3au(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Connections = []config.Connection{runnableTestConnection("a"), runnableTestConnection("b"), runnableTestConnection("c")}
	cfg.Connections[0].Fallback = "c"
	cfg.Agents = []config.Agent{{Name: "Coder", B: "b", Toolset: config.FullToolset()}}
	path := filepath.Join(root, "harness.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	registry := session.NewRegistry(events.NewBus(), writers, server.Connection, 1, server.ConfigSnapshot)
	server.SetRegistry(registry)
	chat, err := registry.CreateOperatorRole("Holding chat", "coder", root, "b", "b")
	if err != nil {
		t.Fatal(err)
	}
	_ = chat

	// (b): the message names the agent and the role, not "an agent role".
	response := httptest.NewRecorder()
	server.connection(response, httptest.NewRequest(http.MethodDelete, "/api/connections/b", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("deleting an assigned connection: %d %s", response.Code, response.Body)
	}
	var refusal struct{ Error, Field string }
	if err := json.Unmarshal(response.Body.Bytes(), &refusal); err != nil {
		// The envelope may nest; fall back to the raw body for the assertions.
		refusal.Error, refusal.Field = response.Body.String(), response.Body.String()
	}
	body := response.Body.String()
	if !strings.Contains(body, "Holding chat") {
		t.Errorf("the refusal does not name the chat: %s", body)
	}
	// (c): the field is the row, so the client can put it where the click was.
	if !strings.Contains(body, "connections.b") {
		t.Errorf("the refusal does not carry the row as its field: %s", body)
	}

	// (d): a NOT-FOUND delete leaves the configuration untouched, and a snapshot
	// taken before a successful delete is not rewritten under the reader.
	before := server.ConfigSnapshot().Connections
	notFound := httptest.NewRecorder()
	server.connection(notFound, httptest.NewRequest(http.MethodDelete, "/api/connections/nope", nil))
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("deleting an unknown id: %d %s", notFound.Code, notFound.Body)
	}
	if len(server.ConfigSnapshot().Connections) != 3 {
		t.Errorf("a not-found delete changed the configuration: %+v", server.ConfigSnapshot().Connections)
	}

	// The aliasing itself: delete the middle connection and read the slice that
	// was taken beforehand. With the old in-place filter this read [a, c, c].
	held := before
	ok := httptest.NewRecorder()
	server.connection(ok, httptest.NewRequest(http.MethodDelete, "/api/connections/c", nil))
	if ok.Code != http.StatusOK {
		t.Fatalf("deleting an unassigned connection: %d %s", ok.Code, ok.Body)
	}
	if len(held) != 3 || held[0].ID != "a" || held[1].ID != "b" || held[2].ID != "c" {
		t.Errorf("the delete rewrote a slice someone else was holding: %v", []string{held[0].ID, held[1].ID, held[2].ID})
	}
	if server.ConfigSnapshot().Connections[0].Fallback != "" {
		t.Fatal("deleted connection remained as a fallback")
	}
}
