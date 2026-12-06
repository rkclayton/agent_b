package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/quietproc"
	"harness/internal/session"
)

func TestCodeProjectsKeepCanonicalAuthorizedRootsSeparate(t *testing.T) {
	base := t.TempDir()
	first, second, outside := filepath.Join(base, "first"), filepath.Join(base, "second"), filepath.Join(base, "outside")
	for _, root := range []string{first, second, outside} {
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(strings.Repeat("\n", 9)+"func Target() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe, _ := os.Executable()
	cfg := config.Defaults(first)
	cfg.Tools.Diagnostics = map[string][]string{".go": {exe, "-test.run=TestLanguageServerFixtureProcess", "--", "code"}}
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: second, Source: "settings"}}
	manager := NewLanguageDiagnostics(NewShell(cfg.Shell), cfg.Tools.Diagnostics)
	defer manager.Close()
	registry := New(NewFileIdentity(nil).Wrap(NewCode(manager)))
	registry.Configure(cfg)
	item := testSession(first, "scope", "Scope")
	item.ToolsEnabled["code"] = true
	lookup := func(path string) CallOutcome {
		return registry.CallDetailed(t.Context(), item, "code", map[string]any{"action": "definition", "path": path, "line": 10.0, "column": 6.0})
	}
	for _, root := range []string{first, second} {
		got := lookup(filepath.Join(root, "main.go"))
		canonicalRoot, err := session.RealPath(root)
		if err != nil {
			t.Fatal(err)
		}
		if !got.OK || !strings.Contains(got.Content, "project "+canonicalRoot+"\n") || !strings.Contains(got.Content, "main.go:10") {
			t.Fatalf("wrong project: %+v", got)
		}
	}
	if got := lookup(filepath.Join(outside, "main.go")); got.OK || !got.OperatorOverrideAvailable {
		t.Fatalf("outside path had no scope prompt: %+v", got)
	}
	alias := filepath.Join(second, "escape")
	var err error
	if runtime.GOOS == "windows" {
		err = quietproc.Quiet(exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, outside)).Run()
	} else {
		err = os.Symlink(outside, alias)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := lookup(filepath.Join(alias, "main.go")); got.OK {
		t.Fatalf("outside link crossed its grant: %+v", got)
	}
	cfg.Shell.TrustedFolders = nil
	registry.Configure(cfg)
	if got := lookup(filepath.Join(second, "main.go")); got.OK {
		t.Fatalf("revoked project was reachable: %+v", got)
	}
	if manager.Active() != 0 {
		t.Fatal("configuration change retained old language processes")
	}
}

func TestLanguagePositionsAndResultShapes(t *testing.T) {
	for encoding, want := range map[string]int{"utf-8": 6, "utf-16": 3, "utf-32": 2} {
		position, ok := lspPosition("first\r\né😀value", codePosition{Line: 2, Character: 3}, encoding)
		if !ok || position.Line != 1 || position.Character != want {
			t.Fatalf("%s %+v %v", encoding, position, ok)
		}
	}
	single := `{"uri":"file:///fixture.go","range":{"start":{"line":1,"character":4}}}`
	link := `[{"targetUri":"file:///fixture.go","targetRange":{"start":{"line":1,"character":0}},"targetSelectionRange":{"start":{"line":1,"character":4}}}]`
	for _, shape := range []string{single, link} {
		result, err := decodeCodeLocations([]byte(shape))
		if err != nil || len(result) != 1 || result[0].Range.Start.Character != 4 {
			t.Fatalf("%s: %+v %v", shape, result, err)
		}
	}
	if _, err := decodeCodeLocations([]byte(`{"notALocation":true}`)); err == nil {
		t.Fatal("malformed result became zero matches")
	}
}

func TestCodeLargeFolderScanStaysBoundedAndCanceled(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < codeScanEntries+200; i++ {
		name := filepath.Join(root, fmt.Sprintf("fixture-%04d.go", i))
		if err := os.WriteFile(name, []byte("package fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(root)
	manager := NewLanguageDiagnostics(NewShell(cfg.Shell), cfg.Tools.Diagnostics)
	defer manager.Close()
	code := NewCode(manager)
	start := time.Now()
	files, partial := code.sourceFiles(t.Context(), root, codeScanEntries+200)
	if len(files) != codeScanEntries || !partial {
		t.Fatalf("scan held %d paths with partial=%v", len(files), partial)
	}
	t.Logf("%d of %d paths scanned in %s", len(files), codeScanEntries+200, time.Since(start))
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if files, partial := code.sourceFiles(canceled, root, 2); len(files) != 0 || !partial {
		t.Fatalf("canceled scan returned %d paths", len(files))
	}
}

func TestCodeHungProjectDoesNotBlockSecondProject(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for _, file := range []string{filepath.Join(first, "main.ts"), filepath.Join(second, "main.go")} {
		if err := os.WriteFile(file, []byte(strings.Repeat("\n", 9)+"func Target() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe, _ := os.Executable()
	cfg := config.Defaults(first)
	cfg.Tools.Diagnostics = map[string][]string{
		".ts": {exe, "-test.run=TestLanguageServerFixtureProcess", "--", "hang-initialize"},
		".go": {exe, "-test.run=TestLanguageServerFixtureProcess", "--", "code"},
	}
	manager := NewLanguageDiagnostics(NewShell(cfg.Shell), cfg.Tools.Diagnostics)
	defer manager.Close()
	code := NewCode(manager)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan string, 1)
	go func() {
		result, _ := code.Call(ctx, testSession(first, "hung", "Hung"), map[string]any{"action": "definition", "path": "main.ts", "line": 10.0, "column": 6.0})
		done <- result
	}()
	defer cancel()
	start := time.Now()
	for manager.Active() == 0 && time.Since(start) < time.Second {
		time.Sleep(10 * time.Millisecond)
	}
	got, err := code.Call(t.Context(), testSession(second, "ready", "Ready"), map[string]any{"action": "definition", "path": "main.go", "line": 10.0, "column": 6.0})
	if err != nil || !strings.Contains(got, "main.go:10") || time.Since(start) > 3*time.Second {
		t.Fatalf("other project: %s %v (%s)", got, err, time.Since(start))
	}
	cancel()
	select {
	case result := <-done:
		if !strings.Contains(result, "canceled") {
			t.Fatalf("hung lookup: %s", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled lookup stayed blocked")
	}
}

func TestLanguageServerResolutionUsesTheEffectivePath(t *testing.T) {
	root := t.TempDir()
	name := "language-fixture"
	filename := name
	if runtime.GOOS == "windows" {
		filename += ".exe"
	}
	file := filepath.Join(root, filename)
	if err := os.WriteFile(file, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	if got, err := lspExecutable(lspPosture{}, root, name); err != nil || got != file {
		t.Fatalf("desktop executable: %q %v", got, err)
	}
	service := lspPosture{active: true, service: config.ShellServiceAccount{Account: "fixture"}}
	if got, err := lspExecutable(service, root, name); err == nil || got != "" {
		t.Fatalf("service inherited the desktop path: %q %v", got, err)
	}
	if _, _, err := (&LanguageSetup{}).installCommand("python"); err == nil || !strings.Contains(err.Error(), "Install Node.js") {
		t.Fatalf("missing prerequisites: %v", err)
	}
}
