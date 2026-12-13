package tools

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

func TestCompoundStatusSurvivesPipesRedirectsAndOutputLoss37t(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell hosts")
	}
	const early = `cmd.exe /d /c 'echo failed native fixture & exit /b 1' | Select-Object -Last 1`
	const filler = `cmd.exe /d /c 'for /L %i in (1,1,96) do @echo FAIL is plain text'`
	const last = `cmd.exe /d /c 'echo final successful fixture & exit /b 0' > $null`
	command := early + "; " + filler + "; " + last
	root := t.TempDir()
	chat := &session.Session{ID: "fixture", Workspace: root, Run: session.RunState{RunID: "fixture"}}
	cfg := config.Defaults(root).Shell
	cfg.MaxOutputLinesHead, cfg.MaxOutputLinesTail = 1, 1
	shell := NewShell(cfg)
	check := func(t *testing.T, detail CallDetail) {
		t.Helper()
		outcome, _ := detail.Metadata["command_outcome"].(CommandOutcome)
		steps := outcome.Steps
		if detail.Err != nil || outcome.Passed() || !outcome.Failed() || outcome.Exit == nil || *outcome.Exit != 0 || steps == nil || steps.Status != "mixed" || steps.Observed != 2 || steps.FirstFailed != 1 || steps.FirstExit == nil || *steps.FirstExit != 1 || outcome.Verification != nil {
			t.Fatalf("outcome = %+v, steps = %+v, error %v, content %q", outcome, steps, detail.Err, detail.Content)
		}
		if !strings.Contains(detail.Content, "Step 1 failed (native exit 1)") || strings.Contains(detail.Content, "\x1e") {
			t.Fatalf("model content = %q", detail.Content)
		}
	}
	t.Run("shell", func(t *testing.T) {
		check(t, shell.CallDetailed(t.Context(), chat, map[string]any{"command": command, "intent": "verification"}))
	})
	t.Run("script", func(t *testing.T) {
		check(t, NewRunScript(shell).CallDetailed(t.Context(), chat, map[string]any{"language": "powershell", "source": strings.Join([]string{early, filler, last}, "\n"), "intent": "verification"}))
	})
	t.Run("process", func(t *testing.T) {
		process := NewProcess(shell)
		t.Cleanup(process.KillAll)
		start := process.CallDetailed(t.Context(), chat, map[string]any{"action": "start", "command": command, "intent": "verification"})
		outcome, ok := start.Metadata["command_outcome"].(CommandOutcome)
		if start.Err != nil || !ok || outcome.ID == "" {
			t.Fatalf("launch: %+v", start)
		}
		check(t, process.CallDetailed(t.Context(), chat, map[string]any{"action": "wait", "id": outcome.ID}))
	})
	for _, host := range []string{"powershell.exe", "pwsh.exe"} {
		t.Run(host, func(t *testing.T) {
			path, err := exec.LookPath(host)
			if err != nil {
				t.Skip("PowerShell host unavailable")
			}
			output := newLockedBuffer(t.Context())
			instrumented, capture := prepareCommandSteps(command, true, true, false)
			output.steps = capture
			proc, err := startHarnessProcess(path, []string{"-NoProfile", "-NonInteractive", "-Command", instrumented}, root, output)
			if err != nil {
				t.Fatal(err)
			}
			detail := waitShellProcess(t.Context(), proc, false, 30, cfg, output)
			annotateCommandOutcome(&detail, chat, map[string]any{"intent": "verification"}, command, root, "", nil)
			check(t, detail)
		})
	}
	t.Run("handled failure and ordinary output", func(t *testing.T) {
		command := `try { throw 'handled' } catch { Write-Output 'FAIL is plain text' }; Write-Output 'done'`
		detail := shell.CallDetailed(t.Context(), chat, map[string]any{"command": command, "intent": "verification"})
		outcome, _ := detail.Metadata["command_outcome"].(CommandOutcome)
		if detail.Err != nil || outcome.Failed() || outcome.Passed() || outcome.Steps == nil || outcome.Steps.Status != "unknown" || !strings.Contains(detail.Content, "FAIL is plain text") {
			t.Fatalf("handled failure became execution failure or proof: %+v", detail)
		}
		detail = shell.CallDetailed(t.Context(), chat, map[string]any{"command": `cmd.exe /d /c 'echo FAIL is plain text'; cmd.exe /d /c 'exit /b 0'`, "intent": "verification"})
		outcome, _ = detail.Metadata["command_outcome"].(CommandOutcome)
		if detail.Err != nil || !outcome.Passed() || outcome.Steps == nil || outcome.Steps.Status != "observed" {
			t.Fatalf("ordinary text changed command status: %+v", detail)
		}
	})
}

func TestStepFramesSplitAcrossWritesAndSurviveRingWrap37t(t *testing.T) {
	output := newProcessWindow(processOutputLimit)
	output.steps = &commandStepCapture{prefix: []byte("\x1eprivate:"), expected: 1, finalSimple: true}
	for _, chunk := range []string{"ordinary\x1epr", "ivate:1:1:", "19\x1f", strings.Repeat("x", processOutputLimit+64), "tail"} {
		if n, err := output.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("write consumed %d of %d: %v", n, len(chunk), err)
		}
	}
	outcome := CommandOutcome{State: "exited"}
	commandExit(&outcome, 0)
	steps := output.commandSteps(outcome)
	retained := output.String()
	if steps.Status != "mixed" || steps.FirstExit == nil || *steps.FirstExit != 19 || retained != strings.Repeat("x", processOutputLimit-4)+"tail" {
		t.Fatalf("steps=%+v retained=%d", steps, len(retained))
	}
	t.Logf("retained %d bytes with earlier step status intact", len(retained))
}
