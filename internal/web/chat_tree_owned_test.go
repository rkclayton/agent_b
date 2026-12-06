package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"harness/internal/chatstore"
	"harness/internal/session"
)

// Item 34h: saved tool results live in the chat store, and none of their
// folders is a sidebar group, View all row or picker entry; every folder a
// person made still is, and no file is touched.
func TestChatTreeLeavesOutAppOwnedStorage34h(t *testing.T) {
	if chatstore.SavedToolResultsFolder != session.SavedToolResultDir {
		t.Fatalf("chat list and sessions disagree on the saved-results folder: %q %q", chatstore.SavedToolResultsFolder, session.SavedToolResultDir)
	}
	server, registry, writers, _, _, root := consoleServer(t)
	defer writers.Close()
	chat, err := registry.Create("one", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(writers.ChatDir(), chatstore.ToolResultsFolder, chat.ID); writers.ToolResultDirectory(chat.ID) != want {
		t.Fatalf("saved results moved: %q, chat list expects %q", writers.ToolResultDirectory(chat.ID), want)
	}
	for _, name := range []string{"Work", "Projects", "Projects/tool-results"} {
		parent, leaf := filepath.Split(name)
		body := `{"action":"add","name":"` + leaf + `"}`
		if parent != "" {
			body = `{"action":"add","parent":"` + filepath.ToSlash(filepath.Clean(parent)) + `","name":"` + leaf + `"}`
		}
		if response := postConsole(t, server, "/api/chats/tree", body); response.Code != 200 {
			t.Fatalf("add %s: %d %s", name, response.Code, response.Body.String())
		}
	}
	chats := filepath.Join(root, "chats")
	saved := filepath.Join(chats, chatstore.ToolResultsFolder, chat.ID, "call-1.txt")
	for _, dir := range []string{filepath.Dir(saved), filepath.Join(chats, "Work", chatstore.SavedToolResultsFolder, "v2")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(saved, []byte("stand-in result"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	server.chatTree(response, httptest.NewRequest(http.MethodGet, "/api/chats/tree", nil))
	var tree struct {
		Folders []string `json:"folders"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &tree); err != nil {
		t.Fatal(err)
	}
	for _, folder := range tree.Folders {
		if chatstore.AppOwnedFolder(folder) {
			t.Fatalf("app-owned storage listed as a chat folder: %v", tree.Folders)
		}
	}
	for _, folder := range []string{"Work", "Projects", "Projects/tool-results"} {
		if !slices.Contains(tree.Folders, folder) {
			t.Fatalf("person's folder %q missing: %v", folder, tree.Folders)
		}
	}
	if content, err := os.ReadFile(saved); err != nil || string(content) != "stand-in result" {
		t.Fatalf("saved result changed: %q %v", content, err)
	}
}
