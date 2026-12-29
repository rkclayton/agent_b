package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"harness/internal/chatstore"
	"harness/internal/session"
)

func TestPhoneWorkspaceMoves757(t *testing.T) {
	s, reg, w, _, _, _ := consoleServer(t)
	defer w.Close()
	s.phone.Access.SetPeer("fixture")
	root := t.TempDir()
	dir := filepath.Join(root, "Desk")
	data, err := os.ReadFile(filepath.Join("..", "appmessage", "testdata", "chat-folders-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Workspaces []struct {
			Request struct {
				V               int
				Kind, ID, Route string
				Body            map[string]any
			}
			Status int
			Error  string
		}
	}
	if err := json.Unmarshal(data, &suite); err != nil || len(suite.Workspaces) == 0 {
		t.Fatal(err)
	}
	var chat *session.Session
	var source string
	for _, tc := range suite.Workspaces {
		r := tc.Request
		for k, v := range r.Body {
			switch v {
			case "$root":
				r.Body[k] = root
			case "$missing":
				r.Body[k] = filepath.Join(root, "Missing")
			case "$chat":
				r.Body[k] = chat.ID
			}
		}
		peer := "fixture"
		if r.ID == "bad-scope" {
			peer = "other"
		}
		var before string
		if chat != nil {
			before, _ = chat.WorkspaceLocation()
		}
		if r.ID == "preview" {
			source = filepath.Join(before, "demo.txt")
			if err := os.WriteFile(source, []byte("example"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "demo.txt"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var idle session.Snapshot
		if r.ID == "busy" {
			idle = chat.Snapshot()
			run := idle.Run
			run.Status = "running"
			chat.SetRun(run)
		}
		req, _ := json.Marshal(map[string]any{"v": 1, "id": r.ID, "kind": r.Kind, "route": r.Route, "body": r.Body})
		var response struct {
			Status int
			Body   map[string]any
		}
		err := json.Unmarshal(s.DispatchAppMessage(peer, req), &response)
		if r.ID == "busy" {
			chat.SetRun(idle.Run)
		}
		problem, _ := response.Body["error"].(string)
		if err != nil || response.Status != tc.Status || problem != tc.Error {
			t.Fatalf("%s: %+v %v", r.ID, response, err)
		}
		if tc.Status >= 400 && chat != nil {
			if after, _ := chat.WorkspaceLocation(); before != after {
				t.Fatalf("%s changed workspace", r.ID)
			}
		}
		switch r.ID {
		case "in-heading":
			chat, _ = reg.Get(response.Body["session"].(map[string]any)["id"].(string))
			if path, scratch := chat.WorkspaceLocation(); scratch || path != dir {
				t.Fatal(path)
			}
		case "preview":
			if response.Body["count"] != float64(1) || response.Body["bytes"] != float64(7) {
				t.Fatal(response)
			}
			if _, err := os.Stat(source); err != nil {
				t.Fatal(err)
			}
		case "confirmed":
			if _, err := os.Stat(source); !os.IsNotExist(err) {
				t.Fatal("source remains", err)
			}
			original, err := os.ReadFile(filepath.Join(dir, "demo.txt"))
			if err != nil || string(original) != "original" {
				t.Fatal("overwritten", err)
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 2 {
				t.Fatal(files, err)
			}
			_, tree, err := s.chats.Tree()
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(tree)
			var desktop struct {
				Chats []struct {
					ID  string
					Key string `json:"workspace_key"`
				}
			}
			if err := json.Unmarshal(encoded, &desktop); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range desktop.Chats {
				if row.ID == chat.ID && row.Key == chatstore.WorkspaceKey(dir) {
					found = true
				}
			}
			if !found {
				t.Fatalf("desktop placement: %+v", desktop)
			}
		case "remove":
			if path, scratch := chat.WorkspaceLocation(); scratch || path != dir {
				t.Fatal("removed binding")
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatal(err)
			}
		}
	}
}
