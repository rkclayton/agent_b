package agent

import (
	"testing"

	"harness/internal/events"
)

// Item 34z check 3: every sentence the command confirmation can name as its outside
// source has its fixed word, and nothing of the sentence reaches telemetry.
func TestEveryOutsideSourceHasItsFixedWord34z(t *testing.T) {
	cases := map[string]string{
		outsideSource("fetch_url", map[string]any{"url": "https://example.com/a"}): "web_page",
		outsideSource("fetch_url", map[string]any{}):                               "web_page",
		outsideSource("web_search", nil):                                           "search",
		outsideSource("call_service", map[string]any{"service": "weather"}):        "service",
		outsideSource("call_service", map[string]any{}):                            "service",
		outsideSource("delegate", nil):                                             "helper",
		outsideSource("read_file", map[string]any{"path": "notes.txt"}):            "other",
		outsideSource("something_else", nil):                                       "other",
		events.AttachedFileSource("C:/x/report.pdf"):                               "attachment",
		events.AttachedFileSource(""):                                              "attachment",
		"a saved tool result":                                                      "saved_result",
		"":                                                                         "other",
	}
	for source, want := range cases {
		if got := outsideKind(source); got != want {
			t.Errorf("outsideKind(%q) = %q, want %q", source, got, want)
		}
	}
}
