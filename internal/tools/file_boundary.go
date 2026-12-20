package tools

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/skills"
)

// FileBoundary applies the chat folder boundary and trusted-folder grants.
type FileBoundary struct {
	mu      sync.RWMutex
	trusted []config.TrustedFolder
}

func NewFileBoundary() *FileBoundary { return &FileBoundary{} }
func (p *FileBoundary) Configure(cfg config.Config) {
	p.mu.Lock()
	p.trusted = append([]config.TrustedFolder(nil), cfg.Shell.TrustedFolders...)
	p.mu.Unlock()
}
func (p *FileBoundary) Wrap(tool Tool) Tool { return &identityFileTool{tool: tool, identity: p} }
func (p *FileBoundary) snapshot() []config.TrustedFolder {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]config.TrustedFolder(nil), p.trusted...)
}

type identityFileTool struct {
	tool     Tool
	identity *FileBoundary
}

func (t *identityFileTool) Name() string           { return t.tool.Name() }
func (t *identityFileTool) Schema() map[string]any { return t.tool.Schema() }

func (t *identityFileTool) Description() string {
	return t.tool.Description()
}

func (t *identityFileTool) Configure(cfg config.Config) {
	if configurableTool, ok := t.tool.(configurable); ok {
		configurableTool.Configure(cfg)
	}
	t.identity.Configure(cfg)
}

func (t *identityFileTool) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	detail := t.CallDetailed(ctx, s, args)
	return detail.Content, detail.Err
}

func (t *identityFileTool) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) (detail CallDetail) {
	if _, remote := args["host"]; remote && (t.tool.Name() == "read_file" || t.tool.Name() == "list_dir") {
		result, err := t.tool.Call(ctx, s, args)
		return CallDetail{Content: result, Err: err}
	}
	if t.tool.Name() == "list_dir" && args["repository"] != nil {
		result, err := t.tool.Call(ctx, s, args)
		return CallDetail{Content: result, Err: err}
	}
	if path, _ := args["path"].(string); t.tool.Name() == "read_file" && session.IsRetainedResultPath(path) {
		if reader, ok := t.tool.(*ReadFile); ok {
			return reader.retained(ctx, s, path, args)
		}
	}
	trusted := t.identity.snapshot()
	target := outsideTarget(s, t.tool.Name(), args)
	callContext := func(ctx context.Context, name, mode string) context.Context {
		if t.tool.Name() == "code" {
			root := codeTrustedRoot(target, trusted)
			if root == "" && mode == "operator" && target != "" {
				root, _ = session.RealPath(holdingFolder(target))
			}
			ctx = withLSPIdentity(ctx, mode, root)
		}
		return withSearchIdentity(ctx, name)
	}
	if trustedPath(target, trusted) {

		result, err := t.tool.Call(callContext(withOSPathPolicy(ctx), "trusted", "trusted"), s, args)
		return CallDetail{Content: result, Err: err}
	}

	result, err := t.tool.Call(callContext(ctx, "bound", "bound"), s, args)
	// An outside-folder refusal offers
	// the same operator decision the service posture offers, and holds;
	// declining leaves the refusal as the tool's result.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "path is outside the folder") {
		// a card widens the folder for a file that exists; for one
		// that does not, the tool says so and no card is raised. The harness's
		// own view decides here.
		if target := outsideTarget(s, t.tool.Name(), args); targetMissing(target) {
			return missingOutside(t.tool.Name(), target)
		} else if processCanRead(target) && t.tool.Name() != "write_file" && t.tool.Name() != "edit_file" && t.tool.Name() != "code" {
			return CallDetail{Err: err}
		}
		folder := holdingFolder(target)
		return CallDetail{Content: "file operation was not completed: path is outside the folder", OperatorOverrideReason: "path is outside the folder", Metadata: outsideMetadata([]string{folder}, true)}
	}
	return CallDetail{Content: result, Err: err}
}

func processCanRead(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false
	}
	if info.IsDir() {
		_, err = file.Readdirnames(1)
		return err == nil || errors.Is(err, io.EOF)
	}
	var one [1]byte
	_, err = file.Read(one[:])
	return err == nil || errors.Is(err, io.EOF)
}

// CallAsOperator is dispatcher-only. It deliberately bypasses both the
// workspace path boundary for one explicitly approved
// replay of the exact tool call.
func (t *identityFileTool) CallAsOperator(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	if t.tool.Name() == "code" {
		target := outsideTarget(s, t.tool.Name(), args)
		if target != "" {
			root, _ := session.RealPath(holdingFolder(target))
			ctx = withLSPIdentity(ctx, "approved", root)
		}
	}
	return t.tool.Call(withSearchIdentity(withOSPathPolicy(ctx), "approved"), s, args)
}

// outsideTarget is the call's own path resolved as the tool resolves it: a
// relative path is taken from the tool's read or write root (a d chat's is its
// registered repository), falling back to the chat's folder.
func outsideTarget(s *session.Session, name string, args map[string]any) string {
	path, _ := args["path"].(string)
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if name == "read_file" && s != nil {
		path = skills.ResolveIndexPath(s.SkillsRoot, path)
	}
	path = filepath.FromSlash(path)
	path = filepath.FromSlash(s.ResolveOperatorPath(path))
	if !filepath.IsAbs(path) && s != nil {
		rootFor := s.ReadRoot
		if name == "write_file" || name == "edit_file" {
			rootFor = s.WriteRoot
		}
		root, err := rootFor(path)
		if err != nil || root == "" {
			root = s.Workspace
		}
		path = filepath.Join(root, path)
	}
	return filepath.Clean(path)
}

// targetMissing is a definite not-found for the path, judged by the identity
// the caller runs as; anything else — present, denied, unknown — is not.
func targetMissing(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// missingOutside answers a call on a path outside the folder that does not
// exist: a plain tool error naming the boundary, never a card. A write to a
// new file outside the folder is refused outright, by the contract ("a
// write can never be widened by a card"); before it, the card's operator
// replay could create one.
func missingOutside(name, path string) CallDetail {
	if name == "write_file" || name == "edit_file" {
		return CallDetail{Err: failuref(FailureDenied, "path is outside the folder and does not exist: %s; a write outside the folder is refused and there is nothing for the user to allow — write inside your folder", path)}
	}
	return CallDetail{Err: failuref(FailureNotFound, "no such file or directory: %s; it is outside the folder, so there is nothing for the user to allow — check the path, or use a file inside your folder", path)}
}
