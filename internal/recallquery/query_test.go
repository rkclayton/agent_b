package recallquery

import (
	"bufio"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRankAndOriginalLines760(t *testing.T) {
	q := New("alpha beta ALPHA")
	if len(q.Words) != 2 {
		t.Fatal(q)
	}
	q = New("alpha beta")
	for text, want := range map[string]int{"ALPHA BETA": 3, "beta/alpha": 2, "aL-ph_a": 1, "unrelated": 0} {
		if got := q.Match(text); got.Score != want {
			t.Fatalf("%q %+v", text, got)
		}
	}
	got := q.Match("東京\nα\na-lpha in a path\nbeta in another\nother")
	if strings.Join(got.Lines, "|") != "a-lpha in a path|beta in another" || got.Start != len("東京\nα\n") {
		t.Fatal(got)
	}
}
func TestStreamingRecord760(t *testing.T) {
	for i := 0; i < 16; i++ {
		q := New("référence key_val")
		var got Match
		if err := q.Scan(bufio.NewReaderSize(strings.NewReader(strings.Repeat(" ", i)+"référence\n"+strings.Repeat("z", 80)+"KEY-VAL"), 16), &got); err != nil || got.Score != 2 || !utf8.ValidString(strings.Join(got.Lines, "")) {
			t.Fatalf("%d %v %+v", i, err, got)
		}
	}
}
func TestCommonWordBound760(t *testing.T) {
	q := New("red blue green orange yellow purple")
	var got Match
	if err := q.Scan(bufio.NewReader(strings.NewReader(strings.Repeat("red\nblue\ngreen\norange\nyellow\npurple\n", 30000))), &got); err != nil || len(got.Lines) != 4 || got.Score != 6 {
		t.Fatal(err, got)
	}
}
