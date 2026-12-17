package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"harness/internal/config"
	"harness/internal/session"
)

type directLaunch struct {
	program     string
	resolved    string
	arguments   []string
	directory   string
	environment map[string]string
}

type directFolderApprovalKey struct{}
type directFolderApproval struct {
	args string
	used atomic.Bool
}

// WithDirectFolderApproval carries the existing outside-folder answer to the
// exact attempted launch. Identity approval alone grants no extra locations.
func WithDirectFolderApproval(ctx context.Context, args map[string]any) context.Context {
	canonical, err := json.Marshal(args)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, directFolderApprovalKey{}, &directFolderApproval{args: string(canonical)})
}

func directFolderApproved(ctx context.Context, args map[string]any) bool {
	approved, _ := ctx.Value(directFolderApprovalKey{}).(*directFolderApproval)
	if approved == nil {
		return false
	}
	canonical, err := json.Marshal(args)
	return err == nil && string(canonical) == approved.args && approved.used.CompareAndSwap(false, true)
}

func addDirectLaunchSchema(properties map[string]any) {
	properties["executable"] = map[string]any{"type": "string", "description": "Program to launch directly. Use executable with arguments, or command for shell syntax."}
	properties["arguments"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 256, "description": "Separate literal arguments for executable. Omit shell quoting."}
	properties["working_directory"] = map[string]any{"type": "string", "description": "Approved directory for this invocation. Defaults to the current chat folder."}
	properties["environment"] = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Direct child overrides for PATH, LANG, LC_ALL, LC_CTYPE and NO_COLOR. PATH entries must be approved directories."}
}

func parseDirectLaunch(args map[string]any) (*directLaunch, error) {
	executable, direct := args["executable"]
	if !direct {
		for _, name := range []string{"arguments", "working_directory", "environment"} {
			if _, exists := args[name]; exists {
				return nil, failuref(FailureInvalidArgs, "%s requires executable; for shell syntax pass command alone", name)
			}
		}
		return nil, nil
	}
	if _, command := args["command"]; command {
		return nil, failuref(FailureInvalidArgs, "executable and command are mutually exclusive; keep executable with arguments or keep command")
	}
	if _, login := args["ssh_login"]; login {
		return nil, failuref(FailureInvalidArgs, "ssh_login requires the existing shell command mode")
	}
	program, ok := executable.(string)
	if !ok || strings.TrimSpace(program) == "" || len(program) > 2048 || strings.ContainsAny(program, "\x00\r\n") {
		return nil, failuref(FailureInvalidArgs, "executable must be a program name or path")
	}
	launch := &directLaunch{program: program}
	if value, set := args["arguments"]; set {
		values, ok := value.([]any)
		if !ok || len(values) > 256 {
			return nil, failuref(FailureInvalidArgs, "arguments must be an array of up to 256 strings")
		}
		size := len(program)
		for index, value := range values {
			arg, ok := value.(string)
			if !ok || strings.ContainsRune(arg, 0) {
				return nil, failuref(FailureInvalidArgs, "arguments[%d] must be a string without a NUL character", index)
			}
			size += len(arg) + 3
			if size > 12<<10 {
				return nil, failuref(FailureInvalidArgs, "executable and arguments exceed 12 KiB; shorten the argument list")
			}
			launch.arguments = append(launch.arguments, arg)
		}
	}
	if raw, set := args["working_directory"]; set {
		directory, ok := raw.(string)
		if !ok || strings.TrimSpace(directory) == "" || len(directory) > 2048 || strings.ContainsAny(directory, "\x00\r\n") {
			return nil, failuref(FailureInvalidArgs, "working_directory must be a directory path")
		}
		launch.directory = directory
	}
	if raw, set := args["environment"]; set {
		values, ok := raw.(map[string]any)
		if !ok || len(values) > 5 {
			return nil, failuref(FailureInvalidArgs, "environment must be an object with up to five supported overrides")
		}
		launch.environment = make(map[string]string, len(values))
		for name, raw := range values {
			key := strings.ToUpper(name)
			switch key {
			case "PATH", "LANG", "LC_ALL", "LC_CTYPE", "NO_COLOR":
			default:
				return nil, failuref(FailureInvalidArgs, "environment accepts PATH, LANG, LC_ALL, LC_CTYPE and NO_COLOR")
			}
			value, ok := raw.(string)
			if !ok || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
				return nil, failuref(FailureInvalidArgs, "environment.%s must be a single-line string within 4096 bytes", key)
			}
			if _, duplicate := launch.environment[key]; duplicate {
				return nil, failuref(FailureInvalidArgs, "environment has duplicate %s keys", key)
			}
			if key != "PATH" && !simpleLocaleValue(value) {
				return nil, failuref(FailureInvalidArgs, "environment.%s must be a locale or simple option value", key)
			}
			launch.environment[key] = value
		}
	}
	return launch, nil
}

