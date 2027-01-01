package frame

import (
	"fmt"
	"strings"
	"testing"
)

func TestDisplayCharts(t *testing.T) {
	var bars strings.Builder
	for i := 1; i <= 64; i++ {
		fmt.Fprintf(&bars, "%d: %d\n", i, i-30)
	}
	src := `<ab-chart kind="bar">` + bars.String() + `</ab-chart><ab-chart kind="bar">West: -2,3,5
East: 1,3,-1</ab-chart><ab-chart kind="line">Coffee: 14 Bugs: 3
Coffee: 30 Bugs: 30</ab-chart><ab-chart kind="pie">All: 50</ab-chart>`
	legacy, err := Build(src, Source{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := BuildDisplay(src, Source{})
	if err != nil || len(f.Errors) > 0 || f.Text != legacy.Text || f.Style != "ab-frame-2" || legacy.Style != "ab-frame-1" {
		t.Fatalf("display %v %v %q", err, f.Errors, f.Text)
	}
	for key, want := range map[string]int{`class="upright`: 64, `class="bt `: 6, `class="end `: 2, `class="mid"`: 1, "50 · 100%": 1, "Prepared by the agent": 1, `class="ln"`: 2} {
		if got := strings.Count(f.HTML, key); got != want {
			t.Errorf("%s count %d want %d", key, got, want)
		}
	}
	if start, step, n := displayAxis(0, 30); start != 0 || step != 10 || n != 3 {
		t.Fatalf("scale %v %v %v", start, step, n)
	}
}

func TestDisplayTableAndMarks(t *testing.T) {
	src := `<ab-chart kind="bar">A: 5</ab-chart><ab-chart kind="bar" rows="id" x="site" y="count"></ab-chart><ab-table rows="id" cols="site,count"></ab-table><table><tr><th>Name</th><th class="kept">Count</th></tr><tr><td>A</td><td><b>42</b></td></tr></table>`
	f, err := BuildDisplay(src, Source{Rows: func(id, path string) (Table, error) {
		return Table{Fields: []string{"site", "count"}, Rows: []map[string]any{{"site": "A", "count": float64(42)}}}, nil
	}})
	if err != nil || len(f.Errors) > 0 {
		t.Fatal(err, f.Errors)
	}
	for _, part := range []string{`<th class="kept num">`, `<td class="num"><b>42`, `<th class="num">Count`, `<td class="num">42`, "Prepared by the agent", "checked against the rows"} {
		if strings.Count(f.HTML, part) != 1 {
			t.Errorf("missing %s in %s", part, f.HTML)
		}
	}
}

func TestDisplayDiagram(t *testing.T) {
	src := `<ab-diagram>A -> B : out
B -> A : back
B -> C : then</ab-diagram>`
	f, err := BuildDisplay(src, Source{})
	if err != nil || strings.Count(f.HTML, "stroke-dasharray") != 2 || !strings.Contains(f.HTML, "@container") {
		t.Fatal(err, f.HTML)
	}
}
