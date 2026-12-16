package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const pythonSyntax = `import sys
try:
    compile(sys.stdin.buffer.read(), '<input>', 'exec')
except (SyntaxError, ValueError) as error:
    print('line {}: {}'.format(getattr(error, 'lineno', None) or 1, getattr(error, 'msg', str(error))))
    sys.exit(1)
`

const powerShellSyntax = `[Console]::InputEncoding = [Text.UTF8Encoding]::new($false); ` +
	`$tokens = $null; $issues = $null; ` +
	`$null = [System.Management.Automation.Language.Parser]::ParseInput([Console]::In.ReadToEnd(), [ref]$tokens, [ref]$issues); ` +
	`if ($issues.Count -gt 0) { [Console]::WriteLine(('line {0}: {1}' -f $issues[0].Extent.StartLineNumber, $issues[0].Message)); exit 1 }`

func syntaxCheck(ctx context.Context, shell *Shell, resolved, display string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(resolved))
	if ext == "" {
		return "syntax check: none for files without an extension"
	}
	none := "syntax check: none for " + ext
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	var problem error
	switch ext {
	case ".json":
		if !json.Valid(data) {
			var value any
			problem = json.Unmarshal(data, &value)
		}
	case ".go":
		_, problem = parser.ParseFile(token.NewFileSet(), display, data, parser.AllErrors)
	case ".py", ".js", ".mjs", ".ps1":
		return interpreterSyntaxCheck(ctx, shell, ext, resolved, display, data, none)
	default:
		return none
	}
	language := strings.TrimPrefix(ext, ".")
	if problem != nil {
		return syntaxFailure(language, boundedDiagnostic(problem.Error(), resolved, display))
	}
	return "syntax check: passed (" + language + ")"
}

func syntaxFailure(language, message string) string {
	return "syntax check: failed (" + language + "): " + message
}

type syntaxOutput struct{ buffer bytes.Buffer }

func (out *syntaxOutput) Write(data []byte) (int, error) {
	if remaining := 4096 - out.buffer.Len(); remaining > 0 {
		_, _ = out.buffer.Write(data[:min(remaining, len(data))])
	}
	return len(data), nil
}

func interpreterSyntaxCheck(ctx context.Context, shell *Shell, ext, resolved, display string, data []byte, none string) string {
	var language, executable string
	var arguments []string
	switch ext {
	case ".py":
		language = "python"
		executable, _ = usableInterpreter("python")
		arguments = []string{"-I", "-S", "-B", "-c", pythonSyntax}
	case ".js", ".mjs":
		language = "javascript"
		executable, _ = usableInterpreter("node")
		arguments = []string{"--check", "--", resolved}
	case ".ps1":
		language = "powershell"
		host := resolveShellHost([]string{"powershell"})
		if shell != nil {
			host = shellHostFor(shell.config())
		}
		if host.Version != "" {
			executable, _ = exec.LookPath(host.Executable)
		}
		arguments = []string{"-NoProfile", "-NonInteractive", "-Command", powerShellUTF8Output + powerShellSyntax}
	}
	if !filepath.IsAbs(executable) || unusableInterpreter(executable) != "" {
		return none + " (" + language + " interpreter unavailable)"
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, arguments...)
	setupProcess(cmd)
	cmd.WaitDelay = 250 * time.Millisecond
	if language != "javascript" {
		cmd.Stdin = bytes.NewReader(data)
	} else {
		// NODE_OPTIONS can pre-load modules even for --check.
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if !strings.EqualFold(key, "NODE_OPTIONS") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
	}
	var output syntaxOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	if ctx.Err() != nil {
		return none + " (" + language + " check interrupted)"
	}
	if err == nil {
		return "syntax check: passed (" + language + ")"
	}
	lines := strings.Split(strings.TrimSpace(output.buffer.String()), "\n")
	message := strings.TrimSpace(lines[0])
	if language == "javascript" {
		for _, line := range lines[1:] {
			if detail := strings.TrimSpace(line); strings.HasPrefix(detail, "SyntaxError:") {
				message += ": " + detail
				break
			}
		}
	}
	if message == "" {
		return fmt.Sprintf("%s (%s checker %v)", none, language, err)
	}
	return syntaxFailure(language, boundedDiagnostic(message, resolved, display))
}
