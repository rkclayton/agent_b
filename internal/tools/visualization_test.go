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
