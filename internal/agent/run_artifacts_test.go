package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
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
	id := item.RetainedResultID(path, offset, content)
	got, err := read.Call(context.Background(), item, map[string]any{"path": id, "offset": float64(1), "limit": float64(13)})
	if err != nil || !strings.Contains(got, "first-window") {
		t.Fatalf("first saved window = %q %v", got, err)
	}
	got, err = read.Call(context.Background(), item, map[string]any{"path": id, "offset": float64(14), "limit": float64(14)})
	if err != nil || !strings.Contains(got, "second-window") {
		t.Fatalf("second saved window = %q %v", got, err)
	}
	if err := registry.Close(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Delete(item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Call(context.Background(), item, map[string]any{"path": id}); !errors.Is(err, session.ErrRetainedResultUnavailable) {
		t.Fatalf("saved result remained after chat deletion: %v", err)
	}
}

func declaredSources(workspace string, before []declaredOutput) map[string]delivery.Source {
	files, _ := completedOutputs(before)["files"].([]any)
	result := make(map[string]delivery.Source, len(files))
	for _, file := range files {
		entry := file.(map[string]any)
		path := entry["path"].(string)
		result[path] = delivery.Source{Path: path, Bytes: entry["bytes"].(int64)}
	}
	return result
}

func TestDeclaredOutputIncludesOnlyCreatedAndModifiedFiles(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "keep.txt")
	changed := filepath.Join(root, "changed.txt")
	if err := os.WriteFile(keep, []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := declaredOutputs(root, []any{"keep.txt", "changed.txt", "created.txt", "./created.txt", "missing.txt", filepath.Join(t.TempDir(), "outside.txt")})
	if err := os.WriteFile(changed, []byte("new and longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "created.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "intermediate.txt"), []byte("temporary"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := declaredSources(root, before)
	if len(got) != 2 || got["changed.txt"].Path != "changed.txt" || got["created.txt"].Path != "created.txt" {
		t.Fatalf("changes=%#v", got)
	}
}

func TestDeclaredOutputVerifiesOnlyTheNamedLocation37d(t *testing.T) {
	workspace, approved := t.TempDir(), t.TempDir()
	if runtime.GOOS == "windows" && !strings.HasPrefix(approved, `\`) {
		approved = `\\?\` + approved
	}
	trusted := []config.TrustedFolder{{Path: approved}}
	if runtime.GOOS == "windows" {
		trusted = append(trusted, config.TrustedFolder{Path: `\\192.168.1.10\acme`})
	}
	const filename = "weather.png"
	before := declaredOutputs(workspace, []any{filename}, trusted...)
	if err := os.WriteFile(filepath.Join(workspace, filename), []byte("first revision"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(approved, filename), []byte("same name elsewhere"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, _ := completedOutputs(before)["files"].([]any)
	if len(first) != 1 {
		t.Fatalf("expected one verified chat folder output; tracked=%d verified=%d", len(before), len(first))
	}
	local := first[0].(map[string]any)
	if local["location"] != "workspace" || local["path"] != filename || local["root_id"] != nil {
		t.Fatalf("incorrect source evidence: %v", first)
	}
	before = declaredOutputs(workspace, []any{filepath.Join(approved, filename)}, trusted...)
	if err := os.WriteFile(filepath.Join(approved, filename), []byte("another revision, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, _ := completedOutputs(before)["files"].([]any)
	if len(second) != 1 {
		t.Fatalf("expected one verified approved output; tracked=%d verified=%d", len(before), len(second))
	}
	remote := second[0].(map[string]any)
	if remote["location"] != "approved" || remote["path"] != filename || remote["root_id"] != delivery.EvidenceRootID(approved) || remote["sha256"] == local["sha256"] {
		t.Fatalf("incorrect revised evidence: %v", second)
	}
	x := runState{produced: map[string]delivery.Source{}}
	item := runToolResult{ok: true, metadata: map[string]any{"files": first}, content: "saved at a different location"}
	x.recordToolOutput(&item)
	if !strings.Contains(item.content, "Verified write: \"weather.png\" in this chat's folder") {
		t.Fatalf("the model did not receive verified evidence: %q", item.content)
	}
}

func TestDeclaredOutputNeverDeliversHarnessOwnedChatFiles2ux(t *testing.T) {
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
	paths := make([]any, len(owned))
	for i, path := range owned {
		paths[i] = path
	}
	before := declaredOutputs(root, paths)
	for _, relative := range owned {
		if err := os.WriteFile(filepath.Join(root, relative), []byte("changed by harness"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := declaredSources(root, before); len(got) != 0 {
		t.Fatalf("harness-owned changes reached delivery: %#v", got)
	}
}

func TestMetadataRewriteIsNotDeliveredButRunOutputIs2ux(t *testing.T) {
	root := t.TempDir()
	metadata := filepath.Join(root, "chat.json")
	if err := os.WriteFile(metadata, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := declaredOutputs(root, []any{"chat.json", "report.xlsx"})
	if err := os.WriteFile(metadata, []byte("rewritten metadata"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := declaredSources(root, before); len(got) != 0 {
		t.Fatalf("metadata-only turn delivered files: %#v", got)
	}

	before = declaredOutputs(root, []any{"chat.json", "report.xlsx"})
	if err := os.WriteFile(metadata, []byte("rewritten again"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "report.xlsx"), []byte("workbook"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := declaredSources(root, before)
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
	source := `Add-Type -AssemblyName System.Drawing
$bitmap = New-Object System.Drawing.Bitmap 3,2
$bitmap.SetPixel(1,1,[System.Drawing.Color]::FromArgb(12,34,56))
$bitmap.Save((Join-Path (Get-Location) 'render.png'), [System.Drawing.Imaging.ImageFormat]::Png)
$bitmap.Dispose()`
	item := &session.Session{ID: "raster", Workspace: workspace}
	runner := NewRunner(events.NewBus(), tools.New(shell, tools.NewRunScript(shell)), &PromptRenderer{}, cfg.Connection, func() config.Config { return cfg })
	item.ToolsEnabled = map[string]bool{"shell": true, "run_script": true}
	raster := runner.executeTool(context.Background(), item, "raster-run", "raster-call", "run_script", map[string]any{"language": "powershell", "source": source, "deliverables": []any{"render.png", "missing.png"}})
	if !raster.OK {
		t.Fatal(raster.Content)
	}
	files, _ := raster.Metadata["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["path"] != "render.png" {
		t.Fatalf("raster metadata: %v", raster.Metadata)
	}
	created := files[0].(map[string]any)
	result := delivery.New(nil, func() config.Config { return cfg }).Deliver(item, "raster-run", []delivery.Source{{Path: "render.png", Bytes: created["bytes"].(int64)}})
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
	workbook, _, err := tools.VisualizationWorkbook(map[string]any{"view": "table", "title": "Fixture", "fields": []string{"Name", "Value"}, "rows": []any{[]any{map[string]any{"text": "one"}, map[string]any{"text": "1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	command := `[IO.File]::WriteAllBytes((Join-Path (Get-Location) 'report.xlsx'),[Convert]::FromBase64String('` + base64.StdEncoding.EncodeToString(workbook) + `'))`
	book := runner.executeTool(context.Background(), item, "raster-run", "workbook-call", "shell", map[string]any{"command": command, "deliverables": []any{"report.xlsx", "./report.xlsx", "../outside.xlsx"}})
	files, _ = book.Metadata["files"].([]any)
	if !book.OK || len(files) != 1 || files[0].(map[string]any)["path"] != "report.xlsx" {
		t.Fatalf("workbook output: %s %v", book.Content, book.Metadata)
	}
	download, err := os.ReadFile(filepath.Join(workspace, "report.xlsx"))
	if err != nil || !bytes.Equal(download, workbook) {
		t.Fatalf("shell workbook bytes differ from the generated fixture: %v", err)
	}
	failed := runner.executeTool(context.Background(), item, "raster-run", "failed-call", "shell", map[string]any{"command": `[IO.File]::WriteAllText((Join-Path (Get-Location) 'failed.txt'),'partial'); exit 3`, "deliverables": []any{"failed.txt"}})
	if failed.OK || failed.Metadata["files"] != nil {
		t.Fatalf("failed command output: %s %v", failed.Content, failed.Metadata)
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
