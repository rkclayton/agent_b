package agent

import (
	"fmt"
	"strings"
	"testing"

	"harness/internal/session"
	"harness/internal/tools"
)

// Item 35d check 2, under item 38k: the tool refuses only HTML it cannot take (none, or too
// much), counted as invalid_args; an element it cannot fill is drawn as one line, not refused.
func TestVisualizationRefusalsAreInvalidArgs35d(t *testing.T) {
	tool := tools.NewVisualization(func(_ *session.Session, key string) (string, bool) { return "", false })
	for _, args := range []map[string]any{{}, {"html": "  "}, {"html": strings.Repeat("x", 17<<10)}} {
		result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
		if result.Err == nil {
			t.Fatalf("%d bytes were drawn", len(fmt.Sprint(args["html"])))
		}
		if class := ToolErrorClass("error: " + result.Err.Error()); class != ClassInvalidArgs {
			t.Fatalf("class %s for %q", class, result.Err)
		}
	}
	gone := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, map[string]any{"html": `<ab-table rows="gone"></ab-table>`})
	if gone.Err != nil || !strings.Contains(gone.Content, "table not drawn · gone is not a JSON result of this chat") {
		t.Fatalf("a missing source: %+v", gone)
	}
}
