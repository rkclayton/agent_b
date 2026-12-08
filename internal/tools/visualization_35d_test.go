package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"harness/internal/session"
)

// weekOfRecords is a stand-in for a week of fetched records: one result per day, each a
// page of records with a time, a nested site and a status (made-up values).
func weekOfRecords() map[string]string {
	sources := map[string]string{}
	for day := 1; day <= 7; day++ {
		var records []string
		for index := range day + 1 {
			records = append(records, fmt.Sprintf(`{"time":"2026-12-%02dT%02d:15:00Z","site":{"name":"site-%d"},"status":"ok","bytes":%d}`, day, 10+index, index%3, 100*(index+1)))
		}
		sources[fmt.Sprintf("day-%d", day)] = `{"status":200,"body":{"data":{"records":[` + strings.Join(records, ",") + `]}}}`
	}
	return sources
}

func toolOver(sources map[string]string) *Visualization {
	return NewVisualization(func(item *session.Session, key string) (string, bool) {
		content, present := sources[key]
		return content, present && item.ID == "main"
	})
}

func drawn(t *testing.T, tool *Visualization, args map[string]any) *visualizationData {
	t.Helper()
	result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
	if result.Err != nil {
		t.Fatalf("%v: %v", args, result.Err)
	}
	return result.Metadata["visualization"].(*visualizationData)
}

func refused(t *testing.T, tool *Visualization, args map[string]any, wants ...string) string {
	t.Helper()
	result := tool.CallDetailed(t.Context(), &session.Session{ID: "main"}, args)
	if result.Err == nil {
		t.Fatalf("%v was drawn", args)
	}
	text := result.Err.Error()
	if !strings.HasPrefix(text, "invalid argument: ") {
		t.Fatalf("refusal does not say it is the arguments: %s", text)
	}
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("refusal lacks %q: %s", want, text)
		}
	}
	return text
}

// Item 35d check 2: the four refusals of the operator's chat, replayed against results of
// the same shape, name the path, the row count and the fields the rows do hold.
func TestAMissingLabelSaysWhatTheRowsHold35d(t *testing.T) {
	tool := toolOver(weekOfRecords())
	text := refused(t, tool, map[string]any{"result_id": "day-3", "view": "bar", "rows_path": "data.records", "label": "day", "aggregate": "count"},
		`label "day" is not a field`, `rows_path "data.records" selected 4 rows`, "bytes, site.name, status, time")
	t.Log(text)
}

func TestAMissingFieldSaysWhatTheRowsHold35d(t *testing.T) {
	tool := toolOver(weekOfRecords())
	for _, field := range []string{"siteName", "cycle"} {
		text := refused(t, tool, map[string]any{"result_id": "day-2", "view": "table", "rows_path": "data.records", "fields": []any{"time", field}},
			fmt.Sprintf(`fields %q is not a field`, field), "selected 3 rows", "site.name")
		t.Log(text)
	}
	// the path left out: the body's own row array is named as such
	text := refused(t, tool, map[string]any{"result_id": "day-2", "view": "table", "rows_path": "data.records", "fields": []any{"siteName"}})
	if strings.Contains(text, "body's row array") {
		t.Fatalf("a named path was not given back: %s", text)
	}
}

func TestASecondMeasureIsRefusedOnlyWhereItCannotBeDrawn35d(t *testing.T) {
	tool := toolOver(map[string]string{"weeks": `{"status":200,"body":[{"week":"W1","signups":120,"churn":14},{"week":"W2","signups":165,"churn":21},{"week":"W3","signups":143,"churn":18}]}`})
	// the call of the operator's chat: a line with two measures now draws both
	line := drawn(t, tool, map[string]any{"result_id": "weeks", "view": "line", "label": "week", "value": "signups", "value2": "churn"})
	if len(line.Fields) != 3 || line.AxisMode != "ordered" || line.Rows[2][2].Text != "18" {
		t.Fatalf("line of two measures: %+v", line)
	}
	refused(t, tool, map[string]any{"result_id": "weeks", "view": "pie", "label": "week", "value": "signups", "value2": "churn"}, "view pie draws one measure")
	refused(t, tool, map[string]any{"result_id": "weeks", "view": "bar", "label": "week", "value": "signups", "value2": "signups"}, "value2 is a second measure")
	// a summed bar carries the second measure's sum too
	summed := drawn(t, tool, map[string]any{"result_id": "weeks", "view": "bar", "label": "week", "value": "signups", "value2": "churn", "aggregate": "sum"})
	if summed.Rows[0][2] == nil || summed.Rows[0][2].Text != "14" {
		t.Fatalf("summed second measure: %+v", summed.Rows)
	}
}

