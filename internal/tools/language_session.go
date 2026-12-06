package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/config"
)

type lspIdentityKey struct{}

type lspIdentity struct {
	mode string
	root string
}

type lspPosture struct {
	service config.ShellServiceAccount
	active  bool
}

func (m *languageDiagnostics) posture(ctx context.Context) lspPosture {
	cfg := m.shell.config()
	identity, _ := ctx.Value(lspIdentityKey{}).(lspIdentity)
	useService := cfg.ServiceAccount.Enabled && !cfg.OperatorContext
	switch identity.mode {
	case "operator", "trusted", "approved", "bound":
		useService = false
	case "service":
		useService = true
	}
	return lspPosture{service: cfg.ServiceAccount, active: useService}
}

func (p lspPosture) key() string {
	if p.active {
		return "service:" + p.service.Domain + "\\" + p.service.Account
	}
	return "current-user"
}

func (m *languageDiagnostics) configured(extension string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commands[strings.ToLower(extension)]
}

func (m *languageDiagnostics) configure(commands map[string][]string, ignore []string, scope string) {
	m.mu.Lock()
	m.ignore = ignore
	if m.scope == scope && maps.EqualFunc(m.commands, commands, slices.Equal) {
		m.mu.Unlock()
		return
	}
	m.commands = commands
	m.scope = scope
	retired := m.servers
	m.servers = map[string]*languageServer{}
	m.mu.Unlock()
	for _, instance := range retired {
		instance.stop()
	}
}

func (m *languageDiagnostics) ignorePatterns() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ignore
}

func (m *languageDiagnostics) withServer(ctx context.Context, root, path string, use func(context.Context, *languageServer) lspQueryStatus) (string, lspQueryStatus) {
	command := m.configured(filepath.Ext(path))
	posture := m.posture(ctx)
	executable, args, label, err := m.resolveCommand(posture, root, path, command)
	if err != nil {
		return label, lspQueryMissing
	}
	key := strings.Join([]string{filepath.Clean(root), posture.key(), codeLanguage(filepath.Ext(path)), executable, strings.Join(args, "\x00")}, "\x00")
	server, ok := m.checkout(key, root, label)
	if !ok {
		return label, lspQueryBusy
	}
	defer m.release(server)
	queue, cancelQueue := context.WithTimeout(ctx, m.timeout)
	select {
	case server.gate <- struct{}{}:
	case <-server.dead:
		cancelQueue()
		return label, lspQueryStartup
	case <-queue.Done():
		cancelQueue()
		if ctx.Err() != nil {
			return label, lspQueryCanceled
		}
		return label, lspQueryBusy
	}
	cancelQueue()
	defer func() { <-server.gate }()
	select {
	case <-server.dead:
		return label, lspQueryStartup
	default:
	}
	if !server.ready {
		cold, cancel := context.WithTimeout(ctx, m.cold)
		err := server.start(cold, m, posture, executable, args)
		if err == nil {
			err = server.initialize(cold)
		}
		cancel()
		if err != nil {
			m.retire(key, server)
			if ctx.Err() != nil {
				return label, lspQueryCanceled
			}
			return label, lspQueryStartup
		}
	}
	warm, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	status := use(warm, server)
	select {
	case <-server.dead:
		m.retire(key, server)
	default:
	}
	if ctx.Err() != nil {
		return label, lspQueryCanceled
	}
	return label, status
}

func (m *languageDiagnostics) checkout(key, root, label string) (*languageServer, bool) {
	m.mu.Lock()
	select {
	case <-m.done:
		m.mu.Unlock()
		return nil, false
	default:
	}
	server := m.servers[key]
	if server != nil {
		select {
		case <-server.dead:
			delete(m.servers, key)
			server = nil
		default:
		}
	}
	var evicted *languageServer
	if server == nil {
		if len(m.servers) >= 16 {
			var oldestKey string
			for candidate, entry := range m.servers {
				if entry.inUse == 0 && (evicted == nil || entry.last.Before(evicted.last)) {
					oldestKey, evicted = candidate, entry
				}
			}
			if evicted == nil {
				m.mu.Unlock()
				return nil, false
			}
			delete(m.servers, oldestKey)
		}
		server = &languageServer{gate: make(chan struct{}, 1), dead: make(chan struct{}), output: newProcessWindow(diagnosticOutputLimit),
			root: root, label: label, last: time.Now(), nextID: 1, encoding: "utf-16", documents: map[string]lspDocument{}, indexing: map[string]bool{}}
		m.servers[key] = server
	}
	server.inUse++
	m.mu.Unlock()
	if evicted != nil {
		evicted.stop()
	}
	return server, true
}

func (m *languageDiagnostics) release(server *languageServer) {
	m.mu.Lock()
	server.inUse--
	server.last = time.Now()
	m.mu.Unlock()
}

func (m *languageDiagnostics) retire(key string, server *languageServer) {
	m.mu.Lock()
	if m.servers[key] == server {
		delete(m.servers, key)
	}
	m.mu.Unlock()
	server.stop()
}

func (m *languageDiagnostics) retireRoot(root string) {
	m.mu.Lock()
	var retired []*languageServer
	for key, server := range m.servers {
		if server.root == root {
			retired = append(retired, server)
			delete(m.servers, key)
		}
	}
	m.mu.Unlock()
	for _, server := range retired {
		server.stop()
	}
}

func (m *languageDiagnostics) ReapIdle() {
	m.mu.Lock()
	now := time.Now()
	var retired []*languageServer
	for key, server := range m.servers {
		if server.inUse == 0 && now.Sub(server.last) >= m.idle {
			retired = append(retired, server)
			delete(m.servers, key)
		}
	}
	m.mu.Unlock()
	for _, server := range retired {
		server.stop()
	}
}

