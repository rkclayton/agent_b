package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"harness/internal/session"
)

func TestVisualizationBoundsSelectedRowsAndKeepsNumericText33g(t *testing.T) {
	rows := make([]string, 500)
	for index := range rows {
		rows[index] = fmt.Sprintf(`{"name":"Item %d","total":9007199254740993,"cost":null}`, index)
	}
	content := `{"status":200,"body":{"rows":[` + strings.Join(rows, ",") + `]}}`
	tool := NewVisualization(func(item *session.Session, key string) (string, bool) {
		return content, item.ID == "main" && key == "result"
	})
	result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, map[string]any{
		"result_id": "result", "view": "table", "rows_path": "rows", "fields": []any{"name", "total", "cost"},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	view := result.Metadata["visualization"].(*visualizationData)
	if len(view.Rows) != visualizationRows || view.Observed != 500 || view.Partial || view.Rows[0][1].Text != "9007199254740993" || view.Rows[0][2] != nil {
		t.Fatalf("bounded rows=%d, partial=%v, first=%+v", len(view.Rows), view.Partial, view.Rows[0])
	}
	t.Logf("%d-byte response, %d source rows, %d retained rows", len(content), len(rows), len(view.Rows))
	if visualizationCellValue(json.Number("0e-100000000")) != nil {
		t.Fatal("out-of-range exponent was treated as a measure")
	}
}

func TestVisualizationCrossResultComparisonChecksDimensions33g(t *testing.T) {
	payload := func(period, unit, population, value string) string {
		return fmt.Sprintf(`{"status":200,"body":{"rows":[{"period":%q,"value":%s}],"units":%q,"population":%q}}`, period, value, unit, population)
	}
	sources := map[string]string{
		"current":  payload("This month", "USD", "All accounts", "1.2"),
		"previous": payload("Last month", "USD", "All accounts", "1.1"),
		"currency": payload("Last month", "CAD", "All accounts", "1.1"),
		"cohort":   payload("Last month", "USD", "Active accounts", "1.1"),
	}
	tool := NewVisualization(func(item *session.Session, key string) (string, bool) {
		content, present := sources[key]
		return content, present && item.ID == "main"
	})
	for _, baseline := range []string{"previous", "currency", "cohort", "absent"} {
		t.Run(baseline, func(t *testing.T) {
			world, err := tool.build(&session.Session{ID: "main"}, map[string]any{
				"result_id": "current", "baseline_result_id": baseline, "view": "comparison", "rows_path": "rows",
				"baseline_row": float64(0), "current_row": float64(0), "label": "period", "value": "value",
				"unit": "units", "population": "population",
			})
			if baseline != "previous" {
				if err == nil {
					t.Fatal("incompatible result was accepted")
				}
				return
			}
			if err != nil || world.Delta != "0.1" || world.Rows[0][0].Text != "Last month" {
				t.Fatalf("view=%+v err=%v", world, err)
			}
		})
	}
}

func TestVisualizationInfersAChartFromAuthorizedRows(t *testing.T) {
	tool := NewVisualization(func(_ *session.Session, id string) (string, bool) {
		return `{"status":200,"body":{"deliveries":[{"district":"North","shipment_id":38,"planned":12,"actual":9},{"district":"South","shipment_id":39,"planned":8,"actual":11}]}}`, id == "fixture"
	})
	got := tool.CallDetailed(t.Context(), &session.Session{ID: "fixture"}, map[string]any{"view": "comparison", "result_id": "fixture"})
	if got.Err != nil {
		t.Fatal(got.Err)
	}
	view := got.Metadata["visualization"].(*visualizationData)
	if strings.Join(view.Fields, ",") != "District,Planned,Actual" || view.Rows[1][2].Text != "11" {
		t.Fatalf("unexpected paired values: %+v", view)
	}
}

func TestVisualizationSummaryScansTheFullBound(t *testing.T) {
	var ids []any
	for n := range visualizationInputLimit {
		ids = append(ids, fmt.Sprintf("source-%d", n))
	}
	const recordsPerInput = visualizationScanRows / visualizationInputLimit
	rows := strings.Repeat(`{"value":1},`, recordsPerInput-1) + `{"value":2}`
	payload := `{"status":200,"body":[` + rows + "]}"
	tool := NewVisualization(func(_ *session.Session, _ string) (string, bool) { return payload, true })
	args := map[string]any{"result_ids": ids, "view": "summary", "aggregate": "sum", "value": "value"}
	result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
	want := fmt.Sprintf("Total %d across %d covered records from %d inputs.", visualizationScanRows+visualizationInputLimit, visualizationScanRows, visualizationInputLimit)
	if result.Err != nil || result.Content != want || result.Metadata != nil {
		t.Fatalf("summary=%+v, want %s", result, want)
	}
	t.Logf("scanned %d records from %d sources of %d bytes each; model received %d bytes", visualizationScanRows, visualizationInputLimit, len(payload), len(result.Content))
}

func TestBeforeAfterComparesStableTypedKeysAndBoundsExactChanges(t *testing.T) {
	const before = `{"status":200,"body":[{"id":"001","value":12,"state":{"a":1,"b":2}},{"id":"002","value":"old"},{"id":"003","value":true}]}`
	const after = `{"status":200,"body":[{"id":"003","value":true},{"id":"004","value":"new"},{"id":"001","value":null,"state":{"b":2,"a":1}}]}`
	sources := map[string]string{"before": before, "after": after}
	tool := NewVisualization(func(item *session.Session, key string) (string, bool) {
		content, exists := sources[key]
		return content, exists && item.ID == "main"
	})
	item := &session.Session{ID: "main"}
	args := map[string]any{
		"view": "before_after", "key": "id", "fields": []any{"value", "state"},
		"baseline_result_id": "before", "result_id": "after",
	}
	result := tool.CallDetailed(t.Context(), item, args)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	view := result.Metadata["visualization"].(*visualizationData)
	if len(view.Rows) != 3 || view.Partial ||
		view.Rows[0][0].Text != "001" || view.Rows[0][1].Text != "Value" || view.Rows[0][2].Text != "Changed" || view.Rows[0][4].Kind != "null" ||
		view.Rows[1][2].Text != "Removed" || view.Rows[1][4] != nil ||
		view.Rows[2][2].Text != "Added" || view.Rows[2][3] != nil {
		t.Fatalf("unexpected changes: %s", mustEncodeVisualization(t, view))
	}
	if result := tool.CallDetailed(t.Context(), &session.Session{ID: "other"}, args); result.Err == nil {
		t.Fatal("before/after read a result from a different chat")
	}
	sources["after"] = strings.Replace(after, `"status":200`, `"status":200,"cursor":{"more":true}`, 1)
	view, err := tool.build(item, args)
	if err != nil || !view.Partial || len(view.Rows) != 2 || view.Rows[1][2].Text != "Added" {
		t.Fatalf("partial result asserted unmatched removals: %s (%v)", mustEncodeVisualization(t, view), err)
	}
	sources["after"] = `{"status":200,"body":[{"id":"001"},{"id":"001"}]}`
	if _, err := tool.build(item, args); err == nil {
		t.Fatal("duplicate record key was accepted")
	}
	large := strings.Repeat("x", 2048)
	records := make([]map[string]any, 66)
	for i := range records {
		records[i] = map[string]any{"id": i, "value": large}
	}
	sources["before"] = `{"status":200,"body":[]}`
	sources["after"] = string(mustEncodeVisualization(t, map[string]any{"status": 200, "body": records}))
	args["fields"] = []any{"value"}
	view, err = tool.build(item, args)
	if err != nil || view.Observed != len(records) || !view.Partial || view.Loaded >= visualizationRows || view.Loaded < 60 ||
		view.Rows[view.Loaded-1][4].Text != large {
		t.Fatalf("comparison budget lost an exact value or reported the wrong coverage: %+v (%v)", view, err)
	}
	t.Logf("compared %d rows from a %d-byte fixture and retained %d full 2 KiB values", view.Observed, len(sources["after"]), view.Loaded)
}

func TestVisualizationInfersComparisonsAndReportsUnresolvedMappings(t *testing.T) {
	sources := map[string]string{
		"groups":    `{"status":200,"body":[{"team":"West","meters":7},{"team":"East","meters":3}]}`,
		"baseline":  `{"status":200,"source_label":"Baseline","body":{"readings":[{"station":"Oak","liters":5},{"station":"Pine","liters":8}]}}`,
		"updated":   `{"status":200,"source_label":"Current","body":{"readings":[{"station":"Pine","liters":11},{"station":"Oak","liters":0}]}}`,
		"ambiguous": `{"status":200,"body":{"sets":[{"zone":"West","loss":7,"gain":3},{"zone":"East","loss":1,"gain":2}]}}`,
		"arrays":    `{"status":200,"body":{"next":[{"a":"one"}],"previous":[{"a":"two"}]}}`,
		"empty":     `{"status":200,"body":{"rows":[]}}`,
	}
	tool := NewVisualization(func(_ *session.Session, id string) (string, bool) {
		body, found := sources[id]
		return body, found
	})
	chat := &session.Session{ID: "fixture"}
	groups, err := tool.build(chat, map[string]any{"view": "comparison", "result_id": "groups"})
	if err != nil || groups.Delta != "" || groups.Rows[1][1].Text != "3" {
		t.Fatalf("side by side groups: %+v (%v)", groups, err)
	}
	aligned, err := tool.build(chat, map[string]any{"view": "comparison", "result_ids": []any{"baseline", "updated"}})
	if err != nil || strings.Join(aligned.Fields, ",") != "Station,Baseline,Current" ||
		aligned.Rows[0][0].Text != "Pine" || aligned.Rows[0][1].Text != "8" || aligned.Rows[1][2].Text != "0" {
		t.Fatalf("aligned comparison: %+v (%v)", aligned, err)
	}
	for _, example := range []struct{ id, view, want string }{
		{"ambiguous", "bar", "choose value: gain, loss"}, {"arrays", "table", "choose rows_path: next, previous"},
		{"empty", "table", "rows_path selects an empty array"}, {"missing", "table", "source is unavailable"},
	} {
		_, err := tool.build(chat, map[string]any{"view": example.view, "result_id": example.id})
		if err == nil || !strings.Contains(err.Error(), example.want) {
			t.Errorf("%s: %v, want %q", example.id, err, example.want)
		}
	}
	chart, err := tool.build(chat, map[string]any{"view": "bar", "result_id": "ambiguous", "value": "loss"})
	if err != nil || chart.Rows[0][1].Text != "7" {
		t.Fatalf("chosen measure: %+v (%v)", chart, err)
	}
}

func TestVisualizationKeepsLocalTimesAndRejectsAnAmbiguousSpan(t *testing.T) {
	sources := map[string]string{
		"local": `{"status":200,"body":[{"openedAt":"2026-04-03T12:00:00","milestone":"Recovered"},{"openedAt":"2026-04-03T08:00:00.123456789","milestone":"Detect"}]}`,
		"mixed": `{"status":200,"body":[{"openedAt":"2026-04-03T12:00:00Z","milestone":"Recovered"},{"openedAt":"2026-04-03T08:00:00","milestone":"Detect"}]}`,
		"dst":   `{"status":200,"body":{"timezone":"America/Chicago","rows":[{"openedAt":"2026-11-01T01:30:00","milestone":"Detect"}]}}`,
	}
	tool := NewVisualization(func(_ *session.Session, id string) (string, bool) { return sources[id], true })
	for id, want := range map[string]string{"local": "", "mixed": "mixes", "dst": "ambiguous local time"} {
		view, err := tool.build(&session.Session{ID: "fixture"}, map[string]any{"view": "timeline", "result_id": id})
		if want != "" {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v", id, err)
			}
		} else if err != nil || view.AxisMode != "local" || view.Rows[0][0].Text != "2026-04-03T08:00:00.123456789" ||
			*view.Rows[1][0].Time-*view.Rows[0][0].Time != 14_399_877 {
			t.Errorf("local: %+v (%v)", view, err)
		}
	}
}

func mustEncodeVisualization(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