func simpleLocaleValue(value string) bool {
	if len(value) > 80 {
		return false
	}
	for _, char := range value {
		if !(char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' ||
			char == '.' || char == '_' || char == '-' || char == '@') {
			return false
		}
	}
	return true
}

// DirectCommandText is a display and policy-review representation. It is
// never passed back to an interpreter.
func DirectCommandText(args map[string]any) string {
	program, ok := args["executable"].(string)
	if !ok || program == "" {
		return ""
	}
	vector := []any{program}
	switch values := args["arguments"].(type) {
	case []any:
		vector = append(vector, values...)
	case []string:
		for _, value := range values {
			vector = append(vector, value)
		}
	}
	encoded, _ := json.Marshal(vector)
	return "argv " + string(encoded)
}

func resolveDirectPath(workspace, value string) string {
	value = filepath.FromSlash(value)
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(workspace, value)
}

func ambiguousDrivePath(value string) bool {
	return runtime.GOOS == "windows" && !filepath.IsAbs(value) &&
		(filepath.VolumeName(value) != "" || strings.HasPrefix(value, "\\") ||
			strings.HasPrefix(value, "/") && strings.ContainsAny(value[1:], "/\\"))
}

func directPathArgument(value string) bool {
	if filepath.IsAbs(filepath.FromSlash(value)) || strings.HasPrefix(value, ".\\") || strings.HasPrefix(value, "..\\") {
		return true
	}
	return strings.ContainsAny(value, "/\\") && !strings.Contains(value, "://") &&
		!(runtime.GOOS == "windows" && strings.HasPrefix(value, "/") && !strings.ContainsAny(value[1:], "/\\"))
}

func directProgramPath(value string) bool {
	return filepath.IsAbs(filepath.FromSlash(value)) || strings.ContainsAny(value, "/\\") || filepath.VolumeName(value) != ""
}

