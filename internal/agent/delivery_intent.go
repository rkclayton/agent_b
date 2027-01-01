package agent

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"harness/internal/delivery"
	"harness/internal/frame"
)

const maxRunArtifactCandidates = 256

var deliveryLink = regexp.MustCompile("`[^`]*`|\\[[^\\]\\r\\n]+\\]\\((<[^<>\\r\\n]+>|[^()\\s]+)\\)")

func explicitArtifact(tool string, args, file map[string]any, single bool) bool {
	if marked, _ := file["explicit"].(bool); marked || tool == "call_service" || tool == "image" || tool == "shell" && single {
		return true
	}
	name, _ := file["path"].(string)
	key := artifactPathKey(name)
	outputs, _ := args["deliverables"].([]any)
	for _, output := range outputs {
		path, _ := output.(string)
		if key != "" && artifactPathKey(path) == key {
			return true
		}
	}
	return false
}

func (x *runState) recordArtifact(name string, bytes int64, explicit bool, digest string) {
	key := artifactPathKey(name)
	if key == "" {
		return
	}
	previous, known := x.produced[key]
	if known || len(x.produced) < maxRunArtifactCandidates {
		x.produced[key] = delivery.Source{Path: name, Bytes: bytes, Explicit: explicit || previous.Explicit, SHA256: digest, Existing: previous.Existing}
	}
}

func (x *runState) recordToolOutput(item *runToolResult) {
	if record, ok := item.metadata["visualization"].(map[string]any); ok && len(x.produced) < maxRunArtifactCandidates {
		if markup, ok := record["html"].(string); ok && markup != "" {
			if src, _ := item.args["html"].(string); src != "" {
				if f, err := frame.BuildDisplay(src, frame.Source{}); err == nil && len(f.Errors) == 0 {
					markup = f.HTML
				}
			}
			title, body := frame.StaticBody(markup)
			page := delivery.Page(title, body)
			x.produced["page:"+page.Path] = page
		}
	}
	file, _ := item.metadata["file"].(map[string]any)
	files, _ := item.metadata["files"].([]any)
	var receipts []string
	add := func(entry map[string]any, single bool) {
		name, _ := entry["path"].(string)
		if name == "" {
			return
		}
		size, _ := entry["bytes"].(int64)
		digest, _ := entry["sha256"].(string)
		location, _ := entry["location"].(string)
		if location != "approved" {
			key := artifactPathKey(name)
			_, known := x.produced[key]
			x.recordArtifact(name, size, explicitArtifact(item.call.Name, item.args, entry, single), digest)
			if source, ok := x.produced[key]; ok && !known {
				source.Existing = item.existed || entry["existing"] == true
				x.produced[key] = source
			}
			delete(entry, "existing")
		}
		if digest != "" {
			folder := "this chat's folder"
			if location == "approved" {
				folder = "the approved folder explicitly named in the command"
			}
			receipts = append(receipts, fmt.Sprintf("Verified write: %q in %s (%d bytes).", name, folder, size))
		}
	}
	add(file, true)
	for _, value := range files {
		entry, _ := value.(map[string]any)
		add(entry, false)
	}
	if len(receipts) > 0 {
		item.content += "\n" + strings.Join(receipts, "\n")
	} else if declared, _ := item.args["deliverables"].([]any); len(declared) > 0 {
		item.content += "\nOutput location is unverified."
	}
}

func artifactPathKey(name string) string {
	slash := strings.ReplaceAll(name, `\`, "/")
	if slash == "" || strings.HasPrefix(slash, "/") || strings.ContainsAny(slash, ":?#\x00\r\n") {
		return ""
	}
	for _, part := range strings.Split(slash, "/") {
		if part == ".." {
			return ""
		}
	}
	return strings.ToLower(path.Clean(slash))
}

func deliveryCandidates(produced map[string]delivery.Source, answer string) []delivery.Source {
	explicit := make(map[string]delivery.Source)
	for key, file := range produced {
		if file.Explicit {
			explicit[key] = file
		}
	}
	var fence byte
	for _, line := range strings.Split(answer, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == 0 {
				fence = line[0]
			} else if fence == line[0] {
				fence = 0
			}
			continue
		}
		if fence != 0 {
			continue
		}
		for _, link := range deliveryLink.FindAllStringSubmatch(line, -1) {
			name, err := url.PathUnescape(strings.Trim(link[1], "<>"))
			key := artifactPathKey(name)
			if file, found := produced[key]; err == nil && found {
				explicit[key] = file
			}
		}
	}
	return delivery.SortedSources(explicit)
}
