package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"harness/internal/session"
)

func TestVisualizationCompositionUsesOneRetainedSnapshot37k(t *testing.T) {
	owner := &session.Session{ID: "main"}
	sources := map[string]string{
		"weather": `{"status":200,"body":{"hourly":[{"time":"2026-12-12T10:00:00Z","rain":1.25,"unit":"mm","station":"007"},{"time":"2026-12-12T11:00:00Z","rain":2.50,"unit":"mm","station":"007"}]}}`,
	}
	service := NewCallService(nil)
	service.SetResultSource(func(item *session.Session, id string) (string, bool) {
		source, found := sources[id]
		return source, found && item.ID == owner.ID
	})
	recompute := func() {
		result := structuredFixtureCall(t, service, owner, `{"mode":"compute","result_id":"weather","rows":"body.hourly[]","filter":[{"field":"station","op":"eq","value":"007"}],"measures":[{"as":"total","op":"sum","field":"rain","unit_field":"unit","places":2}]}`)
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		sources["derived"] = result.Content
	}
	recompute()
	reads := map[string]int{}
	tool := NewVisualization(func(item *session.Session, id string) (string, bool) {
		reads[id]++
		return service.retained(item, id)
	})
	firstLayout := `<section layout="columns"><h2>Weather</h2><ab-value ref="rain"></ab-value><p>Illustration 98</p><ab-chart ref="hours"></ab-chart><ab-source ref="origin"></ab-source></section>`
	secondLayout := `<article layout="stack"><figure><ab-chart ref="hours"></ab-chart><figcaption>Observations</figcaption></figure><section><ab-source ref="origin"></ab-source><ab-value ref="rain"></ab-value></section></article>`
	args := func(layout string) map[string]any {
		return map[string]any{"view": "table", "result_id": "weather", "composition": map[string]any{
			"version": 1, "html": layout,
			"bindings": []map[string]any{{"id": "rain", "result_id": "derived", "field": "total", "row": 0, "type": "number", "proposed": json.Number("9")}},
			"components": []map[string]any{
				{"id": "hours", "result_id": "weather", "options": map[string]any{"view": "line", "rows_path": "hourly", "label": "time", "value": "rain", "unit": "unit"}},
				{"id": "origin", "result_id": "weather"},
			},
		}}
	}
	prove := func(view *visualizationData, total, last string) {
		t.Helper()
		if view.Composition == nil || len(view.Composition.Snapshots) != 2 {
			t.Fatalf("composition did not preserve two source identities: %+v", view)
		}
		metric := view.Composition.Slots["rain"]
		chart := view.Composition.Slots["hours"]
		line := chart.View
		calc := view.Composition.Snapshots["derived"]
		if metric.Value == nil || metric.Value.Text != total || metric.Unit != "mm" || metric.Status != "checked" ||
			metric.Proposed == nil || metric.Proposed.Text != "9" || line == nil || line.Rows[1][1].Text != last ||
			calc.Input != "weather" || calc.Calculation == nil || calc.Calculation.Measures[0].Places == nil ||
			calc.Coverage.Included != 2 || metric.Rows != "body[]" {
			t.Fatalf("binding, proposal, data or provenance lost: metric=%+v chart=%+v calc=%+v", metric, chart, calc)
		}
		var exported bool
		for _, row := range view.Rows {
			if row[0].Text == "rain" && row[2] != nil && row[2].Text == total && row[3].Text == "mm" {
				exported = true
			}
		}
		if !exported {
			t.Fatalf("fallback lost checked value %s %s", total, metric.Unit)
		}
		if _, _, err := VisualizationWorkbook(view); err != nil {
			t.Fatal(err)
		}
	}
	old := drawn(t, tool, args(firstLayout))
	prove(old, "3.75", "2.50")
	if reads["weather"] != 1 || reads["derived"] != 1 {
		t.Fatalf("one composition re-read its retained data: %v", reads)
	}
	alternate := drawn(t, tool, args(secondLayout))
	prove(alternate, "3.75", "2.50")
	if old.Rows[0][2].Text != "Weather" || alternate.Rows[0][0].Text != "hours" {
		t.Fatal("the same source did not follow the two authored reading orders")
	}
	sources["weather"] = strings.Replace(sources["weather"], "2.50", "4.25", 1)
	recompute()
	latest := drawn(t, tool, args(firstLayout))
	prove(latest, "5.5", "4.25")
	prove(old, "3.75", "2.50")
	if latest.Composition.Snapshots["derived"].Digest == old.Composition.Snapshots["derived"].Digest {
		t.Fatal("changed data did not change its snapshot identity")
	}
}

