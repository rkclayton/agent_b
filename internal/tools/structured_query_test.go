package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"harness/internal/session"
)

func TestStructuredQueryForecast37h(t *testing.T) {
	hours := func(day int) []map[string]any {
		rows := make([]map[string]any, 8)
		for hour := range rows {
			rows[hour] = map[string]any{
				"time": fmt.Sprintf("2026-12-%02dT%02d:00:00-06:00", day, hour),
				"rain": json.Number("2.54"), "unit": "mm", "gust": 30 + day + hour,
				"wind": []string{"N", "S"}[hour%2],
			}
		}
		return rows
	}
	days := []any{map[string]any{"hours": hours(5)}, map[string]any{"hours": hours(7)}}
	days[1].(map[string]any)["hours"].([]map[string]any)[0]["gust"] = nil
	source, _ := json.Marshal(map[string]any{"status": 200, "body": map[string]any{"days": days}})
	results := map[string]string{"forecast": string(source)}
	tool := NewCallService(nil)
	tool.SetResultSource(func(item *session.Session, id string) (string, bool) {
		value, found := results[id]
		return value, found && item.ID == "owner"
	})
	owner := &session.Session{ID: "owner"}
	inspect := structuredFixtureCall(t, tool, owner, `{"mode":"inspect","result_id":"forecast","rows":"body.days[].hours[]","offset":9,"limit":1}`)
	if inspect.Err != nil || !strings.Contains(inspect.Content, `"row_count":16`) || !strings.Contains(inspect.Content, `"next_offset":10`) || !strings.Contains(inspect.Content, `2026-12-07T00:00:00-06:00`) {
		t.Fatalf("inspect did not report exact schema, page and cursor: %+v", inspect)
	}
	plan := `{"mode":"compute","result_id":"forecast","rows":"body.days[].hours[]","day":"time","timezone":"America/Chicago",
		"sort":[{"field":"time","desc":true}],"measures":[
		{"as":"hours","op":"count"},
		{"as":"rain","op":"sum","field":"rain","unit_field":"unit","from_unit":"mm","unit":"in","factor":0.03937007874015748,"places":2},
		{"as":"gust","op":"max","field":"gust","unit":"mph"},
		{"as":"direction","op":"most_common","field":"wind","ties":"all"}]}`
	computed := structuredFixtureCall(t, tool, owner, plan)
	var derived structuredResult
	if computed.Err != nil || json.Unmarshal([]byte(computed.Content), &derived) != nil {
		t.Fatalf("compute failed: %+v", computed)
	}
	if derived.Count != 2 || derived.Coverage.Included != 16 || !derived.Coverage.SourceComplete || derived.Plan.ResultID != "forecast" {
		t.Fatalf("wrong coverage or lineage: %+v", derived)
	}
	row := derived.Body[0]
	if row["time"] != "2026-12-07" || row["rain"] != 0.8 || row["rain_unit"] != "in" || row["gust"] != float64(44) || row["gust_covered"] != float64(7) || row["gust_missing"] != float64(1) || fmt.Sprint(row["direction"]) != "[N S]" ||
		derived.Body[1]["time"] != "2026-12-05" || derived.Body[1]["gust"] != float64(42) || derived.Body[1]["hours"] != float64(8) {
		t.Fatalf("unexpected forecast results: %+v", derived.Body)
	}
	preview, err := StructuredResultPreview(computed.Content, "derived", "result-record")
	if err != nil || len(preview) >= structuredPreviewBytes || !strings.Contains(preview, `"result_id":"derived"`) ||
		!strings.Contains(preview, `"record_id":"result-record"`) || !strings.Contains(preview, `"source_id":"forecast"`) ||
		strings.Contains(preview, `2026-12-06`) {
		t.Fatalf("preview does not match retained result: %s, %v", preview, err)
	}
	results["derived"] = computed.Content
	chart := NewVisualization(tool.retained).CallDetailed(t.Context(), owner, map[string]any{"html": `<ab-chart kind="bar" title="Rain" rows="derived" x="time" y="rain"></ab-chart>`})
	drawn, _ := json.Marshal(chart.Metadata)
	if chart.Err != nil || !strings.Contains(string(drawn), "0.8") {
		t.Fatalf("visualization could not use the same numbers: %+v", chart)
	}
	if refused := structuredFixtureCall(t, tool, &session.Session{ID: "other"}, plan); refused.Err == nil {
		t.Fatal("another chat could access the source")
	}
}

