package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
)

// Item 36j check 6: sixty turns against a stand-in that reasons about 500 tokens a turn. With
// reasoning kept the chat reaches compaction and every turn still completes; the request
// sizes per turn are logged for the report, kept and not kept.
func TestSixtyTurnsWithReasoningKeptReachCompaction36j(t *testing.T) {
	thought := strings.Repeat("I plan the next step carefully and weigh each option before I answer. ", 30)
	for _, preserve := range []bool{false, true} {
		var mu sync.Mutex
		sizes := []int{}
		runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
			var wire struct {
				Messages json.RawMessage `json:"messages"`
			}
			_ = json.NewDecoder(request.Body).Decode(&wire)
			mu.Lock()
			sizes = append(sizes, len(wire.Messages))
			mu.Unlock()
			writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": thought, "content": "Done with this step."}, "finish_reason": "stop"}}})
		}, func(*config.Config) {})
		connection, _ := runner.connection("main")
		connection.Reasoning.Control, connection.Reasoning.Preserve = "chat_template_kwargs", preserve
		mains := []int{}
		for turn := 1; turn <= 60; turn++ {
			if turn > 1 {
				item.Append(events.Message{ID: fmt.Sprintf("u%d", turn), Role: "user", Category: "history", Content: fmt.Sprintf("step %d", turn)})
			}
			before := len(sizes)
			reason, detail, _ := runner.Run(context.Background(), item, fmt.Sprintf("r%d", turn))
			if reason != "done" {
				t.Fatalf("preserve=%t turn %d: %s %s", preserve, turn, reason, detail)
			}
			mu.Lock()
			// the turn's own request is its last; a compaction asks first
			mains = append(mains, sizes[len(sizes)-1])
			if len(sizes)-before > 1 {
				t.Logf("preserve=%t turn %d: %d requests (compaction)", preserve, turn, len(sizes)-before)
			}
			mu.Unlock()
		}
		compacted := false
		for index := 1; index < len(mains); index++ {
			if mains[index] < mains[index-1]*7/10 {
				compacted = true
			}
		}
		var line strings.Builder
		for index := 0; index < len(mains); index += 5 {
			fmt.Fprintf(&line, " t%d=%d", index+1, mains[index]/4)
		}
		t.Logf("preserve=%t request tokens (bytes/4) per turn:%s t60=%d; compacted=%t", preserve, line.String(), mains[59]/4, compacted)
		if preserve && !compacted {
			t.Fatal("sixty turns with reasoning kept did not reach compaction")
		}
		closeServer()
	}
}
