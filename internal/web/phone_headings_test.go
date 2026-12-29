package web

import (
	"context"
	"encoding/json"
	"fmt"
	"harness/internal/chats"
	"harness/internal/events"
	"harness/internal/testdrive"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPhoneWorkspaceHeadings757(t *testing.T) {
	s, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	s.bus.SetSink(nil)
	s.bus.SetDurableSink(writers.WriteRecord, s.projector.Apply, s.projector.MarkStale)
	// Windows runners can spell TEMP using an 8.3 alias or different
	// casing. Create the fixture under the actual desktop directory.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Alpha", "Beta", ""} {
		path := ""
		if name != "" {
			path = filepath.Join(root, name)
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.chats.Create(t.Context(), chats.CreateInput{Label: "Fixture " + name, Folder: path}, false); err != nil {
			t.Fatal(err)
		}
	}
	d := &recordingDevice{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.streamUnitsToDevice(ctx, d) }()
	defer func() { cancel(); <-done }()
	d.waitFor(t, "two working folders", func(unit map[string]any) bool {
		e, _ := unit["data"].(map[string]any)
		if e["type"] != events.ChatListSnapshot {
			return false
		}
		data, _ := e["data"].(map[string]any)
		folders, _ := data["folders"].([]any)
		paths, _ := data["folder_paths"].(map[string]any)
		if paths["Alpha"] != filepath.Join(root, "Alpha") || paths["Beta"] != filepath.Join(root, "Beta") {
			t.Errorf("missing paths: %v", paths)
		}
		if len(folders) != 2 {
			t.Errorf("folders: %v", folders)
		}
		return true
	})
	for _, folder := range []string{"Alpha", "Beta", ""} {
		d.waitFor(t, "chat in "+folder, func(unit map[string]any) bool {
			row, _ := unit["data"].(map[string]any)
			return unit["kind"] == "snapshot" && row["folder"] == folder
		})
	}
}

func TestBrowseOtherDrive757(t *testing.T) {
	root := testdrive.Subst(t, t.TempDir())
	s, reg, w, _, _, _ := consoleServer(t)
	defer w.Close()
	s.phone.Access.SetPeer("fixture")
	call := func(route string, body any, status int) map[string]any {
		t.Helper()
		req, _ := json.Marshal(map[string]any{"v": 1, "kind": "request", "route": route, "id": route, "body": body})
		var res struct {
			Status int
			Body   map[string]any
		}
		if err := json.Unmarshal(s.DispatchAppMessage("fixture", req), &res); err != nil || res.Status != status {
			t.Fatalf("%s: %+v %v", route, res, err)
		}
		return res.Body
	}
	dir := filepath.Join(root, "Project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	list := call("chat.folder.browse", map[string]string{"path": root}, 200)
	if list["folders"].([]any)[0].(map[string]any)["path"] != dir {
		t.Fatal(list)
	}
	added := call("chat.folder.add", map[string]string{"path": dir}, 200)
	result := call("chat.create", map[string]any{"folder": added["folder"]}, 201)
	item, ok := reg.Get(result["session"].(map[string]any)["id"].(string))
	if !ok {
		t.Fatal("missing chat")
	}
	path, scratch := item.WorkspaceLocation()
	a, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(dir)
	if err != nil || scratch || !os.SameFile(a, b) {
		t.Fatalf("wrong workspace %q", path)
	}
	if err := os.WriteFile(filepath.Join(path, "sample.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sample.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestPhoneFolderPagingAndDuplicateNames757(t *testing.T) {
	s, _, w, _, _, _ := consoleServer(t)
	defer w.Close()
	root := t.TempDir()
	for i := 0; i < 205; i++ {
		dir := filepath.Join(root, fmt.Sprintf("folder%03d", i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if _, _, err := s.chats.PhoneHeading("", dir, "Project", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	catalog, err := s.chats.PhoneCatalog()
	if err != nil || len(catalog.Paths) != 2 || catalog.Paths["Project · folder000"] == "" || catalog.Paths["Project · folder001"] == "" {
		t.Fatal(catalog, err)
	}
	cursor := ""
	seen := map[string]bool{}
	started := time.Now()
	for i, want := range []int{100, 100, 5} {
		out := s.browsePhoneFolders(root, cursor)
		data := out.body.(map[string]any)
		rows := data["folders"].([]map[string]string)
		if out.status != 200 || len(rows) != want {
			t.Fatalf("page %d got %d", i, len(rows))
		}
		for _, row := range rows {
			seen[row["path"]] = true
		}
		cursor, _ = data["next"].(string)
	}
	if cursor != "" || len(seen) != 205 {
		t.Fatalf("cursor %q entries %d", cursor, len(seen))
	}
	t.Logf("205 directories, 100/100/5, %v", time.Since(started))
}