func (m *languageDiagnostics) Active() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.servers)
}

func (m *languageDiagnostics) Close() {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		close(m.done)
		retired := m.servers
		m.servers = map[string]*languageServer{}
		m.mu.Unlock()
		for _, server := range retired {
			server.stop()
		}
	})
}

func (s *languageServer) start(ctx context.Context, m *languageDiagnostics, posture lspPosture, executable string, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	select {
	case <-s.dead:
		return errors.New("language server closed")
	default:
	}
	var process runningShellProcess
	var err error
	if !posture.active {
		process, err = startHarnessBackgroundProcess(executable, args, s.root, s.output)
	} else if m.shell.credential == nil {
		err = errors.New("service-account credential is unavailable")
	} else {
		password, readErr := m.shell.credential.Read()
		defer clearBytes(password)
		if readErr != nil {
			return readErr
		}
		environment := append(minimalShellEnvironment(posture.service, s.root), "GOTELEMETRY=off")
		if strings.EqualFold(strings.TrimSuffix(s.label, filepath.Ext(s.label)), "gopls") {
			if goexe, err := lspExecutable(posture, s.root, "go"); err == nil {
				for index, setting := range environment {
					if strings.HasPrefix(setting, "PATH=") {
						environment[index] = setting + string(os.PathListSeparator) + filepath.Dir(goexe)
					}
				}
			}
		}
		process, err = startServiceAccountBackgroundProcess(executable, args, s.root, environment, posture.service, password, s.output)
	}
	if err != nil {
		return err
	}
	s.process = process
	go func() {
		_, _ = process.Wait()
		s.stopOnce.Do(func() { close(s.dead) })
	}()
	return nil
}

func (s *languageServer) stop() {
	s.stopOnce.Do(func() {
		close(s.dead)
		s.lifecycle.Lock()
		defer s.lifecycle.Unlock()
		if s.process != nil {
			s.process.KillTree()
		}
	})
}

func (m *languageDiagnostics) resolveCommand(posture lspPosture, root, path string, command []string) (string, []string, string, error) {
	if len(command) == 0 {
		return "", nil, "", errors.New("no language server configured")
	}
	label := filepath.Base(command[0])
	executable, err := lspExecutable(posture, root, command[0])
	if err == nil {
		extension := strings.ToLower(filepath.Ext(executable))
		if extension != ".cmd" && extension != ".bat" {
			if label == "node" || label == "node.exe" {
				if len(command) > 1 && strings.HasSuffix(command[1], "langserver.index.js") {
					label = "pyright-langserver"
				}
				if len(command) > 1 && strings.HasSuffix(filepath.ToSlash(command[1]), "typescript-language-server/lib/cli.mjs") {
					label = "typescript-language-server"
				}
			}
			return executable, command[1:], label, nil
		}
		// A Windows package-manager shim is not a process image. Resolve the
		// two maintained server entry points without invoking a command shell.
		if recipe, ok := codeServerRecipes[codeLanguage(filepath.Ext(path))]; ok && strings.EqualFold(strings.TrimSuffix(label, filepath.Ext(label)), recipe.executable) && recipe.nodeEntry != "" {
			shimDir := filepath.Dir(executable)
			for _, modules := range []string{filepath.Join(shimDir, "node_modules"), filepath.Dir(shimDir)} {
				if binary, args, ok := nodeLanguageCommand(posture, root, filepath.Join(modules, recipe.nodeEntry), command[1:]); ok {
					return binary, args, recipe.executable, nil
				}
			}
		}
		err = errors.New("configure a native executable or a Node entry point")
	}
	language := codeLanguage(filepath.Ext(path))
	if recipe, ok := codeServerRecipes[language]; ok && m.managedRoot != "" && strings.EqualFold(command[0], recipe.executable) {
		home := filepath.Join(m.managedRoot, language)
		if recipe.nodeEntry != "" {
			if binary, args, ok := nodeLanguageCommand(posture, root, filepath.Join(home, "node_modules", recipe.nodeEntry), command[1:]); ok {
				return binary, args, recipe.executable, nil
			}
		} else {
			binary := filepath.Join(home, recipe.executable)
			if os.PathSeparator != '/' {
				binary += ".exe"
			}
			if installed, installErr := lspExecutable(posture, root, binary); installErr == nil {
				return installed, command[1:], label, nil
			}
		}
	}
	return "", nil, label, err
}

func nodeLanguageCommand(posture lspPosture, root, entry string, arguments []string) (string, []string, bool) {
	if _, err := lspExecutable(posture, root, entry); err != nil {
		return "", nil, false
	}
	binary, err := lspExecutable(posture, root, "node")
	if err != nil {
		return "", nil, false
	}
	return binary, append([]string{entry}, arguments...), true
}

func lspExecutable(posture lspPosture, root, name string) (string, error) {
	if filepath.IsAbs(name) {
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
			return name, nil
		}
		return "", fmt.Errorf("executable is missing")
	}
	if filepath.Base(name) != name {
		return "", errors.New("use an executable name or absolute path")
	}
	if !posture.active {
		return exec.LookPath(name)
	}
	for _, setting := range minimalShellEnvironment(posture.service, root) {
		if path, ok := strings.CutPrefix(setting, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if resolved, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
					return resolved, nil
				}
			}
		}
	}
	if base := os.Getenv("ProgramFiles"); base != "" {
		var known string
		switch name {
		case "node":
			known = filepath.Join(base, "nodejs", "node.exe")
		case "go":
			known = filepath.Join(base, "Go", "bin", "go.exe")
		}
		if known != "" {
			if info, err := os.Stat(known); err == nil && info.Mode().IsRegular() {
				return known, nil
			}
		}
	}
	return "", errors.New("executable is missing from the service account path")
}
