package tools

import (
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

func TestFileChangesCaptureSuccessiveWritesWithoutGit(t *testing.T) {
	root := t.TempDir()
	chat := testSession(root, "fixture", "Fixture")
	editor, writer, _, _ := testTools(root)
	target := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(target, []byte("first\nuser edit\nlast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func(tool Tool, args map[string]any, wantErr bool) []FileChange {
		t.Helper()
		ctx, receipts := WithFileChanges(t.Context())
		_, err := tool.Call(ctx, chat, args)
		if (err != nil) != wantErr {
			t.Fatalf("%s: %v", tool.Name(), err)
		}
		return receipts()
	}
	writeArgs := map[string]any{"path": "sample.txt", "content": "first\nagent edit\nlast\n"}
	written := call(writer, writeArgs, false)
	if len(written) != 1 || !strings.Contains(written[0].Diff, " first\n-user edit\n+agent edit\n last") {
		t.Fatalf("overwrite receipt %+v", written)
	}
	if got := call(writer, writeArgs, false); len(got) != 0 {
		t.Fatalf("unchanged write emitted %+v", got)
	}
	args := map[string]any{"path": "sample.txt", "old_string": "agent edit", "new_string": "next edit"}
	edited := call(editor, args, false)
	if len(edited) != 1 || !strings.Contains(edited[0].Diff, "-agent edit\n+next edit") || strings.Contains(edited[0].Diff, "user edit") {
		t.Fatalf("edit receipt %+v", edited)
	}
	if got := call(editor, args, true); len(got) != 0 {
		t.Fatalf("failed edit emitted %+v", got)
	}
	made := call(writer, map[string]any{"path": "new.txt", "content": "new file\n"}, false)
	if len(made) != 1 || made[0].Diff != "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+new file" {
		t.Fatalf("creation receipt %+v", made)
	}
}

func TestFileChangesBoundComplexityAndRetainSeparateHunks(t *testing.T) {
	version := func(text string) fileVersion { return writtenFileVersion([]byte(text)) }
	middle := strings.Repeat("unchanged\n", 30)
	change := recordedFileChange("sample.txt", version("old one\n"+middle+"old two\n"), version("new one\n"+middle+"new two\n"))
	if strings.Count(change.Diff, "@@ -") != 2 || strings.Count(change.Diff, " unchanged\n") != 6 {
		t.Fatalf("separated hunks: %+v", change)
	}
	// item 36k: a change too large to keep whole keeps its counts and a diff cut at a line end
	// within the limit; only a file that cannot be compared is a notice, with its size
	for _, version := range []struct {
		text   string
		status string
		added  int
		cut    bool
		bytes  int64
	}{
		{strings.Repeat("x", changeFileBytes), "", 1, true, 0},
		{strings.Repeat("x\n", 1001), "", 1001, false, 0},
		{strings.Repeat("a longer line of source text\n", 1001), "", 1001, true, 0},
		{strings.Repeat("x", changeFileBytes+1), "size_limit", 0, false, changeFileBytes + 1},
		{"\x00", "binary", 0, false, 1},
	} {
		got := recordedFileChange("sample.txt", fileVersion{}, writtenFileVersion([]byte(version.text)))
		if got.Status != version.status || got.Added != version.added || got.Cut != version.cut || got.Bytes != version.bytes || len(got.Diff) > changeTextBytes || version.status != "" && got.Diff != "" {
			t.Fatalf("capture should be bounded: status=%q added=%d cut=%t bytes=%d diff=%d", got.Status, got.Added, got.Cut, got.Bytes, len(got.Diff))
		}
		if version.status == "" && !strings.HasPrefix(got.Diff, "--- /dev/null\n+++ b/sample.txt") {
			t.Fatalf("a cut diff keeps its headers: %.60q", got.Diff)
		}
	}
	t.Logf("full capture input %d bytes, diff capped at %d bytes", changeFileBytes, changeTextBytes)
}

func TestFileChangesObserveShellAndScriptTrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is unavailable")
	}
	root := t.TempDir()
	target := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(target, []byte("index baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "sample.txt"}} {
		cmd := quietproc.Quiet(exec.Command("git", args...))
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setup Git: %v: %s", err, output)
		}
	}
	if err := os.WriteFile(target, []byte("user edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"sh", "-c"}
	}
	shell := NewShell(cfg.Shell)
	chat := &session.Session{ID: "fixture", Workspace: root}
	run := func(tool Tool, args map[string]any, expected string) {
		t.Helper()
		ctx, changes := WithFileChanges(t.Context())
		if _, err := tool.Call(ctx, chat, args); err != nil {
			t.Fatal(err)
		}
		got := changes()
		if len(got) != 1 || !strings.Contains(got[0].Diff, expected) {
			t.Fatalf("%s receipt %+v", tool.Name(), got)
		}
	}
	run(shell, map[string]any{"command": `node -e "require('fs').writeFileSync('sample.txt', 'shell edit\n')"`}, "-user edit\n+shell edit")
	run(NewRunScript(shell), map[string]any{"language": "node", "source": "require('fs').writeFileSync('sample.txt', 'script edit\\n')"}, "-shell edit\n+script edit")
}

func TestFileChangesMeasureCommandCaptureAtPathLimit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	root := t.TempDir()
	size := commandChangeBytes / commandChangeFiles
	contents := []byte(strings.Repeat("a", size))
	for i := range commandChangeFiles + 1 {
		name := fmt.Sprintf("sample-%03d.txt", i)
		if err := os.WriteFile(filepath.Join(root, name), contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := quietproc.Quiet(exec.Command("git", args...))
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setup Git: %v: %s", err, output)
		}
	}
	ctx, receipts := WithFileChanges(t.Context())
	start := time.Now()
	captured := beginCommandChanges(ctx, root, "sample-128.txt", nil)
	captured.finish(ctx, CallDetail{})
	// Three files' capacity remains reserved for one maximum-size read.
	if !captured.partial || len(captured.files) != commandChangeFiles-3 || captured.files[0].path != "sample-128.txt" {
		t.Fatalf("scope at the bound: %d files, partial=%v", len(captured.files), captured.partial)
	}
	if got := receipts(); len(got) != 1 || got[0].Status != "partial_workspace" {
		t.Fatalf("bounded command receipts %+v", got)
	}
	t.Logf("full capture fixture: %d tracked paths, %d bytes captured each pass, before and after in %s",
		commandChangeFiles+1, len(captured.files)*size, time.Since(start))
}