// Item 35d check 3: seven results of one shape drawn as one bar of rows per day, counted
// by the tool, from the records as fetched.
func TestSevenResultsDrawAsOneBarOfRowsPerDay35d(t *testing.T) {
	tool := toolOver(weekOfRecords())
	ids := []any{"day-1", "day-2", "day-3", "day-4", "day-5", "day-6", "day-7"}
	byResult := drawn(t, tool, map[string]any{"result_ids": ids, "view": "bar", "rows_path": "data.records", "label": "_result", "aggregate": "count"})
	byDay := drawn(t, tool, map[string]any{"result_ids": ids, "view": "bar", "rows_path": "data.records", "label": "time", "bucket": "day", "aggregate": "count", "timezone": "UTC"})
	for _, view := range []*visualizationData{byResult, byDay} {
		if len(view.Rows) != 7 || view.CoveredInputs != 7 {
			t.Fatalf("rows %d inputs %d", len(view.Rows), view.CoveredInputs)
		}
		for index, row := range view.Rows {
			if row[1].Text != fmt.Sprint(index+2) {
				t.Fatalf("row %d: %s %s", index, row[0].Text, row[1].Text)
			}
		}
	}
	if byResult.Rows[0][0].Text != "day-1" || byDay.Rows[0][0].Text != "2026-12-01" {
		t.Fatalf("labels %q %q", byResult.Rows[0][0].Text, byDay.Rows[0][0].Text)
	}
	// counted on a line too: the counts are named Count, and records need no numeric field
	line := drawn(t, tool, map[string]any{"result_ids": ids, "view": "line", "rows_path": "data.records", "label": "time", "bucket": "day", "aggregate": "count"})
	if len(line.Rows) != 7 || line.Fields[1] != "Count" || line.Rows[6][1].Text != "8" {
		t.Fatalf("a counted line: %v %v", line.Fields, line.Rows[6])
	}
	// a call valid before draws as before: the result label is not added unless named
	table := drawn(t, tool, map[string]any{"result_ids": ids[:2], "view": "table", "rows_path": "data.records"})
	for _, field := range table.Fields {
		if strings.Contains(field, "Result") {
			t.Fatalf("the result label was added unasked: %v", table.Fields)
		}
	}
}

// Item 35d check 4: a date-time label grouped by day in a named zone; 23:30 local lands on
// its own day, not the next one UTC gives it.
func TestADateTimeGroupsByDayInTheNamedZone35d(t *testing.T) {
	tool := toolOver(map[string]string{"events": `{"status":200,"body":[` +
		`{"at":"2026-12-05T15:00:00Z"},{"at":"2026-12-06T05:30:00Z"},{"at":"2026-12-06T07:00:00Z"},{"at":"2026-12-06T18:00:00Z"}]}`})
	view := drawn(t, tool, map[string]any{"result_id": "events", "view": "bar", "label": "at", "bucket": "day", "aggregate": "count", "timezone": "America/Chicago"})
	got := ""
	for _, row := range view.Rows {
		got += row[0].Text + "=" + row[1].Text + " "
	}
	if got != "2026-12-05=2 2026-12-06=2 " {
		t.Fatalf("by day in Chicago: %s", got)
	}
	utc := drawn(t, tool, map[string]any{"result_id": "events", "view": "bar", "label": "at", "bucket": "day", "aggregate": "count"})
	if utc.Rows[0][1].Text != "1" {
		t.Fatalf("by day in UTC: %+v", utc.Rows)
	}
	refused(t, tool, map[string]any{"result_id": "events", "view": "bar", "bucket": "day", "aggregate": "count"}, "bucket day needs label")
}

