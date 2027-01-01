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
	isCode := t.tool.Name() == "code"
	trustedRoot := trustedRootUsing(target, trusted, session.RealPath, isCode)
	callContext := func(ctx context.Context, name, mode string) context.Context {
		if isCode {
			root := trustedRoot
			if root == "" && mode == "operator" && target != "" {
				root, _ = session.RealPath(holdingFolder(target))
			}
			ctx = withLSPIdentity(ctx, mode, root)
		}
		return withSearchIdentity(ctx, name)
	}
	if trustedRoot != "" {

		result, err := t.tool.Call(callContext(withOSPathPolicy(ctx), "trusted", "trusted"), s, args)
		return CallDetail{Content: result, Err: err}
	}

	result, err := t.tool.Call(callContext(ctx, "bound", "bound"), s, args)
	// An outside-folder refusal offers
	// the same operator decision the service posture offers, and holds;
	// declining leaves the refusal as the tool's result.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "path is outside the folder") {
		// Read failures on missing targets need no card.
		if target := outsideTarget(s, t.tool.Name(), args); targetMissing(target) {
			return missingOutside(target)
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

// OutsideFileMutation checks the destination before the first tool call. An
// allowed OS write cannot be undone by asking after it has succeeded. Check
// the parent too: replacing a symlink changes the directory containing it.
func OutsideFileMutation(ctx context.Context, s *session.Session, path string, trusted []config.TrustedFolder) (CallOutcome, bool) {
	if path == "" {
		return CallOutcome{}, false
	}
	root, err := s.WriteRoot(path)
	if err != nil {
		return CallOutcome{Content: "error: " + err.Error(), FailureClass: declaredClass(err)}, true
	}
	target, err := resolveForSessionTool(ctx, s, root, path)
	if err != nil {
		return CallOutcome{Content: "error: " + err.Error(), FailureClass: declaredClass(err)}, true
	}
	workspace, _ := s.WorkspaceLocation()
	base, baseErr := session.RealPath(workspace)
	outside := []string{}
	for _, candidate := range []string{filepath.Dir(target), target} {
		real, resolveErr := session.RealPath(candidate)
		if resolveErr == nil {
			if (baseErr == nil && within(base, real)) || trustedRootUsing(real, trusted, session.RealPath, true) != "" {
				continue
			}
		} else {
			real = candidate
		}
		if candidate == target {
			real = filepath.Dir(real)
		}
		outside = appendUniquePath(outside, real)
	}
	if len(outside) == 0 {
		return CallOutcome{}, false
	}
	return CallOutcome{Content: "file operation was not completed: path is outside the folder", FailureClass: FailureDenied, OperatorOverrideAvailable: true, OperatorOverrideReason: "path is outside the folder", Metadata: outsideMetadata(outside, true)}, true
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

// Missing outside read targets have nothing to approve. Mutations are
// checked before execution by OutsideFileMutation.
func missingOutside(path string) CallDetail {
	return CallDetail{Err: failuref(FailureNotFound, "no such file or directory: %s; it is outside the folder, so there is nothing for the user to allow — check the path, or use a file inside your folder", path)}
}
