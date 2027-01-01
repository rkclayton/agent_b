package delivery

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/testdelivery"
)

func testManager(t *testing.T) (*Manager, string, *session.Session) {
	t.Helper()
	workspace, exchange := t.TempDir(), t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Deliver.ExchangeFolder = exchange
	cfg.Deliver.Mode = config.DeliverModeBoth
	return New(nil, testdelivery.Guard(t, func() config.Config { return cfg })), exchange, &session.Session{ID: "id", Label: "A chat", Scratch: true, Workspace: workspace}
}
func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func checkFile(t *testing.T, path, data string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != data {
		t.Fatalf("read %s = %q %v", path, got, err)
	}
}
func TestFinishedOwnership(t *testing.T) {
	m, root, s := testManager(t)
	write := func(src, data string) Item {
		put(t, filepath.Join(s.Workspace, src), data)
		r := m.Deliver(s, "r", []Source{{Path: src}})
		if len(r.Items) != 1 || r.Items[0].Status != "copied" {
			t.Fatalf("%+v", r)
		}
		return r.Items[0]
	}
	first := write("index.html", "1")
	put(t, first.DeliveredPath, "mine")
	next := write("index.html", "2")
	other := write("nested/index.html", "2")
	again := write("index.html", "3")
	if again.ExchangePath != "index-2.html" || other.ExchangePath != "index-3.html" || next.DeliveredPath != again.DeliveredPath {
		t.Fatal(next, other, again)
	}
	checkFile(t, first.DeliveredPath, "mine")
	checkFile(t, again.DeliveredPath, "3")
	row := session.ListEntry{ID: s.ID, Label: "Renamed [1]", Scratch: true}
	for _, want := range []string{"Default", "Picked"} {
		if want == "Picked" {
			row.Scratch = false
			row.Workspace = filepath.Join(t.TempDir(), "Picked")
		}
		if err := m.Follow(row, false); err != nil {
			t.Fatal(err)
		}
		checkFile(t, filepath.Join(root, "Files", want, "Renamed1", "index-2.html"), "3")
	}
	if n, e := Count(root, s.ID); n != 3 || e != nil {
		t.Fatal(n, e)
	}
	r, err := tree(root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := lookup(r, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "trash")
	if err = retire(r, s.ID, h, func(path string) error { return os.Rename(path, destination) }); err != nil {
		t.Fatal(err)
	}
	checkFile(t, filepath.Join(destination, "index.html"), "mine")
	if n, e := Count(root, s.ID); n != 0 || e != nil {
		t.Fatal(n, e)
	}
}
func TestPickedOnlyNewDocuments(t *testing.T) {
	m, _, s := testManager(t)
	s.Scratch = false
	for _, name := range []string{"old.txt", "script.go", "new.csv"} {
		put(t, filepath.Join(s.Workspace, name), "one")
	}
	r := m.Deliver(s, "r1", []Source{{Path: "old.txt", Existing: true}, {Path: "script.go"}, {Path: "new.csv"}})
	if len(r.Items) != 1 || r.Items[0].ExchangePath != "new.csv" {
		t.Fatal(r)
	}
	put(t, filepath.Join(s.Workspace, "new.csv"), "two")
	m.Deliver(s, "r2", []Source{{Path: "new.csv", Existing: true}})
	checkFile(t, r.Items[0].DeliveredPath, "two")
	checkFile(t, filepath.Join(s.Workspace, "new.csv"), "two")
}
func TestFinishedMigration(t *testing.T) {
	m, root, s := testManager(t)
	row := session.ListEntry{ID: s.ID, Scratch: true, Label: s.Label}
	rows := []session.ListEntry{row}
	var records strings.Builder
	for i, name := range []string{"note.txt", "note (2).txt", "gone.txt"} {
		id := s.ID
		if i == 2 {
			id = "gone"
		}
		data := fmt.Sprint(i)
		put(t, filepath.Join(root, name), data)
		e := events.New(events.FilesDelivered, id, data, Result{ExchangeFolder: root, Items: []Item{{SourcePath: "note.txt", ExchangePath: name, Status: "copied", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}}})
		e.TS = time.Unix(int64(i+1), 0).UTC().Format(time.RFC3339Nano)
		if err := json.NewEncoder(&records).Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(root, "unrelated.txt"), "stay")
	journal := filepath.Join(t.TempDir(), "history.jsonl")
	put(t, journal, records.String())
	// Simulate a stop after linking the newest copy, before removing its root name.
	r, err := tree(root, true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := place(r, s.ID, "Default", s.Label)
	if err != nil {
		t.Fatal(err)
	}
	move := moveRecord{"note (2).txt", filepath.Join(h.Dir, "note.txt")}
	if err = writeRecord(r, filepath.Join(stateDir, "move-"+key(move.From)), move); err != nil {
		t.Fatal(err)
	}
	r.Close()
	if err = os.Link(filepath.Join(root, move.From), filepath.Join(root, "Files", move.To)); err != nil {
		t.Fatal(err)
	}
	stats, err := m.Migrate(root, "fixture", []string{journal}, rows)
	if err != nil || stats != (Migration{2, 1, 1}) {
		t.Fatal(stats, err)
	}
	for name, data := range map[string]string{"Files/Default/Achat/note.txt": "1", "Files/Default/Achat/older/note.txt": "0", "Files/Older/gone.txt": "2", "unrelated.txt": "stay"} {
		checkFile(t, filepath.Join(root, name), data)
	}
	for i, n := range []string{"note.txt", "note (2).txt"} {
		rel, e := ResolveName(root, s.ID, n)
		if e != nil {
			t.Fatal(e)
		}
		checkFile(t, filepath.Join(root, rel), fmt.Sprint(i))
	}
	if again, e := m.Migrate(root, "fixture", []string{journal}, rows); e != nil || again != (Migration{}) {
		t.Fatal(again, e)
	}
}
func TestFinishedPageReceipt(t *testing.T) {
	m, root, s := testManager(t)
	result := m.Deliver(s, "r", []Source{Page("Report", []byte("<p>hello</p>"))})
	files, err := ListFinished(root, s.ID)
	if err != nil || len(files) != 1 || !files[0].Page {
		t.Fatal(files, err)
	}
	file, page, err := OpenFinished(root, files[0])
	if err != nil || !page {
		t.Fatal(err, page)
	}
	file.Close()
	path := result.Items[0].DeliveredPath
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] = '!'
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	stamp := files[0].Modified
	if err = os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	file, page, err = OpenFinished(root, files[0])
	if err != nil || page {
		t.Fatal("changed page", err, page)
	}
	file.Close()
}

func TestFinishedListContainment(t *testing.T) {
	m, root, s := testManager(t)
	put(t, filepath.Join(s.Workspace, "note.txt"), "fixture")
	r := m.Deliver(s, "r", []Source{{Path: "note.txt"}})
	entries, err := ListFinished(root, s.ID)
	if err != nil || len(entries) != 1 {
		t.Fatal(err, entries)
	}
	bad := entries[0]
	bad.Name = "../note.txt"
	if _, _, err = OpenFinished(root, bad); err == nil {
		t.Fatal("accepted traversal")
	}
	dir := filepath.Dir(r.Items[0].DeliveredPath)
	outside := t.TempDir()
	if err = os.Rename(dir, dir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, dir); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if b, e := quietproc.Quiet(exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", dir, outside)).CombinedOutput(); e != nil {
			t.Fatalf("junction: %v %s", e, b)
		}
	}
	if _, _, err = OpenFinished(root, entries[0]); err == nil {
		t.Fatal("opened link")
	}
	if _, err = ListFinished(root, s.ID); err == nil {
		t.Fatal("listed link")
	}
}

func TestFinishedFolderBoundary(t *testing.T) {
	m, root, s := testManager(t)
	for _, name := range []string{"..", "CON.txt", "nul ", "[ ]", "x...", "COM1", strings.Repeat("長", 500)} {
		if got := component(name); !bare(got) || strings.ContainsAny(got, " []") || len(got) > 64 {
			t.Fatal(got)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "Files")); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if b, e := quietproc.Quiet(exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", filepath.Join(root, "Files"), outside)).CombinedOutput(); e != nil {
			t.Fatalf("junction: %v %s", e, b)
		}
	}
	put(t, filepath.Join(s.Workspace, "report.csv"), "one")
	r := m.Deliver(s, "r", []Source{{Path: "report.csv"}})
	if len(r.Items) != 1 || r.Items[0].Status != "failed" {
		t.Fatal(r)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