func (l *directLaunch) checkFolders(s *session.Session, cfg config.Shell, workspace string) (outsideDecision, error) {
	if workspace == "" {
		return outsideDecision{}, failuref(FailureInvalidArgs, "open a chat folder before starting an executable")
	}
	if ambiguousDrivePath(l.directory) || ambiguousDrivePath(l.program) ||
		runtime.GOOS == "windows" && (strings.HasPrefix(l.directory, "/") && !filepath.IsAbs(l.directory) ||
			strings.HasPrefix(l.program, "/") && !filepath.IsAbs(l.program)) {
		return outsideDecision{}, failuref(FailureInvalidArgs, "executable or working_directory uses a drive-relative path; supply a full path or a path relative to the chat folder")
	}
	if l.directory == "" {
		l.directory = workspace
	} else {
		l.directory = resolveDirectPath(workspace, l.directory)
	}
	paths := []string{l.directory}
	if directProgramPath(l.program) {
		paths = append(paths, resolveDirectPath(l.directory, l.program))
	}
	for _, arg := range l.arguments {
		if option, value, found := strings.Cut(arg, "="); found && strings.HasPrefix(option, "-") {
			arg = value
		}
		if runtime.GOOS == "windows" && dosDevicePath(filepath.FromSlash(arg)) {
			continue
		}
		if ambiguousDrivePath(arg) {
			return outsideDecision{}, failuref(FailureInvalidArgs, "an argument uses a drive-relative path; supply a full path or a path relative to the working directory")
		}
		if directPathArgument(arg) {
			paths = append(paths, resolveDirectPath(l.directory, arg))
		}
	}
	if value, set := l.environment["PATH"]; set {
		directories := filepath.SplitList(value)
		if len(directories) > 32 {
			return outsideDecision{}, failuref(FailureInvalidArgs, "environment.PATH allows up to 32 directories")
		}
		for _, directory := range directories {
			if directory == "" || !filepath.IsAbs(directory) {
				return outsideDecision{}, failuref(FailureInvalidArgs, "environment.PATH entries must be absolute approved directories")
			}
			paths = append(paths, directory)
		}
	}
	workspaceRoot := []config.TrustedFolder{{Path: workspace}}
	decision := outsideDecision{}
	for _, candidate := range paths {
		if trustedPath(candidate, workspaceRoot) {
			continue
		}
		if trustedPath(candidate, cfg.TrustedFolders) {
			decision.trusted = true
			continue
		}
		folder := holdingFolder(candidate)
		if candidate == l.directory {
			folder = candidate
		}
		decision.folders = appendUniquePath(decision.folders, folder)
	}
	decision.card = pathListReason("names a path outside the folder: ", decision.folders)
	return decision, nil
}

func (l *directLaunch) resolve(cfg config.Shell, operator bool) (string, error) {
	if info, err := os.Stat(l.directory); err != nil || !info.IsDir() {
		return "", failuref(FailureNotFound, "working_directory is unavailable; choose an existing permitted directory")
	}
	if value, set := l.environment["PATH"]; set {
		for _, directory := range filepath.SplitList(value) {
			if info, err := os.Stat(directory); err != nil || !info.IsDir() {
				return "", failuref(FailureNotFound, "environment.PATH names a missing directory; verify the PATH entries")
			}
		}
	}
	if directProgramPath(l.program) {
		file := resolveDirectPath(l.directory, l.program)
		if resolved := directExecutable(file); resolved != "" {
			return resolved, nil
		}
		if _, err := os.Stat(file); err != nil {
			return "", declareCause(err, FailureNotFound)
		}
		return "", failuref(FailureInvalidArgs, "the specified path is not a native executable")
	} else {
		environment := os.Environ()
		if cfg.ServiceAccount.Enabled && !cfg.OperatorContext && !operator {
			environment = minimalShellEnvironment(cfg.ServiceAccount, l.directory)
		}
		paths := l.environment["PATH"]
		if _, set := l.environment["PATH"]; !set {
			paths = commandEnvironmentValue(environment, "PATH")
		}
		for _, directory := range filepath.SplitList(paths) {
			if filepath.IsAbs(directory) {
				if resolved := directExecutable(filepath.Join(directory, l.program)); resolved != "" {
					return resolved, nil
				}
			}
		}
	}
	return "", failuref(FailureNotFound, "command was not found on the effective PATH; use its approved absolute executable path if installed")
}

func (l *directLaunch) prepare(ctx context.Context, s *session.Session, cfg config.Shell, args map[string]any, operator bool) (bool, outsideDecision, error) {
	workspace, _ := s.WorkspaceLocation()
	allowOutside := directFolderApproved(ctx, args)
	outside, err := l.checkFolders(s, cfg, workspace)
	if err != nil || outside.card != "" && !allowOutside {
		return operator, outside, err
	}
	if outside.trusted && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		operator = true
	}
	if err := directProgramPolicy(l.program, l.arguments, cfg.Deny); err != nil {
		return operator, outsideDecision{}, err
	}
	program, err := l.resolve(cfg, operator)
	if err != nil {
		return operator, outsideDecision{}, err
	}
	if err := directProgramPolicy(program, l.arguments, cfg.Deny); err != nil {
		return operator, outsideDecision{}, err
	}
	resolved := l.resolvedOutside(program, workspace, cfg)
	if resolved.card != "" && !allowOutside {
		return operator, resolved, nil
	}
	if resolved.trusted && cfg.ServiceAccount.Enabled && !cfg.OperatorContext {
		operator = true
	}
	l.resolved = program
	l.directory, err = session.RealPath(l.directory)
	if err != nil {
		return operator, outsideDecision{}, failuref(FailureNotFound, "working_directory is unavailable; choose an existing permitted directory")
	}
	return operator, outsideDecision{}, nil
}

