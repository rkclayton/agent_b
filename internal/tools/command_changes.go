package tools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/quietproc"
)

const (
	commandChangeFiles = 128
	commandChangeBytes = 2 << 20
	trackedPathBytes   = 128 << 10
)

type commandFileCapture struct {
	path   string
	before fileVersion
}

type commandChanges struct {
	record  *fileChanges
	root    string
	files   []commandFileCapture
	partial bool
	// item 36c: the files the folder tracks, and whether its list was cut at its bound
	total, compared int
	listCut         bool
}

func beginCommandChanges(ctx context.Context, workspace, source string, args map[string]any) commandChanges {
	record := changeRecorder(ctx)
	if record == nil || workspace == "" {
		return commandChanges{}
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return commandChanges{}
	}
	paths, partial := trackedCommandPaths(ctx, root)
	pathSet := make(map[string]bool, len(paths))
	source = strings.ToLower(strings.ReplaceAll(source, "\\", "/"))
	for _, path := range paths {
		pathSet[path] = strings.Contains(source, strings.ToLower(path))
	}
	if outputs, ok := args["deliverables"].([]any); ok {
		for _, output := range outputs[:min(len(outputs), MaxDeclaredDeliverables)] {
			if name, ok := output.(string); ok {
				path := filepath.ToSlash(filepath.Clean(name))
				pathSet[path] = true
			}
		}
		partial = partial || len(outputs) > MaxDeclaredDeliverables
	}
	paths = paths[:0]
	for path := range pathSet {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, func(a, b string) int {
		if pathSet[a] != pathSet[b] {
			if pathSet[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	result := commandChanges{record: record, root: root, partial: partial || len(paths) > commandChangeFiles, total: len(paths), listCut: partial}
	if len(paths) == 0 {
		return result
	}
	folder, err := os.OpenRoot(root)
	if err != nil {
		result.partial = true
		return result
	}
	defer folder.Close()
	remaining := commandChangeBytes
	for _, path := range paths[:min(len(paths), commandChangeFiles)] {
		if remaining < changeFileBytes || ctx.Err() != nil {
			result.partial = true
			break
		}
		version := captureCommandFile(folder, path)
		if version.status != "" {
			result.partial = true
			continue
		}
		result.files = append(result.files, commandFileCapture{path: path, before: version})
		remaining -= len(version.data)
	}
	return result
}

func (c commandChanges) finish(ctx context.Context, detail CallDetail) {
	if c.record == nil || detail.Err != nil || detail.OperatorOverrideReason != "" {
		return
	}
	if len(c.files) > 0 {
		c.compare(ctx)
	}
	if c.partial {
		c.record.add(FileChange{Status: "partial_workspace", Watched: c.compared, Of: c.total, AtLeast: c.listCut})
	}
}

func (c *commandChanges) compare(ctx context.Context) {
	folder, err := os.OpenRoot(c.root)
	if err != nil {
		c.partial = true
		return
	}
	defer folder.Close()
	remaining := commandChangeBytes
	for _, file := range c.files {
		if remaining < changeFileBytes || ctx.Err() != nil {
			c.partial = true
			break
		}
		after := captureCommandFile(folder, file.path)
		c.record.add(recordedFileChange(file.path, file.before, after))
		remaining -= len(after.data)
		c.compared++
	}
}

func captureCommandFile(root *os.Root, name string) fileVersion {
	path := filepath.FromSlash(name)
	if !filepath.IsLocal(path) || path == "." || len(name) > 512 {
		return fileVersion{status: "unavailable"}
	}
	// Keep symbolic paths out of receipts. Root also prevents a path swap
	// during capture from routing a read outside the workspace.
	for dir := path; dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			return fileVersion{status: "unavailable"}
		}
	}
	return captureVersion(path, root.Lstat, root.Open)
}

func trackedCommandPaths(ctx context.Context, root string) ([]string, bool) {
	dir := root
	found := false
	for range 16 {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			found = true
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if !found {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	cmd := quietproc.Quiet(exec.CommandContext(ctx, "git", "ls-files", "--cached", "--full-name", "-z", "--", "."))
	cmd.Dir = dir
	scoped, err := filepath.Rel(dir, root)
	if err != nil {
		return nil, true
	}
	if scoped != "." {
		cmd.Args[len(cmd.Args)-1] = filepath.ToSlash(scoped) + "/"
	}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	output, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, true
	}
	data, readErr := io.ReadAll(io.LimitReader(output, trackedPathBytes+1))
	cut := len(data) > trackedPathBytes
	if cut || readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if readErr != nil || waitErr != nil && !cut {
		return nil, true
	}
	if cut {
		data = data[:trackedPathBytes]
	}
	prefix := ""
	if scoped != "." {
		prefix = filepath.ToSlash(scoped) + "/"
	}
	var result []string
	for len(data) > 0 {
		index := bytes.IndexByte(data, 0)
		if index < 0 {
			break
		}
		if name, ok := strings.CutPrefix(string(data[:index]), prefix); ok {
			result = append(result, name)
		}
		data = data[index+1:]
	}
	return result, cut
}
