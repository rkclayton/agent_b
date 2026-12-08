package agent

import (
	"testing"

	"harness/internal/session"
	"harness/internal/tools"
)

// Item 35d check 2: the visualization tool's refusals of its arguments are counted as
// invalid_args, whatever field names they list; a missing source stays not_found.
func TestVisualizationRefusalsAreInvalidArgs35d(t *testing.T) {
	source := `{"status":200,"body":[{"time":"2026-12-01T10:00:00Z","blocked_by":"denied-list","n":1},{"time":"2026-12-02T10:00:00Z","blocked_by":"x","n":2}]}`
	tool := tools.NewVisualization(func(_ *session.Session, key string) (string, bool) { return source, key == "rows" })
	for _, args := range []map[string]any{
		{"result_id": "rows", "view": "bar", "label": "day", "aggregate": "count"},
		{"result_id": "rows", "view": "table", "fields": []any{"siteName"}},
		{"result_id": "rows", "view": "pie", "label": "time", "value": "n", "value2": "n"},
		{"result_id": "rows", "view": "comparison", "value": "n"},
	} {
		result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
		if result.Err == nil {
			t.Fatalf("%v was drawn", args)
		}
		if class := ToolErrorClass("error: " + result.Err.Error()); class != ClassInvalidArgs {
			t.Fatalf("%v: class %s for %q", args, class, result.Err)
		}
	}
	missing := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, map[string]any{"result_id": "gone", "view": "table"})
	if class := ToolErrorClass("error: " + missing.Err.Error()); class != ClassNotFound {
		t.Fatalf("a missing source: class %s for %q", class, missing.Err)
	}
}