var gitReadOptions = []string{"--no-pager", "--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false"}

func directProgramPolicy(executable string, arguments, entries []string) error {
	name := strings.TrimSuffix(strings.TrimSuffix(shellCommandName(executable), ".exe"), ".com")
	switch name {
	case "cmd", "powershell", "pwsh", "sh", "bash", "dash", "ash", "zsh", "ksh", "fish", "wsl":
		return failuref(FailureInvalidArgs, "use command for a shell interpreter, or executable for the program it would launch")
	}
	forms := [][]string{arguments}
	if name == "git" && len(arguments) > len(gitReadOptions) && slices.Equal(arguments[:len(gitReadOptions)], gitReadOptions) {
		forms = append(forms, arguments[len(gitReadOptions):])
	}
	for _, entry := range entries {
		prefix := strings.Fields(entry)
		if len(prefix) == 0 || !strings.EqualFold(name, shellCommandName(prefix[0])) {
			continue
		}
		words := prefix[1:]
		for _, form := range forms {
			if len(form) >= len(words) && slices.EqualFunc(words, form[:len(words)], strings.EqualFold) {
				return failuref(FailureDenied, "executable blocked by deny list entry %q", entry)
			}
		}
	}
	return nil
}

func (l *directLaunch) resolvedOutside(program, workspace string, cfg config.Shell) outsideDecision {
	// Default executable lookup uses the active identity's existing PATH.
	// An explicit path or a replacement PATH must stay under its checked roots.
	_, override := l.environment["PATH"]
	if !directProgramPath(l.program) && !override {
		return outsideDecision{}
	}
	if trustedPath(program, []config.TrustedFolder{{Path: workspace}}) {
		return outsideDecision{}
	}
	if trustedPath(program, cfg.TrustedFolders) {
		return outsideDecision{trusted: true}
	}
	folder := filepath.Dir(program)
	return outsideDecision{card: pathListReason("executable resolves outside the folder: ", []string{folder}), folders: []string{folder}}
}

func (l *directLaunch) retryKey(scope string) string {
	fields := []string{scope, l.resolved, retryFileStamp(l.directory, l.resolved)}
	for index, arg := range l.arguments {
		fields = append(fields, "argument", arg)
		if index < 8 && directPathArgument(arg) {
			fields = append(fields, retryFileStamp(l.directory, arg))
		}
	}
	fields = append(fields, childCommandEnvironment(nil, l.environment)...)
	return retryDigest(fields...)
}

func (l *directLaunch) verificationTarget() string {
	if directProgramPath(l.program) {
		return l.resolved
	}
	return ""
}

func directExecutable(file string) string {
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(file))
		if ext == "" {
			return directExecutable(file + ".exe")
		}
		if ext != ".exe" && ext != ".com" {
			return ""
		}
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return ""
	}
	resolved, err := session.RealPath(file)
	if err != nil {
		return ""
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(resolved))
		if ext != ".exe" && ext != ".com" {
			return ""
		}
	}
	return resolved
}

func commandEnvironmentValue(environment []string, name string) string {
	for index := len(environment) - 1; index >= 0; index-- {
		key, value, _ := strings.Cut(environment[index], "=")
		if sameEnvironmentName(key, name) {
			return value
		}
	}
	return ""
}

func sameEnvironmentName(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func childCommandEnvironment(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	result := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(name)
		}
		if _, replaced := overrides[key]; !replaced {
			result = append(result, entry)
		}
	}
	for name, value := range overrides {
		result = append(result, fmt.Sprintf("%s=%s", name, value))
	}
	sort.Strings(result)
	return result
}
