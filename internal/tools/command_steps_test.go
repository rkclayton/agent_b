package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

// The tool detail shows the same command the PowerShell process reports.
func TestTheCommandThatRunsIsTheCommandShown3dh(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell hosts")
	}
	if _, err := exec.LookPath("pwsh.exe"); err != nil {
		t.Skip("PowerShell 7 unavailable")
	}
	root := t.TempDir()
	cfg := config.Defaults(root).Shell
	cfg.Command = []string{"pwsh.exe", "-NoProfile", "-NonInteractive", "-Command"}
	chat := &session.Session{ID: "fixture", Workspace: root, Run: session.RunState{RunID: "fixture"}}
	// each command prints its own command line, as Windows started it
	const ownLine = `(Get-CimInstance Win32_Process -Filter "ProcessId=$PID").CommandLine`
	for _, tc := range []struct{ host, command, executed string }{
		{"pwsh.exe", `Write-Output one; ` + ownLine, `Write-Output one; ` + ownLine},
		{filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
			`Write-Output one && ` + ownLine,
			`Write-Output one; if ($?) { ` + ownLine + ` }`},
	} {
		if shellCommandName(tc.host) == "powershell" {
			findInstalled := powerShell7
			powerShell7 = func() string { return "" }
			t.Cleanup(func() { powerShell7 = findInstalled })
		}
		cfg.Command[0] = tc.host
		detail := NewShell(cfg).CallDetailed(t.Context(), chat, map[string]any{"command": tc.command})
		shown, _ := detail.Metadata["executed_command"].(string)
		if detail.Err != nil || shown != powerShellUTF8Output+tc.executed || !strings.Contains(detail.Content, strings.ReplaceAll(shown, `"`, `\"`)) {
			t.Fatalf("host %s, command shown %q: %v\n%s", tc.host, shown, detail.Err, detail.Content)
		}
	}
}

func TestACompoundVerificationIsNotProof37t(t *testing.T) {
	for _, test := range []struct {
		source             string
		powerShell, script bool
		want               bool
	}{
		{"go test ./...", true, false, false},
		{"Write-Output 'a; b'", true, false, false},
		{"go vet; go test", true, false, true},
		{"go test | Select-Object -Last 1", true, false, true},
		{"go vet && go test", false, false, true},
		{"go test ./...", true, true, false},
		{"go vet\ngo test", true, true, true},
		{"if ($x) { go test }", true, true, true},
	} {
		if got := compoundCommand(test.source, test.powerShell, test.script); got != test.want {
			t.Errorf("compoundCommand(%q) = %v", test.source, got)
		}
	}
	zero := int64(0)
	out := CommandOutcome{State: "exited", Exit: &zero, Purpose: "verification", Compound: true}
	if out.Passed() || out.Failed() || !strings.Contains(commandEvidenceNote(out), "unverified") {
		t.Fatalf("a compound verification counted as proof: %+v", out)
	}
	out.Purpose = "execution"
	if !out.Passed() || commandEvidenceNote(out) != "" {
		t.Fatalf("an ordinary compound command did not pass on its exit code: %+v", out)
	}
}

func TestTheCallOperatorIsNotASecondStep3dh(t *testing.T) {
	for command, compound := range map[string]bool{
		"& './check.ps1'": false, "& \"./check.ps1\"": false, "& ./check.ps1": false, "./check.ps1": false,
		"& ./a.ps1; & ./b.ps1": true, "& ./a.ps1 | Out-Null": true, "a && b": true,
	} {
		if got := compoundCommand(command, true, false); got != compound {
			t.Errorf("%s: compound = %v", command, got)
		}
	}
}
