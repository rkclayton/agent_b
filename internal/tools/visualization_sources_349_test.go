package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"harness/internal/session"
)

// Item 349 check 3: a call with two sources names both and the one retry that
// works, never implying a chart was drawn; an exact count from aggregate is a
// chart source whose partial coverage stays visible.
func TestVisualizationSourcesAreActionable349(t *testing.T) {
	count, _ := json.Marshal(aggregateResult{Summary: "PARTIAL SOURCE: 10 rows", Status: 200, Cursor: sourceCursor{More: true}, Total: 10,
		Groups: []aggregateGroup{{Key: map[string]string{"severity": "Critical"}, Count: 7}, {Key: map[string]string{"severity": "Warning"}, Count: 3}}})
	tool := NewVisualization(func(_ *session.Session, id string) (string, bool) { return string(count), id == "count-call" })
	item := &session.Session{ID: "chat"}
	detail := tool.CallDetailed(context.Background(), item, map[string]any{"result_id": "count-call", "result_ids": []any{"count-call", "other"}, "view": "bar", "label": "severity", "value": "count"})
	if detail.Err == nil {
		t.Fatal("two sources were accepted")
	}
	message := detail.Err.Error()
	for _, want := range []string{"nothing was drawn", "result_id and result_ids", `only result_ids ["count-call","other"]`, `label "severity"`, `value "count"`} {
		if !strings.Contains(message, want) {
			t.Fatalf("the error lacks %q: %s", want, message)
		}
	}
	if none := tool.CallDetailed(context.Background(), item, map[string]any{"view": "bar"}); none.Err == nil || !strings.Contains(none.Err.Error(), "send result_id") {
		t.Fatalf("no source: %v", none.Err)
	}
	drawn := tool.CallDetailed(context.Background(), item, map[string]any{"result_id": "count-call", "rows_path": "groups", "view": "bar", "label": "severity", "value": "count"})
	if drawn.Err != nil {
		t.Fatal(drawn.Err)
	}
	view, _ := drawn.Metadata["visualization"].(*visualizationData)
	if view == nil || !view.Partial || !strings.Contains(drawn.Content, "Visualization selected") {
		t.Fatalf("the count's coverage was lost: %+v %q", view, drawn.Content)
	}
}
