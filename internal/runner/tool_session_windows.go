//go:build windows

package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"golang.org/x/sys/windows/svc/eventlog"
	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/tools"
)

type toolReply struct {
	Version  int
	Outcome  tools.CallOutcome
	Progress string
}

func serveTools(conn net.Conn, buffered io.Reader, request Request, owner string, audit *eventlog.Log) {
	gitFolders := map[string]func() error{}
	grantGit := func(folder string) {
		if gitFolders[folder] != nil {
			return
		}
		release, err := safeDirectory(folder)
		if err != nil {
			log.Printf("runner Git safe directory failed: %T", err)
			return
		}
		gitFolders[folder] = release
	}
	defer func() {
		for _, release := range gitFolders {
			if err := release(); err != nil {
				log.Printf("runner Git safe directory cleanup failed: %T", err)
			}
		}
	}()
	grantGit(request.Directory)
	settings := request.ToolSession
	for _, folder := range settings.Shell.TrustedFolders {
		grantGit(folder.Path)
	}
	cfg := config.Config{Shell: settings.Shell, Tools: settings.Tools}
	chat := &session.Session{
		ID: request.Chat, Workspace: request.Directory, Scratch: settings.Scratch,
		Role: "b", ToolsEnabled: settings.Enabled, LastSeen: map[string]time.Time{},
	}
	chat.SetRun(session.RunState{RunID: settings.Run, Status: "running"})
	boundary := tools.NewFileBoundary()
	boundary.Configure(cfg)
	coordinator := tools.NewFileCoordinator(session.NewWorkspaceRegistry(), nil, nil)
	shell := tools.NewShell(cfg.Shell)
	shell.Configure(cfg)
	shell.SetFileCoordinator(coordinator)
	coordinator.SetSyntaxShell(shell)
	diagnostics := tools.NewLanguageDiagnostics(shell, cfg.Tools.Diagnostics)
	defer diagnostics.Close()
	coordinator.SetDiagnostics(diagnostics)
	process := tools.NewProcess(shell)
	defer process.KillAll()
	registry := tools.New(
		boundary.Wrap(tools.NewReadFile(cfg.Tools.ReadFile)),
		boundary.Wrap(tools.NewListDir(cfg.Tools.ListDir)),
		boundary.Wrap(tools.NewWriteFile(coordinator)),
		boundary.Wrap(tools.NewEditFile(coordinator)),
		boundary.Wrap(tools.NewSearch(tools.NewGrep(cfg.Tools.Grep, cfg.Tools.ListDir), tools.NewGlob(cfg.Tools.FindFiles))),
		shell, tools.NewRunScript(shell), process, boundary.Wrap(tools.NewCode(diagnostics)),
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests := make(chan ToolRequest, 1)
	go func() {
		defer cancel()
		scanner := bufio.NewScanner(io.MultiReader(buffered, conn))
		scanner.Buffer(make([]byte, 32<<10), maxRequestBytes)
		for scanner.Scan() {
			if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
				continue
			}
			var call ToolRequest
			if json.Unmarshal(scanner.Bytes(), &call) != nil {
				return
			}
			select {
			case requests <- call:
			case <-ctx.Done():
				return
			}
		}
	}()
	encoder := json.NewEncoder(conn)
	var sendMu sync.Mutex
	send := func(reply toolReply) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return encoder.Encode(reply)
	}
	if err := encoder.Encode(Reply{Version: ProtocolVersion, Started: true}); err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case call := <-requests:
			cfg.Shell.TrustedFolders = append([]config.TrustedFolder(nil), settings.Shell.TrustedFolders...)
			for _, folder := range call.Folders {
				grantGit(folder)
				cfg.Shell.TrustedFolders = append(cfg.Shell.TrustedFolders, config.TrustedFolder{Path: folder})
			}
			shell.Configure(cfg)
			boundary.Configure(cfg)
			start := time.Now()
			callCtx, changes := tools.WithFileChanges(ctx)
			lastProgress := time.Time{}
			callCtx = tools.WithOutputObserver(callCtx, func(line string) {
				if time.Since(lastProgress) < 250*time.Millisecond {
					return
				}
				lastProgress = time.Now()
				if len(line) > 512 {
					line = line[:512]
				}
				_ = send(toolReply{Version: ProtocolVersion, Progress: line})
			})
			outcome := registry.CallDetailed(callCtx, chat, call.Name, call.Args)
			outcome.UserContext = false

			if receipts := changes(); len(receipts) > 0 {
				if outcome.Metadata == nil {
					outcome.Metadata = map[string]any{}
				}
				outcome.Metadata["file_changes"] = receipts
			}
			if outcome.Metadata == nil {
				outcome.Metadata = map[string]any{}
			}
			outcome.Metadata["execution_identity"] = "contained"
			if audit != nil {
				command := tools.DirectCommandText(call.Args)
				if command == "" {
					command, _ = call.Args["command"].(string)
				}
				if command == "" {
					command, _ = call.Args["source"].(string)
				}
				_ = audit.Info(1, fmt.Sprintf("chat=%s tool=%s command=%s success=%t duration_ms=%d user=%s", request.Chat, call.Name, command, outcome.OK, time.Since(start).Milliseconds(), owner))
			}
			if err := send(toolReply{Version: ProtocolVersion, Outcome: outcome}); err != nil {
				return
			}
		}
	}
}
