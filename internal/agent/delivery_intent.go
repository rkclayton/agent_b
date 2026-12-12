package agent

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"harness/internal/delivery"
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

func (x *runState) recordArtifact(name string, bytes int64, explicit bool) {
	key := artifactPathKey(name)
	if key == "" {
		return
	}
	previous, known := x.produced[key]
	if known || len(x.produced) < maxRunArtifactCandidates {
		x.produced[key] = delivery.Source{Path: name, Bytes: bytes, Explicit: explicit || previous.Explicit}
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
