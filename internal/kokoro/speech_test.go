package kokoro

import (
	"fmt"
	"strings"
	"testing"
)

func TestTechnicalSpeech(t *testing.T) {
	d := Dictionary{"local": "lˈOkəl", "storage": "stˈɔɹɪʤ", "move": "mˈuv", "file": "fˈIl", "expire": "ɛkspˈIɚ", "next": "nˈɛkst", "dot": "dˈɑt"}
	for w, want := range map[string]string{"SSL": "ˈɛs ˈɛs ˈɛl", "moved": "mˈuvd", "files": "fˈIlz", "expiring": "ɛkspˈIɚɪŋ", "localStorage": "lˈOkəl stˈɔɹɪʤ", "Meraki": "məɹˈɑki", "tailnet": "tˈAlnɛt"} {
		if got := d.Sounds(w); got != want {
			t.Errorf("%s = %s, want %s", w, got, want)
		}
	}
	lines := technicalFixture()
	if len(lines) != 200 {
		t.Fatalf("%d sentences", len(lines))
	}
	for _, sentence := range lines {
		if len(d.Pieces(sentence, "")) == 0 {
			t.Fatal("empty", sentence)
		}
		for _, p := range d.Pieces(sentence, "") {
			if len([]rune(p.Phones)) > 46 || strings.ContainsAny(p.Phones, "0123456789") {
				t.Fatal(p)
			}
			for _, w := range strings.Fields(sentence) {
				if len(w) > 3 && strings.Contains(p.Phones, strings.ToLower(w)) {
					t.Fatalf("raw %q in %s", w, p.Phones)
				}
			}
		}
	}
}
func technicalFixture() []string {
	var lines []string
	for _, id := range strings.Fields("SSL DNS CSV JSON GOOS TSV SSH HTTP GPU HTML") {
		for _, word := range strings.Fields("tailnet Meraki localStorage kubelet configured kubectl cacheFile pixelMap webhook sitemap filename config unlisted zipper quux nexora workdir logFile buildTag wireguard") {
			lines = append(lines, fmt.Sprintf("Check the %s file because %s moved next.", id, word))
		}
	}
	return lines
}
