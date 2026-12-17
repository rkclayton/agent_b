package frame

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDiagramSymbolNamesInPicturesAndFrames39k(t *testing.T) {
	const icon = `<ab-icon name="server" x="10" width="24"/>`
	picture, err := CleanPictureSVG(`<svg viewBox="0 0 50 50">`+icon+`</svg>`, 50, 50)
	if err != nil || !strings.Contains(picture, `stroke="currentColor"`) || strings.Contains(picture, "<ab-icon") {
		t.Fatalf("picture icon: %v %s", err, picture)
	}
	view, err := Build(`<p>Icon</p>`+icon, Source{})
	if err != nil || len(view.Errors) != 0 || !strings.Contains(view.HTML, `stroke="currentColor"`) {
		t.Fatalf("frame icon: %v %+v", err, view)
	}
	if _, err := CleanPictureSVG(`<svg><ab-icon name="servr"/></svg>`, 50, 50); err == nil || !strings.Contains(err.Error(), "Try server") {
		t.Fatalf("nearest icons: %v", err)
	}
}

var fleet = Table{Fields: []string{"devices_down", "since", "site"}, Rows: []map[string]any{
	{"site": "Hilltop", "devices_down": json.Number("12"), "since": "06:10"},
	{"site": "Hudson", "devices_down": json.Number("9"), "since": "06:10"},
	{"site": "Maple", "devices_down": json.Number("1"), "since": "07:42"},
	{"site": "Eagan", "devices_down": json.Number("0"), "since": nil},
	{"site": "Burnsville", "devices_down": json.Number("0"), "since": nil},
}}

func source() Source {
	return Source{
		Rows: func(id, path string) (Table, error) {
			if id != "call_3" {
				return Table{}, errors.New(id + " is not a JSON result of this chat")
			}
			return fleet, nil
		},
		Tasks: func() []Task {
			return []Task{{"Read the fleet status", "done"}, {"Ask the two sites' contacts about power", "doing"}, {"Recheck at 09:00", "pending"}}
		},
	}
}

