package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
	"harness/internal/delivery"
	"harness/internal/testdelivery"
)

func TestFinishedListAndTransfer(t *testing.T) {
	s, registry, writers, _, cfg, root := consoleServer(t)
	defer writers.Close()
	exchange := filepath.Join(root, "exchange")
	cfg.Deliver.ExchangeFolder = exchange
	cfg.Deliver.Mode = config.DeliverModeBoth
	m := delivery.New(nil, testdelivery.Guard(t, s.ConfigSnapshot))
	other := filepath.Join(root, "Other")
	var dirs []string
	for i := 0; i < 3; i++ {
		c, err := registry.Create(fmt.Sprint("chat", i), cfg.DefaultAgentID(), "")
		if err != nil {
			t.Fatal(err)
		}
		c.Scratch = i != 2
		if i == 2 {
			c.Workspace = other
		}
		if err = os.MkdirAll(c.Workspace, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(c.Workspace, "note.txt"), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		res := m.Deliver(c, "r", []delivery.Source{{Path: "note.txt"}})
		if len(res.Items) != 1 || res.Items[0].Status != "copied" {
			t.Fatal(res)
		}
		file := res.Items[0].DeliveredPath
		dirs = append(dirs, filepath.Dir(file))
		stamp := time.Date(2027, 1, 1, 11+i, 0, 0, 0, time.UTC)
		if err = os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	caps := dispatch(t, s, `{"v":1,"kind":"request","id":"caps","route":"chat.open","body":{"session_id":"","accepts":["files.list/1"]}}`)
	if caps.Status != 200 || !bytes.Contains(caps.Body, []byte("files.list/1")) {
		t.Fatalf("caps %s", caps.Body)
	}
	v, err := os.ReadFile("../appmessage/testdata/finished-files.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct{ List, Get, Chunk, Item json.RawMessage }
	if err = json.Unmarshal(v, &vector); err != nil {
		t.Fatal(err)
	}
	answer := dispatch(t, s, string(vector.List))
	var p filePage
	if answer.Status != 200 || json.Unmarshal(answer.Body, &p) != nil || p.Total != 2 || p.Items[0].Label != "chat1" || bytes.Contains(answer.Body, []byte("exchange")) {
		t.Fatalf("list %s", answer.Body)
	}
	var want listedItem
	if err = json.Unmarshal(vector.Item, &want); err != nil {
		t.Fatal(err)
	}
	want.ID, want.Chat, want.Label = p.Items[0].ID, p.Items[0].Chat, p.Items[0].Label
	if want != p.Items[0] {
		t.Fatalf("want %+v got %+v", want, p.Items[0])
	}
	if _, err = s.listedFile("other", exchange, want.ID); err == nil {
		t.Fatal("accepted other phone")
	}
	seq := 0
	get := func(id string) appResponseUnit {
		seq++
		request := bytes.Replace(vector.Get, []byte("download"), fmt.Appendf(nil, "download%d", seq), 1)
		return dispatch(t, s, string(bytes.Replace(request, []byte("opaque"), []byte(id), 1)))
	}
	chunk := get(want.ID)
	var a, b map[string]any
	if chunk.Status != 200 || json.Unmarshal(chunk.Body, &a) != nil || json.Unmarshal(vector.Chunk, &b) != nil || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("chunk %s", chunk.Body)
	}
	if get("../note.txt").Status != 404 {
		t.Fatal("accepted path")
	}
	check := func(folder string, total int, name string) {
		t.Helper()
		p, _, err := s.finishedPage(exchange, "", folder, 0, "")
		if err != nil || p.Total != total || p.Items[0].Name != name {
			t.Fatalf("%v %+v", err, p)
		}
	}
	check(chatstore.WorkspaceKey(other), 1, "note.txt")
	if err = os.Remove(filepath.Join(dirs[1], "note.txt")); err != nil {
		t.Fatal(err)
	}
	if get(want.ID).Status != 404 {
		t.Fatal("served removed file")
	}
	if err = os.WriteFile(filepath.Join(dirs[0], "another.csv"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	if err = os.Chtimes(filepath.Join(dirs[0], "another.csv"), future, future); err != nil {
		t.Fatal(err)
	}
	check("default", 2, "another.csv")
	var picture bytes.Buffer
	if err = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 101; i++ {
		if err = os.WriteFile(filepath.Join(dirs[0], fmt.Sprintf("sample-%d.png", i)), picture.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	page, _, err := s.finishedPage(exchange, "device-1", "default", 0, "")
	if err != nil || len(page.Items) != 100 || page.Next == nil || *page.Next != 1 {
		t.Fatal("first page", err)
	}
	page, _, err = s.finishedPage(exchange, "device-1", "default", 1, "")
	if err != nil || len(page.Items) != 3 || page.Next != nil {
		t.Fatal("last page", err)
	}
	page, _, err = s.finishedPage(exchange, "", "default", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for _, f := range page.Items {
		if filepath.Ext(f.Name) != ".png" {
			continue
		}
		w := httptest.NewRecorder()
		s.finishedFiles(w, httptest.NewRequest("GET", "/api/exchange-files/finished?thumb="+f.ID, nil))
		size, err := png.DecodeConfig(w.Body)
		if err != nil || size.Width != 32 || size.Height != 32 {
			t.Fatal(w.Code, err, size)
		}
	}
	if len(s.finished.thumbs) != 64 {
		t.Fatal(len(s.finished.thumbs))
	}
	t.Logf("101 previews in %s, retained %d", time.Since(start), len(s.finished.thumbs))
	check(chatstore.WorkspaceKey(other), 1, "note.txt")
}
