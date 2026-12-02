package web

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"harness/internal/session"
	"harness/internal/tools"
)

// VisualizationSource resolves only a successful service response in the active chat.
func (s *Server) VisualizationSource(item *session.Session, id string) (string, bool) {
	if s.projector == nil {
		return "", false
	}
	entry, ok := s.projector.RecentToolResult(item.ID, "tool:"+id)
	if !ok || entry.Name != "call_service" || entry.Result["ok"] != true {
		return "", false
	}
	digest, _ := entry.Result["visualization_source_sha256"].(string)
	if digest == "" {
		return entry.Content, entry.Content != "" && entry.Result["result_too_large"] != true
	}
	// Files rotate at a fixed bound. Verify the archived range before use so
	// an overwritten location can never be mistaken for this response.
	path, _ := entry.Result["saved_path"].(string)
	if path != session.SavedToolResultDir+"/results-1.txt" && path != session.SavedToolResultDir+"/results-2.txt" {
		return "", false
	}
	offset, size := storedResultInt(entry.Result["saved_offset"]), storedResultInt(entry.Result["saved_bytes"])
	if offset < 1 || size < 1 || size > tools.VisualizationSourceBytes {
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
	return string(content), true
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