func build(t *testing.T, html string) Frame {
	t.Helper()
	f, err := Build(html, source())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The design page's section 1: a chart and a table from one result, and the chat's tasks.
func TestTheDesignExampleFillsFromTheRows38k(t *testing.T) {
	f := build(t, `<h3>Fleet status this morning</h3>
<p>Two sites are down; both lost power at 06:10.</p>
<ab-chart kind="bar" rows="call_3" x="site" y="devices_down"></ab-chart>
<ab-table rows="call_3" cols="site,devices_down,since"></ab-table>
<p>Next:</p>
<ab-steps from="todo"></ab-steps>`)
	if len(f.Errors) != 0 || f.Filled != 3 || f.Style != StyleVersion {
		t.Fatalf("frame: %+v", f.Errors)
	}
	for _, want := range []string{`<h3>Fleet status this morning</h3>`, `<rect `, `checked against the rows`, `<th>Devices down</th>`,
		`<td class="num">12</td>`, `<td>—</td>`, `<li class="done"><b>✓</b>Read the fleet status</li>`, `<li class="now">`, `<li class="next">`} {
		if !strings.Contains(f.HTML, want) {
			t.Fatalf("missing %q in\n%s", want, f.HTML)
		}
	}
	if got := strings.Count(f.HTML, "<rect "); got != 5 {
		t.Fatalf("bars: %d", got)
	}
	for _, want := range []string{"Fleet status this morning", "Bar chart: devices_down by site — Hilltop 12, Hudson 9", "Site | Devices down | Since", "Hilltop | 12 | 06:10", "✓ Read the fleet status"} {
		if !strings.Contains(f.Text, want) {
			t.Fatalf("text form lacks %q:\n%s", want, f.Text)
		}
	}
}

// Section 3: one bad element is one line in place; the rest draws.
func TestAnElementThatCannotBeFilledSaysWhyAndTheRestDraws38k(t *testing.T) {
	f := build(t, `<p>Before</p><ab-chart kind="bar" rows="call_3" x="site" y="down"></ab-chart><ab-table rows="call_9"></ab-table><ab-diagram>Phone Broker</ab-diagram><p>After</p>`)
	want := []string{
		`chart not drawn · call_3 has no column "down" · it has: devices_down, since, site`,
		`table not drawn · call_9 is not a JSON result of this chat`,
		`diagram not drawn · line 1 is not "A -> B : label"`,
	}
	if strings.Join(f.Errors, "\n") != strings.Join(want, "\n") {
		t.Fatalf("errors: %q", f.Errors)
	}
	if strings.Count(f.HTML, `class="ab-err"`) != 3 || !strings.Contains(f.HTML, "<p>Before</p>") || !strings.Contains(f.HTML, "<p>After</p>") {
		t.Fatalf("html: %s", f.HTML)
	}
}

// 35d: typed numbers are marked prepared, and checked when the rows reproduce them.
func TestTypedNumbersAreCheckedAgainstTheRows38k(t *testing.T) {
	prepared := build(t, "<ab-chart kind=\"pie\">Direct: 75\nReferral: 25</ab-chart>")
	if !strings.Contains(prepared.HTML, "prepared by the agent") || strings.Contains(prepared.HTML, "checked against") {
		t.Fatalf("prepared: %s", prepared.HTML)
	}
	right := build(t, "<ab-chart kind=\"bar\" rows=\"call_3\" x=\"site\" y=\"devices_down\">Hilltop: 12\nHudson: 9</ab-chart>")
	wrong := build(t, "<ab-chart kind=\"bar\" rows=\"call_3\" x=\"site\" y=\"devices_down\">Hilltop: 13\nHudson: 9</ab-chart>")
	if !strings.Contains(right.HTML, "checked against the rows") || !strings.Contains(wrong.HTML, "prepared by the agent") {
		t.Fatalf("right %v wrong %v", strings.Contains(right.HTML, "checked"), strings.Contains(wrong.HTML, "prepared"))
	}
	long := "<ab-chart kind=\"line\">" + strings.Repeat("x: 1\n", 70) + "</ab-chart>"
	if f := build(t, long); !strings.Contains(f.HTML, "first 64 of 70 points") {
		t.Fatal("a long chart dropped points without saying so")
	}
	for _, kind := range []string{"line", "pie"} {
		f := build(t, `<ab-chart kind="`+kind+`" rows="call_3" x="site" y="devices_down"></ab-chart>`)
		if len(f.Errors) != 0 || !strings.Contains(f.HTML, "ab-"+kind) {
			t.Fatalf("%s: %v", kind, f.Errors)
		}
	}
}

// Section 2: boxes and arrows from lines, drawn twice (wide and narrow).
func TestADiagramIsDrawnFromItsLines38k(t *testing.T) {
	f := build(t, "<ab-diagram>\nPhone -> Broker : relay\nBroker -> PC : relay\nPhone -> PC : direct\n</ab-diagram>")
	if len(f.Errors) != 0 || strings.Count(f.HTML, `rx="8"`) != 6 || !strings.Contains(f.HTML, "ab-dh") || !strings.Contains(f.HTML, "ab-dv") || !strings.Contains(f.HTML, ">direct<") {
		t.Fatalf("diagram: %v %s", f.Errors, f.HTML)
	}
	if !strings.Contains(f.Text, "Diagram: Phone → Broker (relay); Broker → PC (relay); Phone → PC (direct).") {
		t.Fatalf("text: %s", f.Text)
	}
}

// The seal: nothing loads, submits or reaches out; every look stays, and the agent's
// inline scripts and handlers stay to run inside the frame (its policy keeps them in).
func TestTheSealRemovesReachAndKeepsLooks38k(t *testing.T) {
	f := build(t, `<style>@import url("http://outside.test/a.css");@font-face{font-family:x;src:url(http://outside.test/f.woff2)}.k{color:#E4624F;background:url(http://outside.test/bg.png);display:grid}</style>
<script>top.ran=1</script><SCRIPT src="http://outside.test/x.js"></SCRIPT>
<img src="http://outside.test/i.png"><img src="data:image/png;base64,iVBORw0KGgo=">
<form action="http://outside.test/post"><input name="q"><button>Send</button>Kept words</form>
<div class="k" onclick="top.ran=2" style="width:40px;color:red;background-image:url('http://outside.test/s.png')">box</div>
<a href="https://example.test/a/b?c=1" onmouseover="x()">the report</a> <a href="javascript:alert(1)">bad</a>
<iframe src="http://outside.test/"></iframe><object data="x"></object><meta http-equiv="refresh" content="0;url=http://outside.test/"><base href="http://outside.test/">
<svg viewBox="0 0 200 110"><path d="M20 100A80 80 0 0 1 150 45" stroke="#F2B233" stroke-width="14" fill="url(#g)" onload="x()"/><use href="http://outside.test/s.svg#a"/><text x="100" y="95">6 of 12</text></svg>`)
	h := strings.ToLower(f.HTML)
	if strings.Count(f.HTML, "<img") != 1 {
		t.Fatalf("an outside image left a tag: %s", f.HTML)
	}
	for _, banned := range []string{"outside.test", "x.js", "<form", "<input", "<button", "<iframe", "<object", "<meta", "<base", "javascript:", "@import"} {
		if strings.Contains(h, banned) {
			t.Fatalf("%q survived:\n%s", banned, f.HTML)
		}
	}
	for _, kept := range []string{"<script>top.ran=1</script>", `onclick="top.ran=2"`, `onload="x()"`, ".k{color:#E4624F;background:none;display:grid}", `style="width:40px;color:red;background-image:none"`, `src="data:image/png;base64,iVBORw0KGgo="`,
		`<svg viewBox="0 0 200 110">`, `stroke="#F2B233"`, `fill="url(#g)"`, "Kept words",
		`<a href="https://example.test/a/b?c=1" onmouseover="x()" target="_blank" rel="noopener noreferrer">the report</a> <span class="ab-addr">example.test/a/b</span>`} {
		if !strings.Contains(f.HTML, kept) {
			t.Fatalf("%q lost:\n%s", kept, f.HTML)
		}
	}
	if strings.Contains(f.Text, "6 of 12") || strings.Contains(f.Text, "top.ran") || !strings.Contains(f.Text, "the report") {
		t.Fatalf("text: %s", f.Text)
	}
}

func TestUnbalancedAndOversizedHTML38k(t *testing.T) {
	f := build(t, `<div><p>one<span>two</div><b>three`)
	if f.HTML != `<div><p>one<span>two</span></p></div><b>three</b>` {
		t.Fatalf("balance: %s", f.HTML)
	}
	if _, err := Build(strings.Repeat("x", SourceLimit+1), Source{}); err == nil {
		t.Fatal("oversized HTML was accepted")
	}
}

// A visualization saved by the old form is drawn from its saved rows.
func TestASavedOldVisualizationIsDrawnByTheNewElements38k(t *testing.T) {
	cells := func(a, b string) []any {
		return []any{map[string]any{"text": a}, map[string]any{"text": b, "number": true}}
	}
	bar := map[string]any{"view": "bar", "title": "Visits", "fields": []any{"Day", "Visits"}, "rows": []any{cells("Mon", "9"), cells("Tue", "12")}, "sample": true}
	f, ok := Saved(bar)
	if !ok || !strings.Contains(f.HTML, "<h3>Visits</h3>") || strings.Count(f.HTML, "<rect ") != 2 || !strings.Contains(f.HTML, "sample data") {
		t.Fatalf("bar: %v %s", ok, f.HTML)
	}
	table := map[string]any{"view": "timeline", "fields": []any{"At", "Event"}, "rows": []any{[]any{map[string]any{"text": "08:00"}, map[string]any{"text": "Detected"}}}}
	f, ok = Saved(table)
	if !ok || !strings.Contains(f.HTML, "<td>Detected</td>") {
		t.Fatalf("table: %v %s", ok, f.HTML)
	}
	if _, ok := Saved(map[string]any{"html": "<p>x</p>"}); ok {
		t.Fatal("a frame was converted again")
	}
}
