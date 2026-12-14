package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

type launchProof struct {
	Arguments []string `json:"arguments"`
	Folder    string   `json:"folder"`
	ChildPath bool     `json:"child_path"`
}

func TestDirectExecutableFixture(t *testing.T) {
	for index, arg := range os.Args {
		if arg != "agentb-argv-fixture" {
			continue
		}
		args := os.Args[index+1:]
		if len(args) > 0 && args[0] == "wait" {
			time.Sleep(8 * time.Second)
			os.Exit(0)
		}
		if len(args) > 0 && args[0] == "fail" {
			fmt.Fprintln(os.Stderr, "fixture received a deliberate nonzero exit")
			os.Exit(7)
		}
		folder, _ := os.Getwd()
		executable, _ := os.Executable()
		entries := filepath.SplitList(os.Getenv("PATH"))
		childPath := false
		if len(entries) == 1 {
			entry, entryErr := os.Stat(entries[0])
			bin, binErr := os.Stat(filepath.Dir(executable))
			childPath = entryErr == nil && binErr == nil && os.SameFile(entry, bin)
		}
		_ = json.NewEncoder(os.Stdout).Encode(launchProof{Arguments: args, Folder: filepath.Base(folder), ChildPath: childPath})
		os.Exit(0)
	}
}

func copyDirectExecutable(t *testing.T, folder string) string {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	target := filepath.Join(folder, "argument fixture"+filepath.Ext(source))
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(out, in)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if copyErr != nil {
		t.Fatal(copyErr)
	}
	return target
}

func directFixtureArgs(program string, values ...string) map[string]any {
	args := []any{"-test.run=^TestDirectExecutableFixture$", "--", "agentb-argv-fixture"}
	for _, value := range values {
		args = append(args, value)
	}
	return map[string]any{"executable": program, "arguments": args}
}

