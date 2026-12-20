package tools

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/quietproc"
	"harness/internal/session"
)

func TestCommandTimeLimitDefaultAndCeiling33e(t *testing.T) {
	limits := config.Defaults(t.TempDir()).Shell
	if got := commandTimeout(nil, limits); got != 120 {
		t.Errorf("omitted command time limit = %d, want 120", got)
	}
	if got := commandTimeout(1800, limits); got != 1200 {
		t.Errorf("30 minute request = %d seconds, want 1200", got)
	}
}

func TestGitMissingAndStoredSignIn2yp(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "empty-config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	setup := exec.Command("git", "init", "--initial-branch=main", root)
	quietproc.Quiet(setup)
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	cfg := config.Defaults(root)
	if runtime.GOOS != "windows" {
		cfg.Shell.Command = []string{"sh", "-c"}
	}
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	item := &session.Session{ID: "fixture", Workspace: root}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	// This includes starting the shell and Git on a loaded race-test runner.
	// The guidance must still arrive before the command deadline, not from it.
	const fixtureTimeout = 15
	call := func(command string) CallDetail {
		return shell.CallDetailed(context.Background(), item, map[string]any{"command": command, "timeout_s": fixtureTimeout})
	}
	commit := call("git -c user.name=someone -c user.email=someone@example.org -c commit.gpgsign=false -c core.hooksPath=" + quote(root) + " commit --allow-empty -m Fixture")
	if commit.Err != nil || !strings.Contains(commit.Content, "exit=0") {
		t.Fatalf("local commit: %+v", commit)
	}
	var received atomic.Bool
	packet := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "someone" || password != "fixture-password" {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			w.Header().Set("Content-Type", "application/x-git-receive-pack-advertisement")
			fmt.Fprint(w, packet("# service=git-receive-pack\n")+"0000"+packet(strings.Repeat("0", 40)+" capabilities^{}\x00report-status\n")+"0000")
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		received.Store(strings.Contains(string(body), "PACK") && strings.Contains(string(body), "refs/heads/main"))
		w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		fmt.Fprint(w, packet("unpack ok\n")+packet("ok refs/heads/main\n")+"0000")
	}))
	defer server.Close()
	ca := filepath.Join(root, "fixture-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	prefix := "git -c http.sslCAInfo=" + quote(ca) + " -c credential.helper= "
	if runtime.GOOS == "windows" {
		prefix += "-c http.sslBackend=openssl "
	}
	const guidance = "git needs a sign-in on this computer: sign in once from your own terminal"
	for _, verb := range []string{"push", "pull", "fetch", "clone"} {
		command := prefix + verb + " " + quote(server.URL+"/repo.git")
		if verb == "push" {
			command += " main"
		}
		if verb == "clone" {
			command += " " + quote(filepath.Join(root, "clone"))
		}
		start := time.Now()
		result := call(command)
		if result.Err == nil || !strings.Contains(result.Err.Error(), guidance) || time.Since(start) >= fixtureTimeout*time.Second {
			t.Fatalf("%s: %v elapsed=%v", verb, result.Err, time.Since(start))
		}
	}
	credentials := filepath.Join(root, "credentials")
	if err := os.WriteFile(credentials, []byte(strings.Replace(server.URL, "https://", "https://someone:fixture-password@", 1)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	helper := "store --file=\"" + filepath.ToSlash(credentials) + "\""
	result := call(prefix + "-c credential.helper=" + quote(helper) + " push " + quote(server.URL+"/repo.git") + " main")
	if result.Err != nil || !received.Load() || strings.Contains(result.Content, guidance) {
		t.Fatalf("stored sign-in push: %+v received=%v", result, received.Load())
	}
	ordinary := call("git rev-parse --verify nonexistent")
	if ordinary.Err == nil || strings.Contains(ordinary.Err.Error(), guidance) {
		t.Fatalf("ordinary git error: %+v", ordinary)
	}
}

func TestDenyListMatchesCommandPositions2ss(t *testing.T) {
	entries := []string{"rm -rf /", "format ", "diskpart", "shutdown", `Remove-Item -Recurse -Force C:\`}
	allowed := []string{`git branch --sort=-committerdate --format '%(refname)'`, `git log --format=oneline`, `Get-Date -Format o`, `Write-Output 'shutdown'`, `echo "format D:"`, `echo diskpart`, `Write-Output "Remove-Item -Recurse -Force C:\\"`, `rm -rf /tmp`, `Write-Output --format value`}
	for _, source := range allowed {
		if got := deniedCommand(source, entries); got != "" {
			t.Errorf("%q matched %q", source, got)
		}
	}
	blocked := []string{`format D:`, `diskpart`, `shutdown /s`, `shutdown.exe /s`, `rm -rf /`, `Remove-Item -Recurse -Force C:\`, `echo ok | shutdown`, `echo ok; diskpart`, `echo ok && format D:`, `& shutdown`}
	for _, source := range blocked {
		if got := deniedCommand(source, entries); got == "" {
			t.Errorf("%q was allowed", source)
		}
	}
}

type presentShellCredential struct{}

func (presentShellCredential) Read() ([]byte, error) { return []byte{1, 2, 3}, nil }

type completedShellProcess struct{}

func (completedShellProcess) Wait() (int, error) { return 0, nil }
func (completedShellProcess) KillTree()          {}

type exitedShellProcess struct{ code int }

func (p exitedShellProcess) Wait() (int, error) { return p.code, nil }
func (exitedShellProcess) KillTree()            {}

func TestShellDescriptionNamesConfiguredDialect(t *testing.T) {
	shell := NewShell(config.Shell{Command: []string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`}})
	// Item 2gb (v1.0.1): a configured Windows PowerShell resolves to PowerShell 7
	// where the host has one, and the description names whichever it runs.
	want := "Windows PowerShell 5.1: `&&` and `||` are rewritten to `; if ($?) { … }` at the top level, so they work; everything else is 5.1 syntax."
	if powerShell7() != "" {
		want = "PowerShell 7: `&&` and `||` work."
	}
	if got := shell.Description(); !strings.Contains(got, want) || strings.Contains(got, "$env:AGENTB_EXE browser") != (runtime.GOOS == "windows") {
		t.Fatalf("PowerShell description = %q", got)
	}

	shell.Configure(config.Config{Shell: config.Shell{Command: []string{"bash", "-c"}}})
	if got := shell.Description(); !strings.Contains(got, "Use bash syntax.") || strings.Contains(got, "$env:AGENTB_EXE browser") != (runtime.GOOS == "windows") {
		t.Fatalf("configured description = %q", got)
	}
}

