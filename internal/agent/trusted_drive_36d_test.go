package agent

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/testdrive"
	"harness/internal/tools"
)

// trustRig runs shell commands as the folder card's tests do, keeping "Always" the way the
// settings save keeps it: the folder's real path, as normalizeTrustedFolders writes it.
type trustRig struct {
	t         *testing.T
	cfg       config.Config
	workspace string
	writer    func([]string) error
}

func newTrustRig(t *testing.T) *trustRig {
	requireWindowsPathFixture(t)
	rig := &trustRig{t: t, workspace: t.TempDir()}
	rig.cfg = config.Defaults(rig.workspace)
	rig.cfg.Approval.Mode, rig.cfg.Shell.ServiceAccount.Enabled = config.ApprovalModeBoundaryOnly, false
	rig.writer = func(folders []string) error {
		for _, folder := range folders {
			real, err := session.RealPath(folder)
			if err != nil {
				return config.NewTrustFailure("resolve", err, "")
			}
			rig.cfg.Shell.TrustedFolders = append(rig.cfg.Shell.TrustedFolders, config.TrustedFolder{Path: real, Source: "card"})
		}
		return nil
	}
	return rig
}

type trustStep struct {
	content, harnessNote string
	asked                bool
	decided              []map[string]any
}

// ask runs one command in chat with a fresh runner, as after a restart, answering a card with decision.
func (rig *trustRig) ask(chat, callID, command, decision string) trustStep {
	rig.t.Helper()
	shell := tools.NewShell(rig.cfg.Shell)
	shell.Configure(rig.cfg)
	bus := events.NewBus()
	runner := &Runner{bus: bus, tools: tools.New(shell), cfg: func() config.Config { return rig.cfg }}
	runner.gate = NewGate(bus, runner.cfg)
	runner.SetTrustedFolderWriter(rig.writer)
	stream, stop := bus.Subscribe()
	defer stop()
	done := make(chan tools.CallOutcome, 1)
	s := &session.Session{ID: chat, Workspace: rig.workspace, Run: session.RunState{Status: "running"}, ToolsEnabled: map[string]bool{"shell": true}, LastSeen: map[string]time.Time{}}
	go func() {
		done <- runner.executeTool(context.Background(), s, "run", callID, "shell", map[string]any{"command": command})
	}()
	var step trustStep
	finish := func(outcome tools.CallOutcome) trustStep {
		step.content = outcome.Content
		step.harnessNote, _ = outcome.Metadata["harness_note"].(string)
		for drained := false; !drained; {
			select {
			case event := <-stream:
				if data, ok := event.Data.(map[string]any); ok && event.Type == events.ApprovalDecided {
					step.decided = append(step.decided, data)
				}
			default:
				drained = true
			}
		}
		return step
	}
	for {
		select {
		case outcome := <-done:
			return finish(outcome)
		case event := <-stream:
			if data, ok := event.Data.(map[string]any); ok && event.Type == events.ApprovalDecided {
				step.decided = append(step.decided, data)
			}
			if event.Type == events.ApprovalRequired {
				step.asked = true
				if err := runner.gate.Decide(chat, callID+":operator", decision); err != nil {
					rig.t.Fatal(err)
				}
			}
		case <-time.After(60 * time.Second):
			rig.t.Fatalf("%s: no answer", callID)
		}
	}
}

func writeLine(t *testing.T, path, line string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil || os.WriteFile(path, []byte(line+"\n"), 0o600) != nil {
		t.Fatal(err)
	}
}

// keptAndHonoured answers Always for the first command's folder, then runs a second
// command naming another path under it in the same chat and a third in a new chat
// after a restart: neither asks.
func keptAndHonoured(t *testing.T, rig *trustRig, first, firstReads, second, secondReads string) {
	t.Helper()
	step := rig.ask("chat", "first", first, "folder")
	if !step.asked || !strings.Contains(step.content, firstReads) {
		t.Fatalf("first: asked=%t content=%q", step.asked, step.content)
	}
	if strings.Contains(step.harnessNote, "not kept") || len(rig.cfg.Shell.TrustedFolders) != 1 {
		t.Fatalf("Always was not kept: note=%q trusted=%d", step.harnessNote, len(rig.cfg.Shell.TrustedFolders))
	}
	for _, again := range []struct{ chat, call string }{{"chat", "same-chat"}, {"new-chat", "after-restart"}} {
		step = rig.ask(again.chat, again.call, second, "deny")
		if step.asked || !strings.Contains(step.content, secondReads) {
			t.Fatalf("%s: asked=%t content=%q", again.call, step.asked, step.content)
		}
	}
}

