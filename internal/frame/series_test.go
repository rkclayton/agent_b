package frame

import (
	"strings"
	"testing"
)

func TestNamedSeriesAndExportOrder(t *testing.T) {
	const chart = "<ab-chart kind=\"line\">Coffee: 14 Bugs: 3\nCoffee: 19, Bugs: 6\nCoffee: 11 Bugs: 2\nCoffee: 25 Bugs: 9\nCoffee: 17 Bugs: 5\nCoffee: 30 Bugs: 14</ab-chart>"
	f := build(t, chart)
	if strings.Count(f.HTML, "<circle ") != 12 || strings.Count(f.HTML, "<polyline ") != 2 {
		t.Error("missing series", f.Errors)
	}
	source := Source{Rows: func(string, string) (Table, error) {
		return Table{Fields: []string{"name", "value"}, Rows: []map[string]any{{"name": "A", "value": 2}}}, nil
	}}
	tables, err := Export(chart+`<ab-chart rows="one" x="name" y="value"></ab-chart><ab-table rows="one"></ab-table>`, source)
	if err != nil || len(tables) != 3 {
		t.Fatalf("sections %d: %v", len(tables), err)
	}
	rows := tables[0].Rows
	if len(rows) != 7 || strings.Join(rows[0], ",") != "label,Coffee,Bugs" {
		t.Fatal(rows)
	}
	for i, want := range []string{"14,3", "19,6", "11,2", "25,9", "17,5", "30,14"} {
		if strings.Join(rows[i+1][1:], ",") != want {
			t.Error(i, rows[i+1])
		}
	}
	for _, bad := range []string{"A: 1 B: 2\nA: 1 C: 3", "A: 1 A: 2", "A: 1 B: 2\nX: 3", "A: 1,2 B: 3"} {
		if f := build(t, "<ab-chart>"+bad+"</ab-chart>"); len(f.Errors) == 0 {
			t.Error("ambiguous chart accepted", bad)
		}
	}
}

func TestCompleteEdgeLabels(t *testing.T) {
	f := build(t, "<ab-diagram>A -> B : we all test in prod\nB -> A : lies</ab-diagram>")
	if strings.Count(f.HTML, "in prod") != 2 || strings.Contains(f.HTML, "…") || strings.Contains(f.HTML, `y="4">lies`) {
		t.Fatal("clipped edge label")
	}
}