func canonicalExecutable(t *testing.T, value string) string {
	t.Helper()
	absolute, err := filepath.Abs(value)
	if err != nil {
		t.Fatal(err)
	}
	if evaluated, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = evaluated
	}
	return filepath.Clean(absolute)
}

func TestSavedSandboxKeysAreDroppedAndShellRunsOnHost30n(t *testing.T) {
	root := t.TempDir()
	raw, err := json.Marshal(config.Defaults(root))
	if err != nil {
		t.Fatal(err)
	}
	var shaped map[string]any
	if err := json.Unmarshal(raw, &shaped); err != nil {
		t.Fatal(err)
	}
	shaped["sandbox"] = map[string]any{"enabled": true, "workspaces": map[string]any{root: true}}
	path := filepath.Join(root, "harness.json")
	raw, _ = json.Marshal(shaped)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, _, err := config.Load(path)
	if err != nil {
		t.Fatalf("an install that had the sandbox on did not load: %v", err)
	}
	if len(loaded.LoadNotices) != 0 {
		t.Fatalf("an install that had the sandbox on loaded with notices: %v", loaded.LoadNotices)
	}
	if err := loaded.Save(path); err != nil {
		t.Fatal(err)
	}
	if saved, _ := os.ReadFile(path); strings.Contains(string(saved), `"sandbox"`) {
		t.Fatalf("the sandbox keys survived a save: %s", saved)
	}
	command := "printf host-ok"
	if runtime.GOOS == "windows" {
		command = "Write-Output host-ok"
	} else {
		loaded.Shell.Command = []string{"sh", "-c"}
	}
	shell := NewShell(loaded.Shell)
	shell.Configure(*loaded)
	item := &session.Session{ID: "upgrade", Workspace: root, ToolsEnabled: map[string]bool{"shell": true}}
	outcome := New(shell).CallDetailed(context.Background(), item, "shell", map[string]any{"command": command})
	if !outcome.OK || !strings.Contains(outcome.Content, "host-ok") || outcome.OperatorOverrideReason != "" || outcome.Metadata["target"] != nil {
		t.Fatalf("the first command after the upgrade did not run on the host: %+v", outcome)
	}
}

