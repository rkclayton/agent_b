package tools

import (
	"encoding/json"
	"harness/internal/events"
	"strings"
	"testing"
)

func TestRecallLargeResult769(t *testing.T) {
	const prefix = `{"assets":[{"name":"first"},{"name":"second"},{"name":"third"},{"name":"cobalt-bird"}],"padding":"`
	source := prefix + strings.Repeat("猫", 14000) + `"}`
	_, recall, s := recallWithRecord(t, source)
	s.ReplaceMessages([]events.Message{{Role: "tool", Name: "read_file", ID: "m1", Filed: ".agentb-tool-results/v2/expired"}})
	for _, args := range []map[string]any{{"id": "read_file:m1", "query": "COBALT_BIRD"}, {"query": "cobalt bird"}} {
		d := recall.CallDetailed(t.Context(), s, args)
		if d.Err != nil || !d.Untrusted || !strings.Contains(d.Content, "assets[3].name = cobalt-bird") || len(d.Content) > 1500 {
			t.Fatalf("match %v bytes %d %.100s", d.Err, len(d.Content), d.Content)
		}
	}
	var text strings.Builder
	for offset := 0; ; {
		body, err := recall.Call(t.Context(), s, map[string]any{"id": "read_file:m1", "offset": float64(offset)})
		var p resultPage
		if err != nil || json.Unmarshal([]byte(body), &p) != nil || p.Outline != "assets, padding" || len(p.Page) > 2048 {
			t.Fatal("page", err, p.Outline)
		}
		text.WriteString(p.Page)
		if p.Next == 0 {
			break
		}
		if p.Next <= offset {
			t.Fatal("page did not advance")
		}
		offset = p.Next
	}
	if text.String() != source {
		t.Fatal("pages changed content")
	}
	for _, id := range []string{"shell:m1", "read_file:gone"} {
		_, err := recall.Call(t.Context(), s, map[string]any{"id": id})
		if err == nil || !strings.Contains(err.Error(), "repeat "+strings.Split(id, ":")[0]) {
			t.Fatal(err)
		}
	}
}
