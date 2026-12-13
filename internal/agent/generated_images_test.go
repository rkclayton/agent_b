package agent

import (
	"context"
	"strings"
	"testing"

	"harness/internal/events"
	"harness/internal/session"
)

func TestPhoneOutputNoticeRequiresSuccessfulLiveGeneration37d(t *testing.T) {
	paired := WithPhoneOutput(t.Context(), "fixture-pairing")
	cancelled, cancel := context.WithCancel(paired)
	cancel()
	for _, check := range []struct {
		name    string
		context context.Context
		ok      bool
		origin  string
		want    bool
	}{
		{"pairing", paired, true, "", true},
		{"cancelled", cancelled, true, "", false},
		{"provider failure", paired, false, "", false},
		{"desktop", t.Context(), true, "", false},
		{"imported mirror", paired, true, "phone", false},
	} {
		t.Run(check.name, func(t *testing.T) {
			bus := events.NewBus()
			sent := 0
			bus.SetObserver(func(event events.Event) {
				if event.Type == events.ImagesGenerated {
					sent++
				}
			})
			state := runState{r: &Runner{bus: bus}, s: &session.Session{ID: "fixture-chat", Origin: check.origin}, ctx: check.context, runID: "fixture-run", turn: 2}
			state.publishGeneratedImages(&runToolResult{
				call: events.ToolCall{ID: "fixture-call", Name: "image"}, ok: check.ok,
				metadata: map[string]any{"files": []any{map[string]any{
					"path": "fixture, picture.png", "mime": "image/png", "bytes": int64(36),
					"sha256": strings.Repeat("a", 64), "width": 2, "height": 3,
				}}},
			})
			if (sent == 1) != check.want || sent > 1 {
				t.Fatalf("number of generated image notices: %d", sent)
			}
		})
	}
}