func TestShellNonzeroExitIsFailureAndIncludesStderr(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root).Shell

	command := "printf stderr-marker >&2; exit 7"
	if runtime.GOOS == "windows" {
		command = "[Console]::Error.WriteLine('stderr-marker'); exit 7"
	} else {
		cfg.Command = []string{"sh", "-c"}
	}
	registry := New(NewShell(cfg))
	item := &session.Session{ID: "test", Workspace: root, ToolsEnabled: map[string]bool{"shell": true}}
	outcome := registry.CallDetailed(context.Background(), item, "shell", map[string]any{"command": command})
	if outcome.OK || !strings.HasPrefix(outcome.Content, "error: command failed\nexit=7") || !strings.Contains(outcome.Content, "stderr-marker") {
		t.Fatalf("nonzero shell outcome=%+v", outcome)
	}
}

func TestShellStreamsLatestOutputLine2qf(t *testing.T) {
	requireWindowsPathFixture(t)
	root := t.TempDir()
	cfg := config.Defaults(root).Shell

	command := "for i in $(seq 1 12); do printf 'line-%s\\n' \"$i\"; sleep 5; done"
	if runtime.GOOS == "windows" {
		command = "1..12 | ForEach-Object { Write-Output ('line-' + $_); Start-Sleep -Seconds 5 }"
	}
	type observed struct {
		line string
		at   time.Time
	}
	var mu sync.Mutex
	seen := []observed{}
	ctx := WithOutputObserver(context.Background(), func(line string) { mu.Lock(); seen = append(seen, observed{line: line, at: time.Now()}); mu.Unlock() })
	if _, err := NewShell(cfg).Call(ctx, &session.Session{ID: "test", Workspace: root}, map[string]any{"command": command, "timeout_s": 90}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	full := []observed{}
	for _, item := range seen {
		if strings.HasPrefix(item.line, "line-") && (len(full) == 0 || item.line != full[len(full)-1].line) {
			full = append(full, item)
		}
	}
	if len(full) != 12 || full[len(full)-1].line != "line-12" {
		t.Fatalf("streamed lines=%v", seen)
	}
	for index := 1; index < len(full); index++ {
		if gap := full[index].at.Sub(full[index-1].at); gap < 4*time.Second || gap > 6*time.Second {
			t.Fatalf("line %d delivery gap=%s", index+1, gap)
		}
	}
}

func quotePowerShellTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func TestShellFileRoutingCompoundAllowed(t *testing.T) {
	requireWindowsPathFixture(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "route.txt"), []byte("ROUTE_OK\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root).Shell
	command := "find . | wc -l"
	if runtime.GOOS == "windows" {
		command = "Get-ChildItem . | ForEach-Object { $_.Name }"
	}
	got, err := NewShell(cfg).Call(context.Background(), &session.Session{ID: "test", Workspace: root}, map[string]any{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, `"refused":true`) {
		t.Fatalf("compound command was refused: %s", got)
	}
}

func TestContextScaledShellCalls2yg(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root).Shell

	command := "1..500 | ForEach-Object { 'line-'+$_ }"
	if runtime.GOOS != "windows" {
		cfg.Command = []string{"sh", "-c"}
		command = "i=1; while [ $i -le 500 ]; do echo line-$i; i=$((i+1)); done"
	}
	for _, window := range []int{0, 16384, 32768, 131072} {
		for _, override := range []bool{false, true} {
			c := cfg
			head, tail := 60, 40
			if window > 32768 {
				head, tail = 240, 160
			}
			if override {
				c.MaxOutputLinesHead, c.MaxOutputLinesTail = 3, 2
				head, tail = 3, 2
			}
			s := &session.Session{Workspace: root, Budget: events.Budget{NCtx: window}}
			result, err := NewShell(c).Call(context.Background(), s, map[string]any{"command": command})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result, fmt.Sprintf("line-%d\n[… %d lines omitted …]\nline-%d", head, 500-head-tail, 501-tail)) {
				t.Fatalf("window=%d override=%t output=%s", window, override, result)
			}
		}
	}
}

func TestToolsUseStartingUser3ba(t *testing.T) {
	root := t.TempDir()
	command := exec.Command("whoami")
	quietproc.Quiet(command)
	expected, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	shell := NewShell(cfg.Shell)
	result, err := shell.Call(t.Context(), &session.Session{Workspace: root}, map[string]any{"command": "whoami"})
	if err != nil || !strings.Contains(strings.ToLower(result), strings.ToLower(strings.TrimSpace(string(expected)))) {
		t.Fatalf("tool identity differs from the starting process: err=%v", err)
	}
}