// Item 35d check 9: figures the agent worked out are drawn, checked against the results
// they came from, and marked; none of the three is refused.
func TestTheAgentsOwnRowsAreCheckedAndMarked35d(t *testing.T) {
	sources := weekOfRecords()
	tool := toolOver(sources)
	ids := []any{"day-1", "day-2", "day-3", "day-4", "day-5", "day-6", "day-7"}
	rows := func(wrong bool) []any {
		var out []any
		for day := 1; day <= 7; day++ {
			count := day + 1
			if wrong && day == 4 {
				count = 9
			}
			out = append(out, map[string]any{"day": fmt.Sprintf("2026-12-%02d", day), "records": count})
		}
		return out
	}
	args := func(wrong bool, sourced bool) map[string]any {
		call := map[string]any{"sample_rows": rows(wrong), "rows_source": "agent", "view": "bar", "label": "day", "value": "records"}
		if sourced {
			call["source_ids"], call["source_rows_path"], call["bucket"] = ids, "data.records", "day"
		}
		return call
	}
	// the source records' time is the label once grouped by day; the agent's rows name it day
	for _, key := range ids {
		sources[key.(string)] = strings.ReplaceAll(sources[key.(string)], `"time":`, `"day":`)
	}
	right := drawn(t, tool, args(false, true))
	if right.Mark != visualizationChecked || right.SourceFigures != nil {
		t.Fatalf("all correct: mark %q figures %v", right.Mark, right.SourceFigures)
	}
	wrong := drawn(t, tool, args(true, true))
	if wrong.Mark != visualizationPrepared || len(wrong.SourceFigures) != 7 || wrong.SourceFigures[3] != "5" || wrong.Rows[3][1].Text != "9" {
		t.Fatalf("one wrong: mark %q figures %v row %v", wrong.Mark, wrong.SourceFigures, wrong.Rows[3])
	}
	unsourced := drawn(t, tool, args(false, false))
	if unsourced.Mark != visualizationPrepared || unsourced.Sample || unsourced.UserFigures {
		t.Fatalf("no source: %+v", unsourced)
	}
	encoded, _ := json.Marshal(wrong)
	if !strings.Contains(string(encoded), `"mark":"prepared by the agent"`) || !strings.Contains(string(encoded), `"source_figures":["","","","5"`) {
		t.Fatalf("the projection lacks the mark or the figure: %s", encoded)
	}
}

// Item 35d check 11: a line over W1 to W4 draws four points in that order with those
// labels; over ISO dates it is placed on a time axis as before.
func TestALineTakesOrderedLabelsAndDatesAsBefore35d(t *testing.T) {
	tool := toolOver(map[string]string{
		"weeks": `{"status":200,"body":[{"week":"W1","n":3},{"week":"W2","n":5},{"week":"W3","n":4},{"week":"W4","n":7}]}`,
		"dates": `{"status":200,"body":[{"day":"2026-04-04","n":5},{"day":"2026-04-03","n":3}]}`,
	})
	weeks := drawn(t, tool, map[string]any{"result_id": "weeks", "view": "line", "label": "week", "value": "n"})
	var labels []string
	for _, row := range weeks.Rows {
		labels = append(labels, row[0].Text)
		if row[0].Time != nil {
			t.Fatalf("an ordered label was given a time: %+v", row[0])
		}
	}
	if strings.Join(labels, ",") != "W1,W2,W3,W4" || weeks.AxisMode != "ordered" {
		t.Fatalf("ordered line: %v %q", labels, weeks.AxisMode)
	}
	dates := drawn(t, tool, map[string]any{"result_id": "dates", "view": "line", "label": "day", "value": "n"})
	if dates.AxisMode != "date" || dates.Rows[0][0].Text != "2026-04-03" || dates.Rows[0][0].Time == nil {
		t.Fatalf("dated line: %q %+v", dates.AxisMode, dates.Rows[0][0])
	}
	refused(t, tool, map[string]any{"result_id": "weeks", "view": "timeline", "label": "week", "event": "n"}, "use view line")
}

// Item 35d check 12: a comparison of value and value2 over one result draws both measures
// per label; one it cannot draw lists the three forms it takes.
func TestAComparisonTakesTwoMeasuresAndListsItsForms35d(t *testing.T) {
	tool := toolOver(map[string]string{"stores": `{"status":200,"body":[{"store":"North","stock":12,"plan":15},{"store":"South","stock":9,"plan":8},{"store":"East","stock":4,"plan":6},{"store":"West","stock":11,"plan":10}]}`})
	pair := drawn(t, tool, map[string]any{"result_id": "stores", "view": "comparison", "label": "store", "value": "stock", "value2": "plan"})
	if len(pair.Rows) != 4 || len(pair.Fields) != 3 || pair.Rows[1][2].Text != "8" {
		t.Fatalf("two measures: %+v %v", pair.Fields, pair.Rows)
	}
	text := refused(t, tool, map[string]any{"result_id": "stores", "view": "comparison", "label": "store", "value": "stock"},
		"(1) result_ids with two results", "(2) result_id with baseline_row and current_row", "(3) result_id with value and value2")
	t.Log(text)
}
