package web

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"harness/internal/frame"
	"harness/internal/projection"
	"harness/internal/tools"
)

// Only re-render data-backed elements if the original snapshot can be reproduced.
func (s *Server) displayFrame(id string, e projection.ChatEntry) (frame.Frame, bool) {
	saved, _ := e.Result["visualization"].(map[string]any)
	if saved == nil || e.Name != "visualization" || e.Args == nil {
		return frame.Frame{}, false
	}
	src, _ := (*e.Args)["html"].(string)
	if src == "" {
		return frame.Frame{}, false
	}
	var source frame.Source
	if strings.Contains(strings.ToLower(src), "rows") || strings.Contains(strings.ToLower(src), "<ab-steps") {
		if s.registry != nil {
			if item, ok := s.registry.Get(id); ok {
				source = tools.NewVisualization(s.VisualizationSource).ExportSource(item)
				var tasks []frame.Task
				for _, t := range item.TaskItems() {
					tasks = append(tasks, frame.Task{Text: t.Text, Status: t.Status})
				}
				source.Tasks = func() []frame.Task { return tasks }
				read := source.Rows
				cache := map[[2]string]frame.Table{}
				source.Rows = func(id, path string) (frame.Table, error) {
					key := [2]string{id, path}
					if table, ok := cache[key]; ok {
						return table, nil
					}
					table, err := read(id, path)
					if err == nil {
						cache[key] = table
					}
					return table, err
				}
			}
		}
		old, err := frame.Build(src, source)
		if err != nil || old.HTML != saved["html"] {
			return frame.Frame{}, false
		}
	}
	f, err := frame.BuildDisplay(src, source)
	return f, err == nil
}
func (s *Server) displayEntry(id string, e *projection.ChatEntry) bool {
	f, ok := s.displayFrame(id, *e)
	if !ok {
		return false
	}
	e.Result = maps.Clone(e.Result)
	e.Result["visualization"] = f.Record()
	return true
}
func (s *Server) displaySnapshot(id string, snap projection.Snapshot) projection.Snapshot {
	copied := false
	for i, e := range snap.Chat {
		if !s.displayEntry(id, &e) {
			continue
		}
		if !copied {
			snap.Chat = slices.Clone(snap.Chat)
			copied = true
		}
		snap.Chat[i] = e
	}
	return snap
}
func (s *Server) displayPatch(p projection.Patch) projection.Patch {
	copied := false
	for i, op := range p.Operations {
		if (op.Path != "/chat" && !strings.HasPrefix(op.Path, "/chat/")) || !bytes.Contains(op.Value, []byte(`"visualization"`)) {
			continue
		}
		var e projection.ChatEntry
		if json.Unmarshal(op.Value, &e) != nil || !s.displayEntry(p.SessionID, &e) {
			continue
		}
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		if !copied {
			p.Operations = slices.Clone(p.Operations)
			copied = true
		}
		p.Operations[i].Value = b
	}
	return p
}
