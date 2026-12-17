package tools

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/hostplatform"
	"harness/internal/session"
)

func TestPowerShellTextRoundTripAndExplicitFileEncoding(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell transport fixture")
	}
	legacyHost := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(legacyHost); err != nil {
		t.Fatal(err)
	}
	newerHost := powerShell7()
	original := powerShell7
	t.Cleanup(func() { powerShell7 = original })
	powerShell7 = func() string { return "" }
	for _, executable := range []string{legacyHost, newerHost} {
		if executable == "" {
			continue
		}
		t.Run(filepath.Base(executable), func(t *testing.T) {
			root := t.TempDir()
			cfg := config.Defaults(root)
			cfg.Shell.Command = []string{executable, "-NoProfile", "-NonInteractive", "-Command"}
			cfg.Shell.OperatorContext = true
			shell := NewShell(cfg.Shell)
			item := &session.Session{ID: "encoding", Workspace: root}
			result := shell.CallDetailed(t.Context(), item, map[string]any{"command": "'café 東京'"})
			if result.Err != nil || !strings.Contains(result.Content, "café 東京") {
				t.Fatalf("shell output: %+v", result)
			}
			source := "Set-Content .\\utf8.txt 'café 東京' -Encoding UTF8\n" +
				"Add-Content .\\utf8.txt '追加'\n" +
				"Set-Content .\\legacy.txt 'LEGACY' -Encoding Unicode\n" +
				"[IO.File]::WriteAllBytes((Join-Path $pwd 'binary.dat'), [byte[]](0, 255, 1))\n" +
				"Get-Content .\\utf8.txt -Encoding UTF8"
			result = NewRunScript(shell).CallDetailed(t.Context(), item, map[string]any{"language": "powershell", "source": source})
			if result.Err != nil || !strings.Contains(result.Content, "café 東京\n追加") {
				t.Fatalf("script output: %+v", result)
			}
			for path, want := range map[string]string{"utf8.txt": "café 東京\r\n追加\r\n", "legacy.txt": "\xff\xfeL\x00E\x00G\x00A\x00C\x00Y\x00\r\x00\n\x00", "binary.dat": "\x00\xff\x01"} {
				if path == "utf8.txt" && executable == legacyHost {
					want = "\xef\xbb\xbf" + want
				}
				body, err := os.ReadFile(filepath.Join(root, path))
				if err != nil || string(body) != want {
					t.Fatalf("%s bytes %x, want %x, err=%v", path, body, want, err)
				}
			}
		})
	}
}

func TestRunScriptCapabilitySuiteUsesStdinAndExactPowerShellContract(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = true
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	shell.SetCredentialStore(presentShellCredential{})
	var executable string
	var argv []string
	var input []byte
	shell.startServiceInput = func(gotExecutable string, gotArgv []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, gotInput []byte, _ *lockedBuffer) (runningShellProcess, error) {
		executable, argv, input = gotExecutable, append([]string(nil), gotArgv...), append([]byte(nil), gotInput...)
		return completedShellProcess{}, nil
	}
	tool := NewRunScript(shell)
	source := "$values = 1..3\n$values | ForEach-Object { $_ * 2 }"
	if !hostplatform.Desktop {
		source = "for value in 1 2 3; do\n  echo $((value * 2))\ndone\n"
	}
	detail := tool.CallDetailed(context.Background(), &session.Session{ID: "test", Workspace: root}, map[string]any{"language": hostplatform.ScriptLanguage, "source": source})
	if detail.Err != nil {
		t.Fatal(detail.Err)
	}
	// Item 2gb (v1.0.1): powershell source runs in the interpreter the shell
	// tool resolves — PowerShell 7 where the host has one — with the same
	// stdin contract.
	wantArgv := []string{"-NoProfile", "-NonInteractive", "-Command", powerShellUTF8Output + powerShellUTF8Stdin}
	if !hostplatform.Desktop {
		wantArgv = []string{"-s"}
	}
	if executable != shellHostFor(cfg.Shell).Executable || !reflect.DeepEqual(argv, wantArgv) || string(input) != source {
		t.Fatalf("process=%q argv=%v input=%q", executable, argv, input)
	}
	for _, forbidden := range []string{"-File", "-EncodedCommand"} {
		if strings.Contains(strings.Join(argv, " "), forbidden) {
			t.Fatalf("argv contains %s: %v", forbidden, argv)
		}
	}
}

