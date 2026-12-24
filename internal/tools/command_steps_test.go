package tools

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

// The PowerShell that runs is the PowerShell the card shows: the only thing before it is
// the fixed line that makes the console write UTF-8.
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
	for _, command := range []string{
		`cmd.exe /d /c 'exit /b 0'; cmd.exe /d /c 'exit /b 0'; ` + ownLine,
		`cmd.exe /d /c 'echo one' | Select-Object -Last 1; ` + ownLine,
	} {
		detail := NewShell(cfg).CallDetailed(t.Context(), chat, map[string]any{"command": command})
		want := strings.ReplaceAll(powerShellUTF8Output+command, `"`, `\"`)
		if detail.Err != nil || !strings.Contains(strings.ReplaceAll(detail.Content, "\r\n", "\n"), want) {
			t.Fatalf("ran something else than %q: %v\n%s", command, detail.Err, detail.Content)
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
