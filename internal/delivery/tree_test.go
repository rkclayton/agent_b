package delivery

import (
	"os"
	"path/filepath"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/testdelivery"
)

func TestFinishedFilesByChat(t *testing.T) {
	exchange := t.TempDir()
	cfg := config.Defaults(t.TempDir())
	cfg.Deliver.ExchangeFolder = exchange
	cfg.Deliver.Mode = config.DeliverModeBoth
	for i, id := range []string{"one", "two", "three"} {
		ws := filepath.Join(t.TempDir(), "My project")
		if err := os.Mkdir(ws, 0700); err != nil {
			t.Fatal(err)
		}
		s := &session.Session{ID: id, Label: "[The] test", Scratch: i != 2, Workspace: ws}
		for _, v := range []string{"first", "second"} {
			if err := os.WriteFile(filepath.Join(ws, "index.html"), []byte(v), 0600); err != nil {
				t.Fatal(err)
			}
			m := New(nil, testdelivery.Guard(t, func() config.Config { return cfg }))
			r := m.Deliver(s, v, []Source{{Path: "index.html"}})
			if len(r.Items) != 1 || r.Items[0].ExchangePath != "index.html" {
				t.Errorf("delivery: %+v", r)
			}
		}
		dir := filepath.Join(exchange, "Files", []string{"Default/Thetest", "Default/Thetest-2", "Myproject/Thetest"}[i])
		b, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil || string(b) != "second" {
			t.Errorf("%s: %s %v", id, b, err)
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.html"))
		if len(files) != 1 {
			t.Errorf("%d copies", len(files))
		}
	}
}