func TestVisualizationCompositionWarningsAndFallback37k(t *testing.T) {
	tool := toolOver(map[string]string{
		"device": `{"status":200,"cursor":{"more":true},"body":{"data":[{"device":"Edge & <field>","offset":-1.25,"unit":"ms","stamp":"Friday"}],"other":[{"count":12}]}}`,
	})
	field := func(id, name, kind string) map[string]any {
		return map[string]any{"id": id, "result_id": "device", "rows": "body.data[]", "row": 0, "field": name, "type": kind}
	}
	bindings := []map[string]any{field("offset", "offset", "number"), field("stamp", "stamp", "date"), field("missing", "missing", "number"), field("ambiguous", "device", "string"), field("expired", "offset", "number")}
	delete(bindings[3], "rows")
	bindings[4]["result_id"] = "expired"
	layout := `<section><h3>Device checks</h3><p>Agent estimate 999</p><ab-value ref="offset"></ab-value><ab-value ref="stamp"></ab-value><ab-value ref="missing"></ab-value><ab-value ref="ambiguous"></ab-value><ab-value ref="expired"></ab-value></section>`
	composition := map[string]any{"version": 1, "html": layout, "bindings": bindings}
	args := map[string]any{"view": "table", "result_id": "device", "rows_path": "data", "composition": composition}
	data := drawn(t, tool, args)
	if !data.Partial || data.Composition.Slots["offset"].Value.Text != "-1.25" || data.Composition.Slots["offset"].Status != "partial" ||
		len(data.Diagnostics) != 4 || !strings.Contains(strings.Join(data.Diagnostics, " "), "ISO date") ||
		!strings.Contains(strings.Join(data.Diagnostics, " "), "body.other[]") {
		t.Fatalf("partial or ambiguous source was not explained: %+v", data)
	}
	for _, html := range []string{
		`<section onclick="fixture"><ab-value ref="offset"/></section>`,
		`<section><script>fixture</script></section>`,
		`<section><img src="fixture"/></section>`,
		`<section style="display:none"><ab-value ref="offset"/></section>`,
		`<section><ab-value ref="unknown"/></section>`,
	} {
		composition["html"] = html
		fallback := drawn(t, tool, args)
		if fallback.Composition != nil || fallback.Loaded != 1 || len(fallback.Diagnostics) != 1 {
			t.Fatalf("layout %q lost its ordinary fallback: %+v", html, fallback)
		}
	}
	composition["html"] = layout
	cross := tool.CallDetailed(t.Context(), &session.Session{ID: "other"}, args)
	if cross.Err == nil || cross.Metadata != nil || strings.Contains(cross.Err.Error(), "Edge") {
		t.Fatalf("cross-chat got source contents: %+v", cross)
	}
}

func TestVisualizationCompositionBound37k(t *testing.T) {
	tool := toolOver(map[string]string{"item": `{"status":200,"body":{"count":12}}`})
	bindings := make([]map[string]any, visualizationCompositionSlots)
	var layout strings.Builder
	layout.WriteString(`<section layout="columns">`)
	for index := range bindings {
		id := fmt.Sprintf("slot%d", index)
		fmt.Fprintf(&layout, `<ab-value ref="%s"/>`, id)
		bindings[index] = map[string]any{"id": id, "result_id": "item", "field": "count"}
	}
	layout.WriteString("</section>")
	start := time.Now()
	data := drawn(t, tool, map[string]any{"view": "table", "composition": map[string]any{"version": 1, "html": layout.String(), "bindings": bindings}})
	duration := time.Since(start)
	encoded, err := json.Marshal(data)
	if err != nil || data.Loaded != visualizationCompositionSlots || len(encoded) > visualizationCompositionBytes {
		t.Fatalf("full slot bound failed: %d rows and %d bytes, %v", data.Loaded, len(encoded), err)
	}
	t.Logf("%d slots, %d retained bytes, %s resolution", data.Loaded, len(encoded), duration)

	makeSource := func(count int) string {
		item := fmt.Sprintf(`{"note":%q}`, strings.Repeat("a", 160))
		return `{"status":200,"body":[` + strings.Repeat(item+",", count-1) + item + "]}"
	}
	sources := map[string]string{"rows": makeSource(240)}
	tool = toolOver(sources)
	args := map[string]any{"view": "table", "composition": map[string]any{
		"version": 1, "html": `<ab-table ref="rows"/>`,
		"components": []map[string]any{{"id": "rows", "result_id": "rows", "options": map[string]any{"view": "table", "fields": []string{"note"}}}},
	}}
	start = time.Now()
	data = drawn(t, tool, args)
	encoded, err = json.Marshal(data)
	if err != nil || data.Loaded != 240 || len(encoded) < 3*visualizationCompositionBytes/4 {
		t.Fatalf("wide composition fixture covered %d rows and %d bytes: %v", data.Loaded, len(encoded), err)
	}
	t.Logf("%d rows, %d retained bytes, %s resolution", data.Loaded, len(encoded), time.Since(start))
	sources["rows"] = makeSource(350)
	refused(t, tool, args, "retained visualization bound")
}
