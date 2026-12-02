package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestChosenFolderDoesNotHoldSavedToolResults32z(t *testing.T) {
	chosen, data := t.TempDir(), t.TempDir()
	writers, err := events.NewWriters(filepath.Join(data, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	defer writers.Close()
	cfg := config.Defaults(chosen)
	registry := session.NewRegistry(events.NewBus(), writers, cfg.Connection, 0, func() config.Config { return cfg })
	registry.SetProfileRoot(data)
	item, err := registry.Create("Fixture", cfg.DefaultAgentID(), chosen)
	if err != nil {
		t.Fatal(err)
	}
	const content = "first-window\nsecond-window\n"
	path, offset, err := new(Runner).saveToolResult(item, content)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chosen, "requested.txt"), []byte("requested output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(chosen); err != nil || len(entries) != 1 || entries[0].Name() != "requested.txt" {
		t.Fatalf("chosen folder contains unexpected files: %v, %v", entries, err)
	}
	read := tools.NewReadFile(cfg.Tools.ReadFile)
	got, err := read.Call(context.Background(), item, map[string]any{"path": path, "offset": float64(offset), "limit": float64(13)})
	if err != nil || !strings.Contains(got, "first-window") {
		t.Fatalf("first saved window = %q %v", got, err)
	}
	got, err = read.Call(context.Background(), item, map[string]any{"path": path, "offset": float64(offset + 13), "limit": float64(14)})
	if err != nil || !strings.Contains(got, "second-window") {
		t.Fatalf("second saved window = %q %v", got, err)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Delete(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Call(context.Background(), item, map[string]any{"path": path}); !os.IsNotExist(err) {
		t.Fatalf("saved result remained after chat deletion: %v", err)
	}
}

func TestWorkspaceFileChangesIncludesCreatedAndModifiedFiles(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "keep.txt")
	changed := filepath.Join(root, "changed.txt")
	if err := os.WriteFile(keep, []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := workspaceFileSnapshot(root)
	if err := os.WriteFile(changed, []byte("new and longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "created.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := workspaceFileChanges(root, before)
	if len(got) != 2 || got["changed.txt"].Path != "changed.txt" || got["created.txt"].Path != "created.txt" {
		t.Fatalf("changes=%#v", got)
	}
}

func TestWorkspaceFileChangesNeverDeliversHarnessOwnedChatFiles2ux(t *testing.T) {
	root := t.TempDir()
	owned := []string{
		"chat.json",
		".chat.json.tmp",
		filepath.Join("attachments", "upload.pdf"),
		filepath.Join("attachments", "upload.pdf.txt"),
		filepath.Join("attachments", ".agentb-index", "upload.next"),
		filepath.Join(savedToolResultDir, "results-1.txt"),
		filepath.Join(savedToolResultDir, "results-2.txt"),
	}
	for _, relative := range owned {
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := workspaceFileSnapshot(root)
	for _, relative := range owned {
		if err := os.WriteFile(filepath.Join(root, relative), []byte("changed by harness"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := workspaceFileChanges(root, before); len(got) != 0 {
		t.Fatalf("harness-owned changes reached delivery: %#v", got)
	}
}

func TestMetadataRewriteIsNotDeliveredButRunOutputIs2ux(t *testing.T) {
	root := t.TempDir()
	metadata := filepath.Join(root, "chat.json")
	if err := os.WriteFile(metadata, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := workspaceFileSnapshot(root)
	if err := os.WriteFile(metadata, []byte("rewritten metadata"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := workspaceFileChanges(root, before); len(got) != 0 {
		t.Fatalf("metadata-only turn delivered files: %#v", got)
	}

	before = workspaceFileSnapshot(root)
	if err := os.WriteFile(metadata, []byte("rewritten again"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "report.xlsx"), []byte("workbook"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := workspaceFileChanges(root, before)
	if len(got) != 1 || got["report.xlsx"].Path != "report.xlsx" {
		t.Fatalf("run output and metadata changes = %#v", got)
	}
}

func TestRunScriptRasterReachesExistingDeliveryPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("System.Drawing raster probe is Windows-specific")
	}
	workspace, exchange := t.TempDir(), t.TempDir()
	cfg := config.Defaults(workspace)
	cfg.Shell.ServiceAccount.Enabled = false
	cfg.Deliver.Mode = config.DeliverModeFolder
	cfg.Deliver.ExchangeFolder = exchange
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	before := workspaceFileSnapshot(workspace)
	source := `Add-Type -AssemblyName System.Drawing
$bitmap = New-Object System.Drawing.Bitmap 3,2
$bitmap.SetPixel(1,1,[System.Drawing.Color]::FromArgb(12,34,56))
$bitmap.Save((Join-Path (Get-Location) 'render.png'), [System.Drawing.Imaging.ImageFormat]::Png)
$bitmap.Dispose()`
	item := &session.Session{ID: "raster", Workspace: workspace}
	if detail := tools.NewRunScript(shell).CallDetailed(context.Background(), item, map[string]any{"language": "powershell", "source": source}); detail.Err != nil {
		t.Fatal(detail.Err)
	}
	changes := workspaceFileChanges(workspace, before)
	created, ok := changes["render.png"]
	if !ok || created.Bytes == 0 {
		t.Fatalf("workspace changes=%#v", changes)
	}
	result := delivery.New(nil, func() config.Config { return cfg }).Deliver(item, "raster-run", delivery.SortedSources(changes))
	if len(result.Items) != 1 || result.Items[0].SourcePath != "render.png" || result.Items[0].Status != "copied" {
		t.Fatalf("delivery=%+v", result)
	}
	data, err := os.ReadFile(result.Items[0].DeliveredPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("delivered raster is not PNG: % x", data)
	}
}

func TestMessageLimitErrorExtractsServerSentence(t *testing.T) {
	limit, sentence, ok := messageLimitError(assertError(`chat stream HTTP 400: {"error":{"message":"conversation too long: 61 messages (limit 60)"}}`))
	if !ok || limit != 60 || sentence != "conversation too long: 61 messages (limit 60)" {
		t.Fatalf("limit=%d sentence=%q ok=%t", limit, sentence, ok)
	}
}

type assertError string

func (e assertError) Error() string { return string(e) }
