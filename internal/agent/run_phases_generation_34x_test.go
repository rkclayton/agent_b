package agent

import (
	"testing"
	"time"

	"harness/internal/llm"
)

// Item 34x: generating time is the server's own figure where it gave one, else
// first streamed token to the end of the call; nothing before the first token.
func TestGenerationTimeExcludesWaitingAndPrefill34x(t *testing.T) {
	start := time.Unix(1000, 0)
	if ms, source := generationMS(llm.Timings{"predicted_ms": 1234.6}, start, start.Add(9*time.Second)); ms != 1235 || source != "server" {
		t.Fatalf("server figure: %d %s", ms, source)
	}
	if ms, source := generationMS(llm.Timings{}, start.Add(4*time.Second), start.Add(6500*time.Millisecond)); ms != 2500 || source != "measured" {
		t.Fatalf("measured: %d %s", ms, source)
	}
	if ms, _ := generationMS(nil, time.Time{}, start); ms != 0 {
		t.Fatalf("no first token gave %d", ms)
	}
}
