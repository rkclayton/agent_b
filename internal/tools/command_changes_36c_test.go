package tools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/quietproc"
	"harness/internal/session"
)

// trackedFolder is a folder of count files tracked by Git, each one line long.
func trackedFolder(t *testing.T, count int) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	root := t.TempDir()
	for i := range count {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%03d.txt", i)), []byte(fmt.Sprintf("line %d\n", i)), 0o600); err != nil {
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
	return root
}

// runCommand runs one shell command in root and returns the result's file-change records.
func runCommand(t *testing.T, root, command string) []FileChange {
	t.Helper()
	cfg := config.Defaults(root)
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"sh", "-c"}
	}
	ctx, changes := WithFileChanges(t.Context())
	if _, err := NewShell(cfg.Shell).Call(ctx, &session.Session{ID: "fixture", Workspace: root}, map[string]any{"command": command}); err != nil {
		t.Fatal(err)
	}
	return changes()
}

func editCommand(name string) string {
	if runtime.GOOS == "windows" {
		return `Set-Content -LiteralPath "` + name + `" -Value "edited"`
	}
	return `printf 'edited\n' > ` + name
}

func readOnlyCommand() string {
	if runtime.GOOS == "windows" {
		return `(Get-ChildItem -File | Measure-Object).Count`
	}
	return `ls | wc -l`
}

// Item 36c check 2 and 5: in a folder of 200 tracked files a read-only command changes no
// file, and its result carries only the comparison's record, with its two numbers, for the
// journal; the chat draws nothing for it (web/js/file-changes.test.mjs).
func TestAReadOnlyCommandInALargeFolderRecordsOnlyTheComparison36c(t *testing.T) {
	root := trackedFolder(t, 200)
	got := runCommand(t, root, readOnlyCommand())
	if len(got) != 1 || got[0].Status != "partial_workspace" || got[0].Path != "" || got[0].Diff != "" {
		t.Fatalf("records %+v", got)
	}
	if got[0].Of != 200 || got[0].Watched <= 0 || got[0].Watched > commandChangeFiles || got[0].AtLeast {
		t.Fatalf("the comparison's numbers are %d of %d (at least %t)", got[0].Watched, got[0].Of, got[0].AtLeast)
	}
}

// Item 36c check 3: a command that edits one watched file shows the file and its change, and
// the comparison's record still says how much was compared.
func TestACommandThatEditsAWatchedFileInALargeFolderShowsTheFile36c(t *testing.T) {
	root := trackedFolder(t, 200)
	got := runCommand(t, root, editCommand("file-007.txt"))
	if len(got) != 2 || got[0].Path != "file-007.txt" || !strings.Contains(got[0].Diff, "-line 7") || !strings.Contains(got[0].Diff, "+edited") {
		t.Fatalf("records %+v", got)
	}
	if got[1].Status != "partial_workspace" || got[1].Of != 200 || got[1].Watched == 0 {
		t.Fatalf("comparison record %+v", got[1])
	}
}

// Item 36c check 4: under the limit nothing changes — the edited file alone, no comparison record.
func TestAFolderUnderTheLimitIsUnchanged36c(t *testing.T) {
	root := trackedFolder(t, 20)
	got := runCommand(t, root, editCommand("file-003.txt"))
	if len(got) != 1 || got[0].Path != "file-003.txt" || got[0].Status != "" || got[0].Watched != 0 || got[0].Of != 0 {
		t.Fatalf("records %+v", got)
	}
	if got := runCommand(t, root, readOnlyCommand()); len(got) != 0 {
		t.Fatalf("a read-only command under the limit recorded %+v", got)
	}
}
