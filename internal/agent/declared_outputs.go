package agent

import (
	"os"
	"path/filepath"
	"strings"

	"harness/internal/session"
	"harness/internal/tools"
)

type declaredOutput struct {
	path string
	info os.FileInfo
}

func outputPath(root, requested string) (string, string, bool) {
	if requested == "" || len(requested) > 1024 || filepath.IsAbs(requested) || strings.ContainsAny(requested, ":\x00") || harnessOwnedChatPath(requested) {
		return "", "", false
	}
	resolved, err := tools.Resolve(root, requested)
	if err != nil {
		return "", "", false
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == "." || harnessOwnedChatPath(relative) {
		return "", "", false
	}
	for _, part := range strings.Split(filepath.ToSlash(relative), "/") {
		if strings.EqualFold(part, savedToolResultDir) {
			return "", "", false
		}
	}
	return resolved, filepath.ToSlash(relative), true
}

func declaredOutputs(workspace string, values []any) []declaredOutput {
	if len(values) == 0 {
		return nil
	}
	root, err := session.RealPath(workspace)
	if err != nil {
		return nil
	}
	var outputs []declaredOutput
	for _, value := range values[:min(len(values), tools.MaxDeclaredDeliverables)] {
		path, _ := value.(string)
		resolved, _, ok := outputPath(root, path)
		if !ok {
			continue
		}
		info, err := os.Stat(resolved)
		if err == nil || os.IsNotExist(err) {
			outputs = append(outputs, declaredOutput{path, info})
		}
	}
	return outputs
}

func completedOutputs(workspace string, outputs []declaredOutput) map[string]any {
	if len(outputs) == 0 {
		return nil
	}
	root, err := session.RealPath(workspace)
	if err != nil {
		return nil
	}
	var files []any
	seen := make(map[string]bool, len(outputs))
	for _, output := range outputs {
		resolved, relative, ok := outputPath(root, output.path)
		if !ok || seen[strings.ToLower(relative)] {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if output.info != nil && os.SameFile(output.info, info) && output.info.Size() == info.Size() && output.info.ModTime().Equal(info.ModTime()) {
			continue
		}
		seen[strings.ToLower(relative)] = true
		files = append(files, map[string]any{"path": relative, "bytes": info.Size()})
	}
	if len(files) == 0 {
		return nil
	}
	return map[string]any{"files": files}
}
