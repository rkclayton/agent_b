package agent

import (
	"os"
	"path/filepath"
	"strings"

	"harness/internal/config"
	"harness/internal/delivery"
	"harness/internal/session"
	"harness/internal/tools"
)

type declaredOutput struct {
	root, path, location, rootID string
	info                         os.FileInfo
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

func declaredOutputs(workspace string, values []any, trusted ...config.TrustedFolder) []declaredOutput {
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
		target, ok := declaredOutputLocation(root, path, trusted)
		if !ok {
			continue
		}
		info, err := os.Stat(filepath.Join(target.root, target.path))
		if err == nil || os.IsNotExist(err) {
			target.info = info
			outputs = append(outputs, target)
		}
	}
	return outputs
}

func declaredOutputLocation(workspace, requested string, trusted []config.TrustedFolder) (declaredOutput, bool) {
	requested = filepath.FromSlash(requested)
	if !filepath.IsAbs(requested) {
		_, path, ok := outputPath(workspace, requested)
		return declaredOutput{root: workspace, path: path, location: "workspace"}, ok
	}
	// Compare the supplied absolute name lexically before opening anything.
	// A same-named file in another trusted folder is never probed.
	check := func(root, location string) (declaredOutput, bool) {
		relative, err := filepath.Rel(root, requested)
		if err != nil || !filepath.IsLocal(relative) {
			return declaredOutput{}, false
		}
		resolvedRoot, err := session.RealPath(root)
		if err != nil {
			return declaredOutput{}, false
		}
		_, relative, ok := outputPath(resolvedRoot, relative)
		return declaredOutput{root: resolvedRoot, path: relative, location: location, rootID: delivery.EvidenceRootID(root)}, ok
	}
	if target, ok := check(workspace, "workspace"); ok {
		return target, true
	}
	for _, folder := range trusted {
		if target, ok := check(folder.Path, "approved"); ok {
			return target, true
		}
	}
	return declaredOutput{}, false
}

func completedOutputs(outputs []declaredOutput) map[string]any {
	if len(outputs) == 0 {
		return nil
	}
	var files []any
	seen := make(map[string]bool, len(outputs))
	for _, output := range outputs {
		resolved, relative, ok := outputPath(output.root, output.path)
		key := delivery.EvidenceRootID(output.root) + "/" + strings.ToLower(relative)
		if !ok || seen[key] {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if output.info != nil && os.SameFile(output.info, info) && output.info.Size() == info.Size() && output.info.ModTime().Equal(info.ModTime()) {
			continue
		}
		evidence := delivery.VerifyOutput(output.root, relative, output.location)
		if evidence != nil {
			if output.location == "approved" {
				evidence["root_id"] = output.rootID
			}
			evidence["explicit"] = true
			if output.info != nil {
				evidence["existing"] = true
			}
			seen[key] = true
			files = append(files, evidence)
		}
	}
	if len(files) == 0 {
		return nil
	}
	return map[string]any{"files": files}
}
