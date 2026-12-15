package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

// visualizationFrame serves one finished frame (item 38k) as its own sealed document:
// no script runs, nothing loads from outside the app, no form submits, and a link opens
// only in a new window on his click. The page reads its height; nothing in it reaches out.
func (s *Server) visualizationFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	query := r.URL.Query()
	id, key := query.Get("session"), query.Get("entry_key")
	if id == "" || !strings.HasPrefix(key, "tool:") || len(id) > 160 || len(key) > 256 {
		http.NotFound(w, r)
		return
	}
	entry, ok := s.retainedToolResult(id, key)
	if !ok && s.replay == nil && s.registry != nil && s.registry.Has(id) {
		if _, _, hydrated := s.openProjectedChat(id); hydrated {
			entry, ok = s.retainedToolResult(id, key)
		}
	}
	record, _ := entry.Result["visualization"].(map[string]any)
	body, _ := record["html"].(string)
	if !ok || entry.Name != "visualization" || entry.Result["ok"] != true || record == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", frameSeal)
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="color-scheme" content="dark"><link rel="stylesheet" href="/static/css/frame.css"></head><body class="ab-frame">%s</body></html>`, body)
}

// frameSeal is the frame's own policy. allow-same-origin without allow-scripts lets the
// page measure the frame and leaves the frame unable to run anything.
const frameSeal = "sandbox allow-same-origin allow-popups allow-popups-to-escape-sandbox; default-src 'none'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// VisualizationSource resolves a successful authorized result in the active chat.
func (s *Server) VisualizationSource(item *session.Session, id string) (string, bool) {
	if s.projector == nil {
		return "", false
	}
	entry, ok := s.projector.RecentToolResult(item.ID, "tool:"+id)
	if !ok || entry.Result["ok"] != true {
		return "", false
	}
	digest, _ := entry.Result["visualization_source_sha256"].(string)
	if digest == "" {
		if entry.Result["result_too_large"] == true {
			return "", false
		}
		return visualizationEntrySource(entry, entry.Content)
	}
	// Files rotate at a fixed bound. Verify the archived range before use so
	// an overwritten location can never be mistaken for this response.
	path, _ := entry.Result["saved_path"].(string)
	offset, size := storedResultInt(entry.Result["saved_offset"]), storedResultInt(entry.Result["saved_bytes"])
	if retained, _ := entry.Result["saved_storage_path"].(string); retained != "" {
		path, offset = retained, storedResultInt(entry.Result["saved_storage_offset"])
	}
	if retained, _ := entry.Result["visualization_saved_path"].(string); retained != "" {
		path = retained
		offset, size = storedResultInt(entry.Result["visualization_saved_offset"]), storedResultInt(entry.Result["visualization_saved_bytes"])
	}
	if session.IsImmutableResultID(path) {
		if offset != 1 || size < 1 || size > tools.RetainedSourceLimit(entry.Name) {
			return "", false
		}
		content, err := item.ReadRetainedResult(path)
		if err != nil || len(content) != size || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
			return "", false
		}
		return visualizationEntrySource(entry, string(content))
	}
	if path != session.SavedToolResultDir+"/results-1.txt" && path != session.SavedToolResultDir+"/results-2.txt" {
		return "", false
	}
	if offset < 1 || size < 1 || size > tools.RetainedSourceLimit(entry.Name) {
		return "", false
	}
	filename := filepath.Join(item.ToolResultDirectory(), filepath.Base(path))
	if info, err := os.Lstat(filename); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	file, err := os.Open(filename)
	if err != nil {
		return "", false
	}
	defer file.Close()
	content := make([]byte, size)
	if _, err := file.ReadAt(content, int64(offset-1)); err != nil || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
		return "", false
	}
	return visualizationEntrySource(entry, string(content))
}

func visualizationEntrySource(entry projection.ChatEntry, content string) (string, bool) {
	source, ok := tools.VisualizationResult(entry.Name, content)
	if !ok || entry.Args == nil {
		return source, ok
	}
	args := *entry.Args
	var label string
	switch entry.Name {
	case "read_file":
		if path, _ := args["path"].(string); path != "" {
			label = filepath.Base(path)
		}
	case "call_service":
		label, _ = args["service"].(string)
		if strings.ContainsAny(label, "/\\:@?#") {
			label = ""
		}
	}
	if label != "" && len(label) <= 100 && strings.HasPrefix(strings.TrimSpace(source), "{") {
		encoded, _ := json.Marshal(label)
		source = `{"source_label":` + string(encoded) + "," + strings.TrimSpace(source)[1:]
	}
	return source, true
}

func storedResultInt(value any) int {
	switch value := value.(type) {
	case int:
		return value
	case float64:
		if value > 0 && value <= 64<<20 {
			return int(value)
		}
	}
	return 0
}
