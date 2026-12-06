package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"harness/internal/session"
)

// Item 348 check 5: 28 open rows — 18 Critical, 10 Warning, one opened in the
// window, six on one target and rule — counted from the rows themselves;
// names from the rows or a lookup, the rest marked unresolved; a cut source
// says its counts are partial.
func TestAggregateCountsTheRetainedRows348(t *testing.T) {
	rows := []any{}
	for index := range 28 {
		severity := "Warning"
		if index < 18 {
			severity = "Critical"
		}
		target, rule := fmt.Sprintf("host-%d", index%9), fmt.Sprintf("rule-%d", index%5)
		if index < 6 {
			target, rule = "host-shared", "rule-disk"
		}
		opened := "2026-12-01T08:00:00Z"
		if index == 27 {
			opened = "2026-12-06T10:30:00Z"
		}
		row := map[string]any{"id": fmt.Sprint(index), "severity": severity, "target": target, "rule": rule, "opened_at": opened, "entity": fmt.Sprintf("e-%d", index%4)}
		if index%4 == 0 {
			row["entity_name"] = fmt.Sprintf("Entity %d", index%4)
		}
		rows = append(rows, row)
	}
	full, _ := json.Marshal(map[string]any{"status": 200, "body": map[string]any{"items": rows}, "cursor": map[string]any{"more": false}})
	cut, _ := json.Marshal(map[string]any{"status": 200, "body": map[string]any{"items": rows[:10]}, "cursor": map[string]any{"more": true}})
	lookup, _ := json.Marshal(map[string]any{"coverage": "PARTIAL: 1 of 2 distinct targets fully read", "results": map[string]any{"e-1": map[string]any{"id": "e-1", "name": "Entity 1"}}})
	tool := NewCallService(nil)
	tool.SetResultSource(func(_ *session.Session, id string) (string, bool) {
		switch id {
		case "full":
			return string(full), true
		case "cut":
			return string(cut), true
		case "lookup":
			return string(lookup), true
		}
		return "", false
	})
	item := &session.Session{ID: "chat"}
	detail := tool.CallDetailed(context.Background(), item, map[string]any{"aggregate": map[string]any{
		"result_id": "full", "rows": "body.items[]", "group_by": []any{"severity"}, "repeated": []any{"target", "rule"},
		"window": map[string]any{"field": "opened_at", "from": "2026-12-06T00:00:00Z", "to": "2026-12-07T00:00:00Z"},
		"names":  map[string]any{"id": "entity", "name": "entity_name", "lookup": map[string]any{"result_id": "lookup", "rows": "results.*", "id": "id", "name": "name"}},
	}})
	if detail.Err != nil {
		t.Fatal(detail.Err)
	}
	var out aggregateResult
	if err := json.Unmarshal([]byte(detail.Content), &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 28 || len(out.Groups) != 2 || out.Groups[0].Key["severity"] != "Critical" || out.Groups[0].Count != 18 || out.Groups[1].Count != 10 {
		t.Fatalf("groups: %+v", out.Groups)
	}
	if *out.OpenAtQuery != 28 || *out.OpenedInWindow != 1 || !strings.Contains(out.Summary, "28 open at query, 1 opened in the window") {
		t.Fatalf("window: %s", out.Summary)
	}
	if len(out.Repeated) != 1 || out.Repeated[0].Count != 6 || !strings.Contains(out.RepeatedNote, "do not show a duplicate condition") {
		t.Fatalf("repeated: %+v", out.Repeated)
	}
	resolved := out.Names["resolved"].(map[string]any)
	unresolved := out.Names["unresolved"].([]any)
	if resolved["e-0"] != "Entity 0" || resolved["e-1"] != "Entity 1" || len(unresolved) != 2 || out.Names["lookup_complete"] != false {
		t.Fatalf("names: %+v", out.Names)
	}
	if !out.SourceComplete || strings.HasPrefix(out.Summary, "PARTIAL") {
		t.Fatal("a whole source was called partial")
	}
	// the same request twice gives the same figures
	again := tool.CallDetailed(context.Background(), item, map[string]any{"aggregate": map[string]any{"result_id": "full", "rows": "body.items[]", "group_by": []any{"severity", "target"}}})
	twice := tool.CallDetailed(context.Background(), item, map[string]any{"aggregate": map[string]any{"result_id": "full", "rows": "body.items[]", "group_by": []any{"severity", "target"}}})
	if again.Content != twice.Content {
		t.Fatal("aggregation is not deterministic")
	}
	// a partial page: the counts say they cover only what was read
	partial := tool.CallDetailed(context.Background(), item, map[string]any{"aggregate": map[string]any{"result_id": "cut", "rows": "body.items[]", "group_by": []any{"severity"}}})
	if !strings.Contains(partial.Content, "PARTIAL SOURCE") || !strings.Contains(partial.Content, `"total":10`) {
		t.Fatalf("partial source: %s", partial.Content)
	}
	if detail := tool.CallDetailed(context.Background(), item, map[string]any{"aggregate": map[string]any{"result_id": "elsewhere", "rows": "body.items[]"}}); detail.Err == nil {
		t.Fatal("a result outside this chat was counted")
	}
}