func TestStructuredQueryPartialBatchAndPrecision37h(t *testing.T) {
	raw := `{"status":200,"cursor":{"more":true},"coverage":"PARTIAL: one target failed","expected":2,"complete":1,"failed":1,
	"results":{"a":[{"items":[{"site":"east","cost":1.012345678901234567,"prior":1,"code":2}]},{"items":[{"site":"west","cost":4,"prior":0,"code":10},{"site":"west","cost":null,"prior":1,"code":null},{"site":"west","prior":6,"code":null}]}]}}`
	tool := NewCallService(nil)
	tool.SetResultSource(func(_ *session.Session, id string) (string, bool) { return raw, id == "fleet" })
	owner := &session.Session{ID: "owner"}
	out := structuredFixtureCall(t, tool, owner, `{"mode":"compute","result_id":"fleet","rows":"results.*.items[]","group_by":["site"],
		"measures":[{"as":"difference","op":"difference","field":"cost","other":"prior"},
		{"as":"ratio","op":"ratio","field":"cost","other":"prior","places":4},
		{"as":"average","op":"average","field":"cost"},
		{"as":"smallest","op":"min","field":"cost"}]}`)
	if out.Err != nil || !strings.Contains(out.Content, `"difference":0.012345678901234567`) ||
		!strings.Contains(out.Content, `"ratio":1.0123`) || !strings.Contains(out.Content, `"ratio":null`) ||
		!strings.Contains(out.Content, `"ratio_denominator":0`) || !strings.Contains(out.Content, `"smallest_missing":2`) ||
		!strings.Contains(out.Content, `"source_complete":false`) || !strings.Contains(out.Content, `"failed_targets":1`) {
		t.Fatalf("partial or precision result differs: %+v", out)
	}
	selected := structuredFixtureCall(t, tool, owner, `{"mode":"compute","result_id":"fleet","rows":"results.*.items[]","select":["site","code"],
		"filter":[{"field":"cost","op":"gt","value":1.012345678901234566}],"sort":[{"field":"code","desc":true}]}`)
	if selected.Err != nil || !strings.Contains(selected.Content, `"body":[{"code":10,"site":"west"},{"code":2,"site":"east"}]`) ||
		!strings.Contains(selected.Content, `"missing_filter":2`) {
		t.Fatalf("unexpected selection: %+v", selected)
	}
	for _, args := range []string{
		`{"mode":"compute","result_id":"fleet","rows":"results.*.typo[]"}`,
		`{"mode":"compute","result_id":"fleet","rows":"results.*.items[]","select":["typo"]}`,
		`{"mode":"compute","result_id":"fleet","rows":"results.*.items[]","measures":[{"as":"bad","op":"eval","field":"cost"}]}`,
		`{"mode":"compute","result_id":"fleet","rows":"results.*.items[]","measures":[{"as":"bad","op":"most_common","field":"code","ties":"error"}]}`,
	} {
		if refused := structuredFixtureCall(t, tool, owner, args); refused.Err == nil {
			t.Fatalf("invalid query succeeded: %s", args)
		}
	}
}

func TestStructuredQueryFullRowBound37h(t *testing.T) {
	rows := strings.Repeat(`{"count":2},`, visualizationScanRows-1) + `{"count":2}`
	raw := `{"status":200,"body":[` + rows + `]}`
	tool := NewCallService(nil)
	tool.SetResultSource(func(_ *session.Session, id string) (string, bool) { return raw, id == "collection" })
	owner := &session.Session{ID: "owner"}
	start := time.Now()
	out := structuredFixtureCall(t, tool, owner, `{"mode":"compute","result_id":"collection","measures":[{"as":"total","op":"sum","field":"count"}]}`)
	if out.Err != nil || !strings.Contains(out.Content, `"total":32768`) || !strings.Contains(out.Content, `"source_rows":16384`) {
		t.Fatalf("full-bound calculation failed: %+v", out)
	}
	preview, err := StructuredResultPreview(out.Content, "total", "")
	if err != nil || len(preview) > 1024 {
		t.Fatalf("full-bound preview large: %d, %v", len(preview), err)
	}
	t.Logf("%d rows: %d source bytes, %d retained bytes, %d model preview bytes, %s", visualizationScanRows, len(raw), len(out.Content), len(preview), time.Since(start))
}

func TestStructuredQueryShapeDoesNotGuess37h(t *testing.T) {
	for _, raw := range []string{
		`{"status":200,"body":{"one":[{"id":1}],"two":[{"id":2}]}}`,
		`{"status":200,"body":[{"id":1},null,2]}`,
	} {
		preview, err := StructuredSourcePreview(raw, "source", false)
		if err != nil || !strings.Contains(preview, `"row_count":null`) {
			t.Fatalf("source has no single record count: %s, %v", preview, err)
		}
		tool := NewCallService(nil)
		tool.SetResultSource(func(*session.Session, string) (string, bool) { return raw, true })
		if failed := structuredFixtureCall(t, tool, &session.Session{ID: "fixture"}, `{"mode":"compute","result_id":"source"}`); failed.Err == nil {
			t.Fatalf("ambiguous or mixed source was accepted: %+v", failed)
		}
	}
}

func structuredFixtureCall(t *testing.T, tool *CallService, item *session.Session, source string) CallDetail {
	t.Helper()
	args, err := DecodeArgs(`{"aggregate":` + source + `}`)
	if err != nil {
		t.Fatal(err)
	}
	return tool.CallDetailed(t.Context(), item, args)
}

func TestStructuredFetchUsesPaginatedRecords39h(t *testing.T) {
	raw := `{"status":200,"body":{"current_page":1,"last_page":4,"data":[{"fact":"One"},{"fact":"Two"},{"fact":"Three"},{"fact":"Four"},{"fact":"Five"}],"links":[{"url":null,"label":"Previous","page":null,"active":false}]}}`
	preview, err := StructuredSourcePreview(raw, "fixture", true)
	if err != nil || !strings.Contains(preview, `"rows_path":"body.data[]"`) || !strings.Contains(preview, `"row_count":5`) || !strings.Contains(preview, `{"fact":"Five"}`) {
		t.Fatalf("paginated fetch preview = %q, %v", preview, err)
	}
	visual := NewVisualization(func(*session.Session, string) (string, bool) { return raw, true })
	for _, path := range []string{"", "data"} {
		table, err := visual.rows(&session.Session{}, "fixture", path)
		if err != nil || len(table.Rows) != 5 {
			t.Fatalf("rows at %q: %d, %v", path, len(table.Rows), err)
		}
	}
	raw = `{"status":200,"body":{"one":[{"id":1}],"two":[{"id":2}]}}`
	preview, err = StructuredSourcePreview(raw, "fixture", true)
	if err != nil || !strings.Contains(preview, "aggregate.rows") || !strings.Contains(preview, `"row_count":null`) {
		t.Fatalf("ambiguous fetch preview = %q, %v", preview, err)
	}
}