func TestDirectShellAndProcessPreserveArgvFolderAndChildEnvironment(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin space")
	working := filepath.Join(root, "work space")
	for _, folder := range []string{bin, working} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	program := copyDirectExecutable(t, bin)
	parentPath := os.Getenv("PATH")
	fixture := []string{"two words", "café", `quote"inside`, "amp&pipe|dollar$", "", `end\`}
	args := directFixtureArgs(filepath.Base(program), fixture...)
	args["working_directory"] = "work space"
	args["environment"] = map[string]any{"PATH": bin}
	cfg := config.Defaults(root).Shell
	shell := NewShell(cfg)
	chat := &session.Session{ID: "argv-fixture", Workspace: root, Run: session.RunState{RunID: "argv-run"}}
	verify := func(content string) {
		t.Helper()
		var proof launchProof
		for _, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(line, "{") {
				if err := json.Unmarshal([]byte(line), &proof); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !reflect.DeepEqual(proof.Arguments, fixture) || proof.Folder != "work space" || !proof.ChildPath {
			t.Fatalf("child proof = %+v, result %q", proof, content)
		}
	}
	detail := shell.CallDetailed(context.Background(), chat, args)
	if detail.Err != nil || detail.Metadata["working_directory"] != canonicalExecutable(t, working) {
		t.Fatalf("foreground launch = %+v", detail)
	}
	verify(detail.Content)
	process := NewProcess(shell)
	args["action"] = "start"
	started := process.CallDetailed(context.Background(), chat, args)
	if started.Err != nil {
		t.Fatalf("background launch = %+v", started)
	}
	outcome := started.Metadata["command_outcome"].(CommandOutcome)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	waited := process.CallDetailed(ctx, chat, map[string]any{"action": "wait", "id": outcome.ID})
	if waited.Err != nil {
		t.Fatalf("background wait = %+v", waited)
	}
	read := process.CallDetailed(ctx, chat, map[string]any{"action": "read", "id": outcome.ID})
	verify(read.Content)
	if os.Getenv("PATH") != parentPath || chat.Workspace != root {
		t.Fatal("a child override escaped its invocation")
	}
}

func TestDirectLaunchPreservesFolderAndIdentityDecisions(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	program := copyDirectExecutable(t, root)
	cfg := config.Defaults(root).Shell
	chat := &session.Session{ID: "argv-policy", Workspace: root}
	shell := NewShell(cfg)
	args := directFixtureArgs(program)
	args["working_directory"] = outside
	blocked := shell.CallAsOperatorDetailed(context.Background(), chat, args)
	if blocked.OperatorOverrideReason == "" || blocked.Metadata["outside_folder_card"] != true {
		t.Fatalf("identity approval widened the folder boundary: %+v", blocked)
	}
	approval := WithDirectFolderApproval(context.Background(), args)
	approved := shell.CallAsOperatorDetailed(approval, chat, args)
	if approved.Err != nil || !strings.Contains(approved.Content, "exit=0") {
		t.Fatalf("approved folder launch = %+v", approved)
	}
	if retried := shell.CallAsOperatorDetailed(approval, chat, args); retried.OperatorOverrideReason == "" {
		t.Fatalf("a one-time folder approval authorized a second launch: %+v", retried)
	}

	delete(args, "working_directory")
	cfg.ServiceAccount.Enabled = true
	shell = NewShell(cfg)
	shell.SetCredentialStore(presentShellCredential{})
	var invoked bool
	shell.startService = func(executable string, arguments []string, workspace string, environment []string, _ config.ShellServiceAccount, _ []byte, _ *lockedBuffer) (runningShellProcess, error) {
		invoked = true
		if executable != canonicalExecutable(t, program) || len(arguments) != 3 || workspace != canonicalExecutable(t, root) ||
			commandEnvironmentValue(environment, "LANG") != "C.UTF-8" {
			t.Fatalf("scoped service invocation differed: program=%q argc=%d folder=%q", executable, len(arguments), workspace)
		}
		return completedShellProcess{}, nil
	}
	args["environment"] = map[string]any{"LANG": "C.UTF-8"}
	service := shell.CallDetailed(context.Background(), chat, args)
	if service.Err != nil || !invoked {
		t.Fatalf("service launch = %+v, called=%v", service, invoked)
	}
}

func TestDirectLaunchRejectsAmbiguousMissingAndUnsafeOptions(t *testing.T) {
	root := t.TempDir()
	shell := NewShell(config.Defaults(root).Shell)
	chat := &session.Session{ID: "argv-invalid", Workspace: root}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"command": "echo", "executable": "fixture"}, "mutually exclusive"},
		{map[string]any{"command": "echo", "arguments": []any{}}, "arguments requires executable"},
		{map[string]any{"executable": "fixture", "arguments": []any{17}}, "arguments[0]"},
		{map[string]any{"executable": "fixture", "environment": map[string]any{"LD_PRELOAD": "fixture"}}, "environment accepts PATH"},
		{map[string]any{"executable": "fixture", "environment": map[string]any{"PATH": "relative"}}, "PATH entries must be absolute"},
		{map[string]any{"executable": "unavailable-argv-fixture"}, "command was not found on the effective PATH"},
	}
	interpreter := "sh"
	if runtime.GOOS == "windows" {
		interpreter = "CMD.EXE"
	}
	cases = append(cases, struct {
		args map[string]any
		want string
	}{map[string]any{"executable": interpreter}, "use command for a shell interpreter"})
	for _, item := range cases {
		result := shell.CallDetailed(context.Background(), chat, item.args)
		if result.Err == nil || !strings.Contains(result.Err.Error(), item.want) {
			t.Errorf("result = %+v, want %q", result, item.want)
		}
	}
}

func TestDirectLaunchReportsTimeoutCancellationAndTerminalFailure(t *testing.T) {
	root := t.TempDir()
	program := copyDirectExecutable(t, root)
	cfg := config.Defaults(root).Shell
	chat := &session.Session{ID: "argv-outcomes", Workspace: root, Run: session.RunState{RunID: "argv-terminal-run"}}
	shell := NewShell(cfg)
	args := directFixtureArgs(program, "wait")
	args["timeout_s"] = 1
	detail := shell.CallDetailed(context.Background(), chat, args)
	outcome, _ := detail.Metadata["command_outcome"].(CommandOutcome)
	if detail.Err == nil || outcome.State != "timed_out" || !strings.Contains(detail.Err.Error(), "Working directory:") {
		t.Fatalf("timeout = %+v", detail)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if cancelled := shell.CallDetailed(ctx, chat, args); cancelled.Err == nil {
		t.Fatalf("a canceled launch proceeded: %+v", cancelled)
	}

	process := NewProcess(shell)
	args = directFixtureArgs(program, "fail")
	args["action"] = "start"
	started := process.CallDetailed(context.Background(), chat, args)
	outcome, _ = started.Metadata["command_outcome"].(CommandOutcome)
	if started.Err != nil || outcome.ID == "" || outcome.Terminal() {
		t.Fatalf("start did not return a live handle: %+v", started)
	}
	waited := process.CallDetailed(context.Background(), chat, map[string]any{"action": "wait", "id": outcome.ID})
	terminal, _ := waited.Metadata["command_outcome"].(CommandOutcome)
	if waited.Err != nil || !terminal.Failed() || terminal.Exit == nil || *terminal.Exit != 7 ||
		!strings.Contains(waited.Content, "fixture received a deliberate nonzero exit") {
		t.Fatalf("wait discarded its failed exit or diagnostic: %+v", waited)
	}
	reopened := NewProcess(shell)
	lost := reopened.CallDetailed(context.Background(), chat, map[string]any{"action": "wait", "id": outcome.ID})
	if lost.Err == nil {
		t.Fatalf("a fresh registry accepted an interrupted handle: %+v", lost)
	}
}

func TestReadSelectorsNameConflictsBeforeOpeningTheFile(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	read := NewReadFile(cfg.Tools.ReadFile)
	chat := &session.Session{ID: "read-select", Workspace: cfg.Workspace}
	windows := []any{map[string]any{"line": 1}}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "path is required"},
		{map[string]any{"path": "missing.txt", "windows": windows, "line": 1, "offset": 1}, "top-level offset, line"},
		{map[string]any{"path": "missing.txt", "line": 2, "limit": 8}, "byte limit"},
		// Item 384: lines alone reads from line 1, so it opens the file; mixed with bytes it is still named.
		{map[string]any{"path": "missing.txt", "lines": 3, "offset": 1}, "byte offset"},
	}
	for _, item := range cases {
		if _, err := read.Call(context.Background(), chat, item.args); err == nil || !strings.Contains(err.Error(), item.want) {
			t.Errorf("validation for %#v = %v, want %q", item.args, err, item.want)
		}
	}
}

// Item 384: lines alone reads from line 1; a picture is named, not refused; other binary is refused.
func TestReadFileLinesFromTheTopAndPicturesNamed384(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	read := NewReadFile(cfg.Tools.ReadFile)
	chat := &session.Session{ID: "read-384", Workspace: cfg.Workspace}
	text := ""
	for line := 1; line <= 30; line++ {
		text += fmt.Sprintf("row %d\n", line)
	}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00")
	for name, data := range map[string][]byte{"x.txt": []byte(text), "shot.png": png, "blob.bin": {0, 1, 2}} {
		if err := os.WriteFile(filepath.Join(cfg.Workspace, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := read.Call(context.Background(), chat, map[string]any{"path": "x.txt", "lines": 20})
	if err != nil || !strings.Contains(got, "row 1\n") || !strings.Contains(got, "row 20") || strings.Contains(got, "row 21") {
		t.Fatalf("lines alone: %q %v", got, err)
	}
	if got, err := read.Call(context.Background(), chat, map[string]any{"path": "shot.png"}); err != nil || got != PicturePrefix+"shot.png (29 bytes)" {
		t.Fatalf("picture: %q %v", got, err)
	}
	if _, err := read.Call(context.Background(), chat, map[string]any{"path": "blob.bin"}); err == nil || !strings.Contains(err.Error(), "binary file refused") {
		t.Fatalf("other binary: %v", err)
	}
}
