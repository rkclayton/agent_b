package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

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
	if retained, _ := entry.Result["visualization_saved_path"].(string); retained != "" {
		path = retained
		offset, size = storedResultInt(entry.Result["visualization_saved_offset"]), storedResultInt(entry.Result["visualization_saved_bytes"])
	}
	if path != session.SavedToolResultDir+"/results-1.txt" && path != session.SavedToolResultDir+"/results-2.txt" {
		return "", false
	}
	if offset < 1 || size < 1 || size > tools.VisualizationSourceBytes+4096 {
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
