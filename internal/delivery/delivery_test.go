package delivery

import (
	"os"
	"path/filepath"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/testdelivery"
)

func TestExchangeCopyCollisionAndSHA256Dedupe(t *testing.T) {
	workspace := t.TempDir()
	exchange := filepath.Join(t.TempDir(), "exchange")
	if err := os.MkdirAll(filepath.Join(workspace, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(exchange, 0o755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(workspace, "reports", "final.txt")
	if err := os.WriteFile(source, []byte("new result"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := tree(exchange, true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := place(root, "main", filepath.Base(workspace), "")
	root.Close()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(exchange, "Files", h.Dir)
	base := filepath.Join(dir, "final.txt")
	if err := os.WriteFile(base, []byte("existing result"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Deliver.Mode = config.DeliverModeBoth
	cfg.Deliver.ExchangeFolder = exchange
	bus := events.NewBus()
	stream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	manager := New(bus, testdelivery.Guard(t, func() config.Config { return cfg }))
	s := &session.Session{ID: "main", Workspace: workspace}

	first := manager.Deliver(s, "r1", []Source{{Path: "reports/final.txt", Bytes: 10}})
	if len(first.Items) != 1 || first.Items[0].Status != "copied" || first.Items[0].ExchangePath != "final-2.txt" {
		t.Fatalf("first delivery=%+v", first)
	}
	copyPath := filepath.Join(dir, "final-2.txt")
	if got, err := os.ReadFile(copyPath); err != nil || string(got) != "new result" {
		t.Fatalf("collision copy=%q err=%v", got, err)
	}
	if got, _ := os.ReadFile(base); string(got) != "existing result" {
		t.Fatalf("base overwritten: %q", got)
	}

	second := manager.Deliver(s, "r2", []Source{{Path: "reports/final.txt", Bytes: 10}})
	if len(second.Items) != 1 || second.Items[0].Status != "identical" || second.Items[0].ExchangePath != "final-2.txt" {
		t.Fatalf("second delivery=%+v", second)
	}
	if _, err := os.Stat(filepath.Join(dir, "final-3.txt")); !os.IsNotExist(err) {
		t.Fatalf("dedupe created an extra copy: %v", err)
	}
	firstEvent, secondEvent := <-stream, <-stream
	if firstEvent.Type != events.FilesDelivered || secondEvent.RunID != "r2" {
		t.Fatalf("delivery events=%+v %+v", firstEvent, secondEvent)
	}
}

func TestNoFilesProducesNoDeliveryEventOrExchangeFolder(t *testing.T) {
	for _, mode := range []string{config.DeliverModeChips, config.DeliverModeFolder, config.DeliverModeBoth} {
		t.Run(mode, func(t *testing.T) {
			workspace := t.TempDir()
			exchange := filepath.Join(t.TempDir(), "not-created")
			cfg := config.Defaults(workspace)
			cfg.Deliver.Mode, cfg.Deliver.ExchangeFolder = mode, exchange
			bus := events.NewBus()
			stream, unsubscribe := bus.Subscribe()
			defer unsubscribe()
			result := New(bus, testdelivery.Guard(t, func() config.Config { return cfg })).Deliver(&session.Session{ID: "main", Workspace: workspace}, "r1", nil)
			if result.Mode != mode || len(result.Items) != 0 {
				t.Fatalf("result=%+v", result)
			}
			select {
			case event := <-stream:
				t.Fatalf("empty run emitted %+v", event)
			default:
			}
			if _, err := os.Stat(exchange); !os.IsNotExist(err) {
				t.Fatalf("empty run created exchange folder: %v", err)
			}
		})
	}
}

func TestFileConfiguredFolderOnlyModeStillCopies2k2(t *testing.T) {
	workspace := t.TempDir()
	exchange := filepath.Join(t.TempDir(), "exchange")
	if err := os.WriteFile(filepath.Join(workspace, "result.txt"), []byte("folder only"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Deliver.Mode = config.DeliverModeFolder
	cfg.Deliver.ExchangeFolder = exchange
	result := New(nil, testdelivery.Guard(t, func() config.Config { return cfg })).Deliver(&session.Session{ID: "main", Workspace: workspace}, "r1", []Source{{Path: "result.txt"}})
	if result.Mode != config.DeliverModeFolder || len(result.Items) != 1 || result.Items[0].Status != "copied" {
		t.Fatalf("folder-only delivery=%+v", result)
	}
	if got, err := os.ReadFile(filepath.Join(exchange, "Files", component(filepath.Base(workspace)), "chat", "result.txt")); err != nil || string(got) != "folder only" {
		t.Fatalf("folder-only copy=%q err=%v", got, err)
	}
}