func TestRunScriptPowerShellRunsWholeMultilineSource2pa(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell contract is Windows-specific")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.OperatorContext = true
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	tool := NewRunScript(shell)
	item := &session.Session{ID: "test", Workspace: root}
	fixtures := []struct {
		name, source, want string
	}{
		{"foreach block", "$sum = 0\nforeach ($n in 1..3) {\n  $sum += $n\n}\nWrite-Output \"sum=$sum\"", "sum=6"},
		{"array expression", "$values = @(\n  'north'\n  'south'\n)\n$values | ForEach-Object { Write-Output $_ }", "north\nsouth"},
		{"hashtable", "$value = @{\n  bird = 'heron'\n  count = 2\n}\nWrite-Output \"$($value.bird):$($value.count)\"", "heron:2"},
		{"here string", "$text = @'\nfirst\nsecond\n'@\nWrite-Output $text", "first\nsecond"},
		{"continued pipeline", "1..3 |\n  ForEach-Object { $_ * 2 } |\n  ForEach-Object { Write-Output \"n=$_\" }", "n=2\nn=4\nn=6"},
		{"function then call", "function Get-FixtureValue {\n  return 'called'\n}\nWrite-Output (Get-FixtureValue)", "called"},
		{"statement after block", "if ($true) {\n  Write-Output 'inside'\n}\nWrite-Output 'after'", "inside\nafter"},
		{"empty result", "$value = 42", ""},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			detail := tool.CallDetailed(context.Background(), item, map[string]any{"language": "powershell", "source": fixture.source})
			if detail.Err != nil {
				t.Fatal(detail.Err)
			}
			want := "exit=0\n" + fixture.want
			if fixture.want == "" {
				want = "exit=0, no output"
			}
			if got := strings.ReplaceAll(detail.Content, "\r\n", "\n"); got != want {
				t.Fatalf("result=%q, want %q", got, want)
			}
		})
	}
}

func TestRunScriptCapabilitySuiteSelectsInterpreterStdin(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = true
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	shell.SetCredentialStore(presentShellCredential{})
	var calls []string
	shell.startServiceInput = func(executable string, argv []string, _ string, _ []string, _ config.ShellServiceAccount, _ []byte, input []byte, _ *lockedBuffer) (runningShellProcess, error) {
		calls = append(calls, executable+" "+strings.Join(argv, " ")+" :: "+string(input))
		return completedShellProcess{}, nil
	}
	tool := NewRunScript(shell)
	item := &session.Session{ID: "test", Workspace: root}
	if !hostplatform.Desktop {
		interpreters := t.TempDir()
		for _, name := range []string{"python3", "node"} {
			if err := os.WriteFile(filepath.Join(interpreters, name), []byte("#!/bin/sh\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", interpreters+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for language, source := range map[string]string{"python": "print(6 * 7)", "node": "console.log(6 * 7)"} {
		if detail := tool.CallDetailed(context.Background(), item, map[string]any{"language": language, "source": source}); detail.Err != nil {
			t.Errorf("%s: %v", language, detail.Err)
		}
	}
	for _, call := range calls {
		if !strings.Contains(call, " - :: ") {
			t.Fatalf("interpreter did not receive stdin marker: %q", call)
		}
	}
}

func TestRunScriptAcceptsSixHundredKiBSource2vf(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell fixture")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = false
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	source := "Write-Output ok\n#" + strings.Repeat("x", 600<<10)
	detail := NewRunScript(shell).CallDetailed(context.Background(), testSession(root, "large-script", "Large script"), map[string]any{"language": "powershell", "source": source})
	if detail.Err != nil || strings.Contains(detail.Content, "512 KB") {
		t.Fatalf("600 KiB script was refused: %+v", detail)
	}
}