// Item 36d check 2: "Always" for a drive's root is kept, and nothing under it asks again,
// in this chat or another after a restart — a mapped network drive's root and a local
// (substituted) drive's root.
func TestAlwaysForAMappedNetworkDriveRootIsNotAskedAgain36d(t *testing.T) {
	rig := newTrustRig(t)
	folder := t.TempDir()
	writeLine(t, filepath.Join(folder, "a.log"), "line at the root")
	writeLine(t, filepath.Join(folder, "deeper", "b.log"), "line further down")
	// the drive's root is a folder of this test's own, reached over the loopback share
	drive := testdrive.Network(t, testdrive.UnderShare(folder))
	keptAndHonoured(t, rig, `Get-Content -LiteralPath "`+drive+`a.log"`, "line at the root",
		`Get-Content -LiteralPath "`+drive+`deeper\b.log"`, "line further down")
}

func TestAlwaysForALocalDriveRootIsNotAskedAgain36d(t *testing.T) {
	rig := newTrustRig(t)
	folder := t.TempDir()
	writeLine(t, filepath.Join(folder, "a.log"), "line at the root")
	writeLine(t, filepath.Join(folder, "deeper", "b.log"), "line further down")
	drive := testdrive.Subst(t, folder)
	keptAndHonoured(t, rig, `Get-Content -LiteralPath "`+drive+`a.log"`, "line at the root",
		`Get-Content -LiteralPath "`+drive+`deeper\b.log"`, "line further down")
}

// Item 36d check 3: a folder under a mapped drive and a UNC path are each kept and honoured.
func TestAlwaysForAFolderUnderAMappedDriveIsKept36d(t *testing.T) {
	rig := newTrustRig(t)
	folder := filepath.Join(t.TempDir(), "reports")
	writeLine(t, filepath.Join(folder, "a.txt"), "first report")
	writeLine(t, filepath.Join(folder, "later", "b.txt"), "second report")
	drive := testdrive.Network(t, testdrive.LoopbackShare)
	under := drive + strings.TrimPrefix(testdrive.UnderShare(folder), testdrive.LoopbackShare+`\`)
	keptAndHonoured(t, rig, `Get-Content -LiteralPath "`+under+`\a.txt"`, "first report",
		`Get-Content -LiteralPath "`+under+`\later\b.txt"`, "second report")
}

func TestAlwaysForAUNCPathIsKept36d(t *testing.T) {
	rig := newTrustRig(t)
	if _, err := os.Stat(testdrive.LoopbackShare + `\`); err != nil {
		t.Skipf("the loopback share is not reachable here: %v", err)
	}
	folder := filepath.Join(t.TempDir(), "shared")
	writeLine(t, filepath.Join(folder, "a.txt"), "over the share")
	writeLine(t, filepath.Join(folder, "more", "b.txt"), "still over the share")
	unc := testdrive.UnderShare(folder)
	keptAndHonoured(t, rig, `Get-Content -LiteralPath "`+unc+`\a.txt"`, "over the share",
		`Get-Content -LiteralPath "`+unc+`\more\b.txt"`, "still over the share")
}

// Item 36d check 5: when the save fails because the settings file is read-only, the run goes
// on once, the card's line gives the reason and the next step, and the journal has the class.
func TestAFolderThatCannotBeKeptSaysWhyAndTheRunGoesOn36d(t *testing.T) {
	rig := newTrustRig(t)
	settings := filepath.Join(t.TempDir(), "harness.json")
	writeLine(t, settings, "{}")
	if err := os.Chmod(settings, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(settings, 0o600) })
	rig.writer = func([]string) error {
		return config.NewTrustFailure("save", &fs.PathError{Op: "open", Path: settings, Err: accessDenied36d}, settings)
	}
	folder := t.TempDir()
	writeLine(t, filepath.Join(folder, "a.log"), "read once anyway")
	command := `Get-Content -LiteralPath "` + filepath.Join(folder, "a.log") + `"`
	step := rig.ask("chat", "kept", command, "folder")
	if !step.asked || !strings.Contains(step.content, "read once anyway") {
		t.Fatalf("the run did not go on once: asked=%t content=%q", step.asked, step.content)
	}
	var record map[string]any
	for _, decided := range step.decided {
		if decided["decision"] == "folder_not_kept" {
			record = decided
		}
	}
	if record == nil || record["trust_step"] != "save" || record["trust_failure"] != "read_only" || record["call_id"] != "kept:operator" {
		t.Fatalf("journal record = %v (all %v)", record, step.decided)
	}
	reason, _ := record["reason"].(string)
	if !strings.HasPrefix(reason, "not kept as trusted ("+strings.TrimSuffix(accessDenied36d.Error(), ".")+")") || !strings.Contains(reason, "clear the settings file's read-only flag, then choose Always again") {
		t.Fatalf("reason = %q", reason)
	}
	if !strings.Contains(step.harnessNote, reason) {
		t.Fatalf("harness note %q does not carry the reason", step.harnessNote)
	}
	if again := rig.ask("chat", "again", command, "deny"); !again.asked {
		t.Fatal("a folder that was not kept was trusted anyway")
	}
}
