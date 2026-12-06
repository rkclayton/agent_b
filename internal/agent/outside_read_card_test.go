package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func requireWindowsPathFixture(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("hosted self-skip: requires Windows paths and PowerShell")
	}
}

// With no service split, file tools use the operator's OS reach directly;
// command tools retain their separately governed outside-path card.
func TestOutsideReadIdentityChoiceWithNoServiceIdentity(t *testing.T) {
	requireWindowsPathFixture(t)
	workspace, outsideDir := t.TempDir(), t.TempDir()
	outside := filepath.Join(outsideDir, "win.ini")
	if err := os.WriteFile(outside, []byte("; for 16-bit app support\n[fonts]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	cfg.Shell.ServiceAccount.Enabled = false
	identity := tools.NewFileIdentity(nil)
	identity.Configure(cfg)
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	registry := tools.New(identity.Wrap(tools.NewReadFile(cfg.Tools.ReadFile)), shell, tools.NewRunScript(shell))
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: registry, cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "walk", Workspace: workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true, "shell": true, "run_script": true}, LastSeen: map[string]time.Time{}}
	read := runner.executeTool(context.Background(), s, "run", "read", "read_file", map[string]any{"path": outside})
	if !read.OK || read.OperatorOverrideAvailable || !strings.Contains(read.Content, "16-bit app support") || strings.Contains(read.Content, "operator-identity") {
		t.Fatalf("read_file should use the running identity directly: %+v", read)
	}

	calls := []struct {
		name string
		args map[string]any
	}{
		{"run_script", map[string]any{"language": "powershell", "source": `[System.IO.File]::ReadAllLines("` + outside + `")[0]`}},
		{"shell", map[string]any{"command": `[System.IO.File]::ReadAllText('` + outside + `')`}},
	}
	for index, call := range calls {
		for _, decision := range []string{"deny", "once"} {
			eventCh, unsubscribe := bus.Subscribe()
			callID := call.name + "-" + decision
			done := make(chan string, 1)
			go func() {
				outcome := runner.executeTool(context.Background(), s, "run", callID, call.name, call.args)
				done <- outcome.Content
			}()
			var asked map[string]any
			for asked == nil {
				select {
				case event := <-eventCh:
					if data, ok := event.Data.(map[string]any); ok && data["name"] == call.name+".operator_override" {
						asked = data
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("%d %s: no card was raised for a read outside the folder", index, call.name)
				}
			}
			unsubscribe()
			if err := runner.gate.Decide(s.ID, callID+":operator", decision); err != nil {
				t.Fatal(err)
			}
			content := <-done
			read := strings.Contains(content, "16-bit app support")
			if decision == "deny" && read {
				t.Fatalf("%s: declining the card still read the file: %q", call.name, content)
			}
			if decision == "once" && !read {
				t.Fatalf("%s: approving the card did not read the file once: %q", call.name, content)
			}
		}
	}
}

// v0.69.0/W12 cold review. The run_script card shows the script and says why;
// "Yes, for this chat" with no service identity holds for the chat's later
// outside reads and stores no identity grant that would wake up once the
// service identity is turned on.
func TestTheOutsideReadCardShowsTheScriptAndOnceIsOnce(t *testing.T) {
	requireWindowsPathFixture(t)
	workspace, outsideDir := t.TempDir(), t.TempDir()
	outside := filepath.Join(outsideDir, "win.ini")
	if err := os.WriteFile(outside, []byte("; for 16-bit app support\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	cfg.Shell.ServiceAccount.Enabled = false
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: tools.New(shell, tools.NewRunScript(shell)), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "review", Workspace: workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true, "run_script": true}, LastSeen: map[string]time.Time{}}
	source := `[System.IO.File]::ReadAllLines("` + outside + `")[0]`

	eventCh, unsubscribe := bus.Subscribe()
	done := make(chan string, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run", "first", "run_script", map[string]any{"language": "powershell", "source": source}).Content
	}()
	var asked map[string]any
	for asked == nil {
		select {
		case event := <-eventCh:
			if data, ok := event.Data.(map[string]any); ok && data["name"] == "run_script.operator_override" {
				asked = data
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no card for the script")
		}
	}
	unsubscribe()
	args, _ := asked["args"].(map[string]any)
	human, _ := asked["human"].(events.HumanNotice)
	if args["source"] != source || !strings.Contains(human.Happened, "outside the folder") || !strings.Contains(human.Happened, outside) {
		t.Fatalf("the card must carry the script and say why: args=%v human=%+v", args, human)
	}
	// item 34w: this card draws Always / Once / No; "for this chat" is not on it.
	if err := runner.gate.Decide(s.ID, "first:operator", "session"); err == nil {
		t.Fatal("the outside-folder card accepted a chat grant it does not offer")
	}
	if err := runner.gate.Decide(s.ID, "first:operator", "once"); err != nil {
		t.Fatal(err)
	}
	if content := <-done; !strings.Contains(content, "16-bit app support") {
		t.Fatalf("approving did not read the file: %q", content)
	}
	if runner.hasIdentityChatGrant(s.ID, "files") || runner.hasIdentityChatGrant(s.ID, "commands") || runner.hasFileGrant(s.ID, "run") {
		t.Fatal("a no-identity answer stored an identity grant")
	}

	// Once is once: the chat's next outside read asks again.
	eventCh, unsubscribe = bus.Subscribe()
	defer unsubscribe()
	second := make(chan string, 1)
	go func() {
		second <- runner.executeTool(context.Background(), s, "run", "second", "shell", map[string]any{"command": `[System.IO.File]::ReadAllText('` + outside + `')`}).Content
	}()
	for {
		select {
		case content := <-second:
			t.Fatalf("the second outside read ran without a card: %q", content)
		case event := <-eventCh:
			if data, ok := event.Data.(map[string]any); ok && data["name"] == "shell.operator_override" {
				if err := runner.gate.Decide(s.ID, "second:operator", "deny"); err != nil {
					t.Fatal(err)
				}
				<-second
				return
			}
		case <-time.After(20 * time.Second):
			t.Fatal("no card for the second outside read")
		}
	}
}

// Item 2q3 (b): s52's sequence. The card offered "folder", he answered it, and the
// script was refused because the folder could not be recorded as trusted. A yes
// is acted on: the action runs once and the reply says the folder was not kept.
func TestACardAnsweredFolderRunsItsAction2q3(t *testing.T) {
	requireWindowsPathFixture(t)
	workspace, outsideDir := t.TempDir(), t.TempDir()
	outside := filepath.Join(outsideDir, "win.ini")
	if err := os.WriteFile(outside, []byte("; for 16-bit app support\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Approval.Mode = config.ApprovalModeBoundaryOnly
	cfg.Shell.ServiceAccount.Enabled = false
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: tools.New(shell, tools.NewRunScript(shell)), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	runner.SetTrustedFolderWriter(func([]string) error { return os.ErrPermission })
	s := &session.Session{ID: "s52", Workspace: workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"run_script": true}, LastSeen: map[string]time.Time{}}
	eventCh, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	done := make(chan string, 1)
	go func() {
		done <- runner.executeTool(context.Background(), s, "run", "card", "run_script", map[string]any{"language": "powershell", "source": `[System.IO.File]::ReadAllLines("` + outside + `")[0]`}).Content
	}()
	for asked := false; !asked; {
		select {
		case event := <-eventCh:
			data, _ := event.Data.(map[string]any)
			asked = data["name"] == "run_script.operator_override"
		case <-time.After(10 * time.Second):
			t.Fatal("no card for the script")
		}
	}
	if err := runner.gate.Decide(s.ID, "card:operator", "folder"); err != nil {
		t.Fatal(err)
	}
	if content := <-done; !strings.Contains(content, "16-bit app support") {
		t.Fatalf("answering folder did not run the script: %q", content)
	}
}

// Item 2q4, CHECKS 2-4, on s51's 20:00 wildcard read: No refuses and returns; Once
// runs only that action; Always covers the folder here and in a new chat after a
// restart.
func TestTheFolderCardAlwaysOnceNo2q4(t *testing.T) {
	requireWindowsPathFixture(t)
	workspace, logs := t.TempDir(), filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil || os.WriteFile(filepath.Join(logs, "a.log"), []byte("line from a log\n"), 0o600) != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	cfg.Approval.Mode, cfg.Shell.ServiceAccount.Enabled = config.ApprovalModeBoundaryOnly, false
	command := map[string]any{"command": `Select-String -Path "` + filepath.Join(logs, "*.log") + `" -Pattern "line"`}
	ask := func(chat, callID, decision string) (string, bool) {
		shell := tools.NewShell(cfg.Shell)
		shell.Configure(cfg)
		bus := events.NewBus()
		runner := &Runner{bus: bus, tools: tools.New(shell), cfg: func() config.Config { return cfg }}
		runner.gate = NewGate(bus, runner.cfg)
		runner.SetTrustedFolderWriter(func(folders []string) error {
			cfg.Shell.TrustedFolders = append(cfg.Shell.TrustedFolders, config.TrustedFolder{Path: folders[0], Source: "card"})
			return nil
		})
		stream, stop := bus.Subscribe()
		defer stop()
		done := make(chan string, 1)
		s := &session.Session{ID: chat, Workspace: workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}, LastSeen: map[string]time.Time{}}
		go func() { done <- runner.executeTool(context.Background(), s, "run", callID, "shell", command).Content }()
		for {
			select {
			case content := <-done:
				return content, false
			case event := <-stream:
				if event.Type == events.ApprovalRequired && runner.gate.Decide(chat, callID+":operator", decision) == nil {
					return <-done, true
				}
			}
		}
	}
	for _, step := range []struct {
		chat, call, decision string
		asks, reads          bool
	}{{"c", "no", "deny", true, false}, {"c", "once", "once", true, true}, {"c", "again", "folder", true, true}, {"c", "after", "deny", false, true}, {"new", "restart", "deny", false, true}} {
		if content, asked := ask(step.chat, step.call, step.decision); asked != step.asks || strings.Contains(content, "line from a log") != step.reads {
			t.Fatalf("%s: asked=%t read=%t, want %t %t: %q", step.call, asked, !step.reads, step.asks, step.reads, content)
		}
	}
}

func TestMissingOutsidePathAsksThenRunsOrReturnsTheDecline2tc(t *testing.T) {
	requireWindowsPathFixture(t)
	workspace := t.TempDir()
	missing := filepath.Join(t.TempDir(), "absent", "fixture.txt")
	cfg := config.Defaults(workspace)
	cfg.Approval.Mode, cfg.Shell.ServiceAccount.Enabled = config.ApprovalModeBoundaryOnly, false
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: tools.New(shell, tools.NewRunScript(shell)), cfg: func() config.Config { return cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	s := &session.Session{ID: "missing-outside", Workspace: workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true, "run_script": true}, LastSeen: map[string]time.Time{}}
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"shell", map[string]any{"command": `Test-Path -LiteralPath "` + missing + `"`}},
		{"run_script", map[string]any{"language": "powershell", "source": `Write-Output (Test-Path -LiteralPath "` + missing + `")`}},
	} {
		for _, decision := range []string{"once", "deny"} {
			stream, stop := bus.Subscribe()
			callID := call.name + "-" + decision
			done := make(chan tools.CallOutcome, 1)
			go func() { done <- runner.executeTool(context.Background(), s, "run", callID, call.name, call.args) }()
			for {
				select {
				case event := <-stream:
					data, _ := event.Data.(map[string]any)
					if event.Type == events.ApprovalRequired && data["name"] == call.name+".operator_override" {
						if err := runner.gate.Decide(s.ID, callID+":operator", decision); err != nil {
							t.Fatal(err)
						}
						goto decided
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("%s %s raised no missing-path card", call.name, decision)
				}
			}
		decided:
			stop()
			outcome := <-done
			if decision == "once" && (!outcome.OK || !strings.Contains(strings.ToLower(outcome.Content), "false")) {
				t.Fatalf("%s approved missing-path command did not run: %+v", call.name, outcome)
			}
			if decision == "deny" && (outcome.OK || !strings.Contains(strings.ToLower(outcome.Content), "denied by the user")) {
				t.Fatalf("%s decline was not returned to the model: %+v", call.name, outcome)
			}
		}
	}
	after := runner.executeTool(context.Background(), s, "run", "after-decline", "shell", map[string]any{"command": "Write-Output continued-after-decline"})
	if !after.OK || !strings.Contains(after.Content, "continued-after-decline") {
		t.Fatalf("run did not continue after declined tool call: %+v", after)
	}
}
