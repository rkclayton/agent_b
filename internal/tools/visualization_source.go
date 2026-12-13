package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// VisualizationResult decodes only a response already returned to this chat.
func VisualizationResult(name, content string) (string, bool) {
	if len(content) > RetainedSourceLimit(name) {
		return "", false
	}
	if strings.HasPrefix(content, "Visualization result_id: ") {
		_, content, _ = strings.Cut(content, "\n")
	}
	if name == "call_service" || ((name == "read_file" || name == "fetch_url") && strings.HasPrefix(content, "[visualization JSON]\n")) {
		content = strings.TrimPrefix(content, "[visualization JSON]\n")
		var envelope struct {
			Body    json.RawMessage `json:"body"`
			Status  int             `json:"status"`
			Receipt string          `json:"receipt"`
			Targets json.RawMessage `json:"targets"`
			Groups  json.RawMessage `json:"groups"`
		}
		decoder := json.NewDecoder(strings.NewReader(content))
		if err := decoder.Decode(&envelope); err != nil ||
			envelope.Status < 200 || envelope.Status >= 300 {
			return "", false
		}
		if !structuredJSON(envelope.Body) && (name != "call_service" ||
			!(envelope.Receipt != "" && structuredJSON(envelope.Targets) || structuredJSON(envelope.Groups))) {
			return "", false
		}
		return content[:decoder.InputOffset()], true
	}
	switch name {
	case "read_file":
		digest, rest, found := strings.Cut(content, "\n")
		if !found || !strings.HasPrefix(digest, "[file sha256=") {
			return "", false
		}
		header, payload, found := strings.Cut(rest, "\n")
		if !found || !strings.Contains(header, "more=false") ||
			(!strings.HasPrefix(header, "[byte window: offset=1 ") && !strings.HasPrefix(header, "[line window: line=1 ")) {
			return "", false
		}
		lines := strings.Split(strings.TrimSuffix(payload, "\n"), "\n")
		for i, line := range lines {
			before, after, ok := strings.Cut(line, ": ")
			if !ok || before != fmt.Sprint(i+1) {
				return "", false
			}
			lines[i] = after
		}
		return visualizationEnvelope(strings.Join(lines, "\n"), "")
	case "fetch_url":
		if !strings.HasPrefix(content, "[BEGIN UNTRUSTED FETCHED CONTENT]\n") {
			return "", false
		}
		header, body, found := strings.Cut(content, "\n> ")
		if !found || !strings.Contains(header, "\nwindow_offset: 1\n") || !strings.Contains(header, "\nmore: false") ||
			!strings.Contains(header, "\nsource_truncated: false\n") {
			return "", false
		}
		body, _, found = strings.Cut(body, "\n[END UNTRUSTED FETCHED CONTENT]")
		if !found {
			return "", false
		}
		_, source, _ := strings.Cut(header, "\nsource: ")
		source, _, _ = strings.Cut(source, "\n")
		return visualizationEnvelope(strings.ReplaceAll(body, "\n> ", "\n"), source)
	}
	return "", false
}

// RetainedSourceLimit reuses the larger batch receipt bound for service inputs.
// Derived results still fit the existing visualization source limit.
func RetainedSourceLimit(name string) int {
	if name == "call_service" {
		return HelperResultBytes
	}
	return VisualizationSourceBytes + 4096
}

func structuredJSON(body []byte) bool {
	value := strings.TrimSpace(string(body))
	return (strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{")) && json.Valid([]byte(value))
}

func visualizationEnvelope(body, source string) (string, bool) {
	if len(body) > VisualizationSourceBytes || !structuredJSON([]byte(body)) {
		return "", false
	}
	link, _ := json.Marshal(visualizationLink(source))
	return `{"status":200,"source_link":` + string(link) + `,"body":` + body + "}", true
}

// VisualizationSourceShape reports a few field names without returning records.
func VisualizationSourceShape(raw string) string {
	var source visualizationSource
	if err := json.NewDecoder(strings.NewReader(raw)).Decode(&source); err != nil {
		return ""
	}
	describe := func(value any) string {
		rows, _ := value.([]any)
		if len(rows) == 0 {
			return ""
		}
		record, _ := rows[0].(map[string]any)
		names := make([]string, 0, len(record))
		for key := range record {
			if len(key) <= 100 {
				names = append(names, key)
			}
		}
		sort.Strings(names)
		fields, _ := json.Marshal(names[:min(8, len(names))])
		return fmt.Sprintf("%d rows with fields %s", len(rows), fields)
	}
	if text := describe(source.Body); text != "" {
		return text
	}
	root, _ := source.Body.(map[string]any)
	keys := make([]string, 0, len(root))
	for key, value := range root {
		if _, ok := value.([]any); ok && len(key) <= 100 {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys[:min(4, len(keys))] {
		if text := describe(root[key]); text != "" {
			parts = append(parts, fmt.Sprintf("%q: %s", key, text))
		}
	}
	return strings.Join(parts, "; ")
}
