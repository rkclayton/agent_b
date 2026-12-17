package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/hostplatform"
)

func TestFailureClassAtToolBoundary(t *testing.T) {
	root := t.TempDir()
	edit, _, read, _ := testTools(root)
	chat := testSession(root, "a", "A")
	chat.ToolsEnabled["shell"], chat.ToolsEnabled["run_script"] = true, true
	cfg := config.Defaults(root)
	cfg.Shell.Deny = []string{"blocked-command"}
	shell := NewShell(cfg.Shell)
	files := NewFileIdentity(nil)
	registry := New(files.Wrap(edit), files.Wrap(read), shell, NewRunScript(shell))
	writeFixture(t, root, "example.txt", []byte("current\n"))
	writeFixture(t, root, "binary.bin", []byte{0})
	for _, tc := range []struct {
		name, tool  string
		args        map[string]any
		class, hint string
	}{
		{"read missing path argument", "read_file", nil, FailureInvalidArgs, "path"},
		{"missing file with misleading name", "read_file", map[string]any{"path": "permission denied.txt"}, FailureNotFound, "check the path"},
		{"binary input", "read_file", map[string]any{"path": "binary.bin"}, FailureInvalidArgs, "UTF-8"},
		{"read invalid window", "read_file", map[string]any{"path": "example.txt", "line": 0}, FailureInvalidArgs, "at least 1"},
		{"read success", "read_file", map[string]any{"path": "example.txt"}, "", "current"},
		{"missing edit", "edit_file", map[string]any{"path": "timeout.txt", "old_string": "a", "new_string": "b"}, FailureNotFound, "check the path"},
		{"stale edit", "edit_file", map[string]any{"path": "example.txt", "old_string": "current", "new_string": "later", "read_sha256": "denied"}, FailureInvalidArgs, "Re-read"},
		{"unmatched text", "edit_file", map[string]any{"path": "example.txt", "old_string": "not found", "new_string": "later"}, FailureInvalidArgs, "Read the file"},
		{"missing command", "shell", nil, FailureInvalidArgs, "nonempty command"},
		{"denied command", "shell", map[string]any{"command": "blocked-command"}, FailureDenied, "blocked by deny list"},
		{"missing script", "run_script", nil, FailureInvalidArgs, "source"},
		{"unknown language", "run_script", map[string]any{"language": "unknown", "source": "source"}, FailureInvalidArgs, "python"},
		{"denied source", "run_script", map[string]any{"language": "powershell", "source": "blocked-command"}, FailureDenied, "blocked by deny list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := registry.CallDetailed(t.Context(), chat, tc.tool, tc.args)
			if out.FailureClass != tc.class || out.OK != (tc.class == "") || !strings.Contains(out.Content, tc.hint) {
				t.Fatalf("outcome %+v", out)
			}
			approved := registry.CallAsOperatorOutcome(t.Context(), chat, tc.tool, tc.args)
			if approved.FailureClass != tc.class || approved.OK != out.OK || approved.Content != out.Content {
				t.Fatalf("approved outcome %+v", approved)
			}
		})
	}
}

func TestFailureClassStructuredCauses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fs.ErrNotExist, FailureNotFound}, {fs.ErrPermission, FailureDenied}, {context.Canceled, FailureDenied}, {context.DeadlineExceeded, FailureTimeout}, {errors.New("timeout: permission denied"), FailureInternal},
	} {
		cause := &os.PathError{Op: "open", Path: filepath.Join("example", "refused"), Err: tc.err}
		err := declareCause(fmt.Errorf("outer: %w", cause), FailureInternal)
		var pathErr *os.PathError
		if declaredClass(err) != tc.want || !errors.Is(err, tc.err) || !errors.As(err, &pathErr) || pathErr != cause {
			t.Fatalf("wrapped cause %v, class %q", err, declaredClass(err))
		}
	}
	if declaredClass(errors.New("not found")) != "" || ValidFailureClass("timeout: private content") || ValidFailureClass("") {
		t.Fatal("accepted an undeclared or unknown class")
	}
}

func TestCommandProcessFailureClass(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.OperatorContext = false
	cfg.Shell.ServiceAccount.Enabled = true
	shell := NewShell(cfg.Shell)
	shell.SetCredentialStore(presentShellCredential{})
	chat := testSession(root, "a", "A")
	chat.ToolsEnabled["shell"], chat.ToolsEnabled["run_script"] = true, true
	registry := New(shell, NewRunScript(shell))
	fake := func(output *lockedBuffer) (runningShellProcess, error) {
		_, _ = output.Write([]byte("timeout: file not found"))
		return exitedShellProcess{7}, nil
	}
	shell.startService = func(_ string, _ []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, output *lockedBuffer) (runningShellProcess, error) {
		return fake(output)
	}
	shell.startServiceInput = func(_ string, _ []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, _ []byte, output *lockedBuffer) (runningShellProcess, error) {
		return fake(output)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"shell", map[string]any{"command": "echo example"}},
		{"run_script", map[string]any{"language": hostplatform.ScriptLanguage, "source": "echo example"}},
	} {
		out := registry.CallDetailed(t.Context(), chat, tc.name, tc.args)
		if out.OK || out.FailureClass != FailureExitNonzero || !strings.Contains(out.Content, "exit=7") {
			t.Fatalf("%s outcome %+v", tc.name, out)
		}
	}
}
