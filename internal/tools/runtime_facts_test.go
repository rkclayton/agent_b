package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

func TestOrdinaryExecutionDistinguishesPathAndSkippedGoTest37s(t *testing.T) {
	root := t.TempDir()
	program := "go"
	if runtime.GOOS == "windows" {
		program += ".exe"
	}
	goPath := filepath.Join(runtime.GOROOT(), "bin", program)
	if _, err := os.Stat(goPath); err != nil {
		t.Skip("the Go executable is unavailable to the command fixture")
	}
	t.Setenv("PATH", root)
	for name, body := range map[string]string{
		"go.mod":          "module example.test/fixture\ngo 1.24\n",
		"fixture_test.go": "package fixture\nimport \"testing\"\nfunc TestNeedsSymlinks(t *testing.T) { t.Skip(\"fixture cannot create symlinks\") }\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = false
	cfg.Shell.TrustedFolders = []config.TrustedFolder{{Path: filepath.Dir(goPath)}}
	shell := NewShell(cfg.Shell)
	chat := &session.Session{ID: "fixture", Workspace: root, ToolsEnabled: map[string]bool{"shell": true}}
	tool := New(shell)
	missing := tool.CallDetailed(context.Background(), chat, "shell", map[string]any{"executable": "go", "arguments": []any{"version"}})
	if missing.OK || missing.FailureClass != FailureNotFound || !strings.Contains(missing.Content, "effective PATH") || strings.Contains(missing.Content, "service identity") {
		t.Fatalf("missing command: %+v", missing)
	}
	skip := tool.CallDetailed(t.Context(), chat, "shell", map[string]any{
		"executable": goPath, "intent": "verification", "arguments": []any{"test", "-v", ".", "-run", "^TestNeedsSymlinks$"},
	})
	outcome, _ := skip.Metadata["command_outcome"].(CommandOutcome)
	if !skip.OK || skip.Metadata["execution_identity"] != string(ExecutionUser) ||
		outcome.VerificationStatus != "skipped" || outcome.Verification != nil ||
		!strings.Contains(skip.Content, "Go verification was skipped.") {
		t.Fatalf("skipped verification: %+v / %+v", skip, outcome)
	}
}
