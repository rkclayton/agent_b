package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"harness/internal/chatstore"
)

func TestChatWorkspaceMove736(t *testing.T) {
	server, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	project, other := filepath.Join(t.TempDir(), "Default"), t.TempDir()
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{project, other} {
		if _, err := registry.Create("project", "coder", path); err != nil {
			t.Fatal(err)
		}
	}
	chat, err := registry.Create("draft", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := chat.WorkspaceLocation()
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path, want string) {
		t.Helper()
		contents, err := os.ReadFile(path)
		if err != nil || string(contents) != want {
			t.Fatalf("%s: got %q, %v; want %q", path, contents, err, want)
		}
	}
	type reply struct {
		Token, Issue string
		From, To     string
		FromDefault  bool `json:"from_default"`
		ToDefault    bool `json:"to_default"`
		Count        int
		Bytes        int64
		Renames      []struct{ From, To string }
	}
	request := func(action, id, folder, token string) reply {
		t.Helper()
		body, err := json.Marshal(map[string]string{"action": action, "id": id, "workspace": chatstore.WorkspaceKey(folder), "token": token})
		if err != nil {
			t.Fatal(err)
		}
		if folder == "" {
			body, _ = json.Marshal(map[string]string{"action": action, "id": id, "token": token})
		}
		response := postConsole(t, server, "/api/chats/tree", string(body))
		var result reply
		if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != 200 || err != nil {
			t.Fatalf("%s: %d %s", action, response.Code, response.Body.String())
		}
		return result
	}
	write(filepath.Join(home, "draft.txt"), "draft")
	write(filepath.Join(project, "draft.txt"), "existing")
	if !chat.BeginSubmission() {
		t.Fatal("could not reserve the chat")
	}
	busy := request("workspace-move-preview", chat.ID, project, "")
	chat.EndSubmission()
	if busy.Issue == "" || busy.Token != "" {
		t.Fatalf("busy preview: %+v", busy)
	}
	preview := request("workspace-move-preview", chat.ID, project, "")
	if preview.Token == "" || preview.Count != 1 || preview.Bytes != 5 || len(preview.Renames) != 1 || preview.Renames[0].To != "draft (2).txt" {
		t.Fatalf("preview: %+v", preview)
	}
	if preview.From != "Default" || !preview.FromDefault || preview.To != project || preview.ToDefault {
		t.Fatalf("Default collision in preview: %+v", preview)
	}
	read(filepath.Join(home, "draft.txt"), "draft")
	read(filepath.Join(project, "draft.txt"), "existing")
	for _, folder := range []string{project, other, ""} {
		preview = request("workspace-move-preview", chat.ID, folder, "")
		if folder != project && preview.Count != 0 {
			t.Fatalf("project files included: %+v", preview)
		}
		if preview.FromDefault != (folder == project) || preview.ToDefault != (folder == "") {
			t.Fatalf("folder kinds in preview: %+v", preview)
		}
		if response := request("workspace-move", chat.ID, folder, preview.Token); response.Issue != "" {
			t.Fatalf("move %q: %+v", folder, response)
		}
		got, scratch := chat.WorkspaceLocation()
		want := folder
		if folder == "" {
			want = home
		}
		if got != want || scratch != (folder == "") {
			t.Fatalf("workspace = %q, scratch %t; want %q", got, scratch, want)
		}
		read(filepath.Join(project, "draft (2).txt"), "draft")
		read(filepath.Join(project, "draft.txt"), "existing")
	}
	if _, err := os.Stat(filepath.Join(home, "draft.txt")); !os.IsNotExist(err) {
		t.Fatalf("original file still in chat home: %v", err)
	}
}
