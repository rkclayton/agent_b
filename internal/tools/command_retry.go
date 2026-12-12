package tools

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
	"harness/internal/memory"
)

const retryTextLimit = 4096

type commandInvocation struct {
	target    string
	args      []string
	localPath bool
}

// Parse only literal, single-command invocations. Shell expressions keep their
// exact fingerprint rather than borrowing the identity of one of their steps.
func commandInvocationFor(command string) commandInvocation {
	if len(command) > retryTextLimit {
		return commandInvocation{}
	}
	command = strings.TrimSpace(command)
	if strings.HasPrefix(command, "& ") || strings.HasPrefix(command, "&\t") {
		command = strings.TrimSpace(command[1:])
	}
	if strings.ContainsAny(command, "\x00\r\n;&|<>`$%(){}") {
		return commandInvocation{}
	}
	args, err := splitServiceArgv(command)
	if err != nil || len(args) == 0 || args[0] == "" {
		return commandInvocation{}
	}
	executable := strings.ToLower(path.Base(strings.ReplaceAll(args[0], "\\", "/")))
	switch executable {
	case "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		// An explicit interpreter path may identify a different installed build.
		if strings.ContainsAny(args[0], "\\/") {
			break
		}
		for index := 1; index < len(args); index++ {
			switch strings.ToLower(args[index]) {
			case "-nologo", "-noprofile", "-noninteractive":
				continue
			case "-file":
				if index+1 < len(args) && strings.EqualFold(filepath.Ext(args[index+1]), ".ps1") {
					return commandInvocation{target: args[index+1], args: args[index+2:], localPath: true}
				}
			}
			return commandInvocation{}
		}
		return commandInvocation{}
	}
	return commandInvocation{target: args[0], args: args[1:], localPath: strings.ContainsAny(args[0], "\\/")}
}

func retryDigest(parts ...string) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum[:16])
}

func retryTargetName(value string) string {
	name := path.Base(strings.ReplaceAll(value, "\\", "/"))
	if name == "." || name == "/" || len(name) > 80 {
		return ""
	}
	for _, char := range name {
		if !(char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-') {
			return ""
		}
	}
	return name
}

var commandMachine = sync.OnceValue(func() string {
	name, _ := os.Hostname()
	return retryDigest(name, runtime.GOOS, runtime.GOARCH)
})

func commandExecutionScope(workspace, executable, actor string) string {
	return retryDigest(commandMachine(), filepath.Clean(workspace), executable, actor)
}

func commandActor(cfg config.Shell, operator, service bool) string {
	if service {
		return retryDigest("service", cfg.ServiceAccount.Domain, cfg.ServiceAccount.Account)
	}
	identity := ""
	if account, err := user.Current(); err == nil {
		identity = account.Uid
	}
	if operator || cfg.OperatorContext {
		return retryDigest("operator", identity)
	}
	return retryDigest("process", identity)
}

// Stat only explicitly named paths inside this working directory. A stat is
// an invalidation signal, not authority to launch anything from the directory.
func retryFileStamp(workspace, target string) string {
	if workspace == "" || target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(workspace, target)
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return ""
	}
	defer root.Close()
	relative, err := filepath.Rel(workspace, target)
	if err != nil || !filepath.IsLocal(relative) {
		return ""
	}
	info, err := root.Stat(relative)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return retryDigest(fmt.Sprint(info.Size()), fmt.Sprint(info.Mode()), fmt.Sprint(info.ModTime().UnixNano()))
}

func retryOperation(command, workspace, scope string) (key, target string) {
	invocation := commandInvocationFor(command)
	if invocation.target == "" {
		return retryDigest(scope, CommandOperation(command)), ""
	}
	name := invocation.target
	if invocation.localPath {
		name = filepath.Clean(name)
	}
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
	}
	values := []string{scope, name}
	if invocation.localPath {
		values = append(values, "local", retryFileStamp(workspace, invocation.target))
	}
	for index, arg := range invocation.args {
		values = append(values, "arg", arg)
		if index < 8 && filepath.Ext(arg) != "" && !strings.HasPrefix(arg, "-") {
			values = append(values, "file", retryFileStamp(workspace, arg))
		}
	}
	return retryDigest(values...), retryTargetName(invocation.target)
}

// The human diagnostic stays in the tool result. Keep only a bounded digest of
// its substantive lines so different partial progress stays distinguishable.
func retryDiagnostic(content string) string {
	content = sanitizeProcessOutput(content[max(0, len(content)-retryTextLimit):])
	var diagnostic []string
	for _, row := range strings.Split(content, "\n") {
		row = strings.TrimSpace(row)
		lower := strings.ToLower(row)
		if row == "" || strings.HasPrefix(lower, "exit=") || strings.HasPrefix(lower, "timed out after ") || strings.HasPrefix(lower, "stdout:") ||
			strings.HasPrefix(lower, "stderr:") || strings.HasPrefix(lower, "elapsed=") || strings.HasPrefix(lower, "offset=") {
			continue
		}
		diagnostic = append(diagnostic, strings.Join(strings.Fields(row), " "))
	}
	if len(diagnostic) == 0 {
		return ""
	}
	return retryDigest(diagnostic...)
}

func verifiedProjectCommand(command, workspace, scope string) *memory.Prerequisite {
	invocation := commandInvocationFor(command)
	// A bare executable name might resolve to a tool bundled with an unrelated
	// application on PATH. Only explicit paths rooted in the working directory
	// can become project prerequisites.
	if !invocation.localPath {
		return nil
	}
	return verifiedProjectTarget(invocation.target, workspace, scope, CommandOperation(command))
}

func verifiedProjectTarget(target, workspace, scope, recipe string) *memory.Prerequisite {
	if target == "" || retryTargetName(target) == "" {
		return nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(workspace, target)
	}
	relative, err := filepath.Rel(workspace, target)
	if err != nil || !filepath.IsLocal(relative) || len(relative) > 160 {
		return nil
	}
	stamp := retryFileStamp(workspace, relative)
	if stamp == "" {
		return nil
	}
	directory := "."
	if repo := memory.RepoRoot(workspace); repo != "" {
		if rel, err := filepath.Rel(repo, workspace); err == nil && filepath.IsLocal(rel) {
			directory = filepath.ToSlash(rel)
		}
	}
	return &memory.Prerequisite{
		Target: filepath.ToSlash(relative), Scope: scope, Stamp: stamp,
		Recipe: recipe, Verified: time.Now().UTC().Format(time.RFC3339),
		Workspace: retryDigest(filepath.Clean(workspace)), Directory: directory,
	}
}
