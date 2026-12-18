package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// fill36n gives the chat an earlier exchange of about the given share of the usable context
// (before the prompt estimate's guard), then the current task.
func fill36n(t *testing.T, runner *Runner, item *session.Session, share float64) {
	t.Helper()
	connection, _ := runner.connection("main")
	usable := float64(connection.Context.NCtx - connection.Context.OutputReserve())
	item.Append(events.Message{ID: "old-answer", Role: "assistant", Category: "history", Content: strings.Repeat("word ", int(share*usable*3.6/5))})
	item.Append(events.Message{ID: "u2", Role: "user", Category: "history", Content: "next task"})
}

type compactions36n struct {
	mu       sync.Mutex
	triggers []string
	data     []map[string]any
}

func watch36n(runner *Runner) *compactions36n {
	seen := &compactions36n{}
	runner.bus.SetObserver(func(event events.Event) {
		if event.Type == events.Compaction {
			data, _ := event.Data.(map[string]any)
			seen.mu.Lock()
			seen.triggers = append(seen.triggers, fmtTrigger(data))
			seen.data = append(seen.data, data)
			seen.mu.Unlock()
		}
	})
	return seen
}

func fmtTrigger(data map[string]any) string {
	trigger, _ := data["trigger"].(string)
	return trigger
}

func answer36n(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "done"}, "finish_reason": "stop"}}})
	}
}

// Check 2: a model set to compact at 65 compacts at 65 percent; another model on the same
// installation, with no value of its own, still compacts at 90.
func TestEachModelCompactsAtItsOwnLine36n(t *testing.T) {
	for _, row := range []struct {
		name      string
		compactAt float64
		want      bool
	}{{"compact at 65", .65, true}, {"installation 90", 0, false}} {
		t.Run(row.name, func(t *testing.T) {
			runner, item, closeServer := backstopFixture(t, answer36n(t), func(*config.Config) {})
			defer closeServer()
			connection, _ := runner.connection("main")
			connection.Context.CompactAtPct = row.compactAt
			off := 0.0
			connection.Context.CompactWhenDonePct = &off // the soft line is tested on its own
			fill36n(t, runner, item, .72)
			seen := watch36n(runner)
			if reason, detail, _ := runner.Run(context.Background(), item, "r1"); reason != "done" {
				t.Fatalf("%s %s", reason, detail)
			}
			compacted := len(seen.triggers) > 0 && seen.triggers[0] == "summary_pct"
			if compacted != row.want {
				t.Fatalf("compactions %v, want compacted=%t", seen.triggers, row.want)
			}
		})
	}
}

// Check 3: with no value set the line is the installation's 90 percent and the soft line 65.
func TestNoValueIsTheInstallationsLine36n(t *testing.T) {
	var c config.Context
	if c.CompactLine(.9) != .9 || c.SoftLine(.9) != config.DefaultCompactWhenDonePct {
		t.Fatalf("hard %v soft %v", c.CompactLine(.9), c.SoftLine(.9))
	}
	off := 0.0
	c.CompactWhenDonePct = &off
	if c.SoftLine(.9) != 0 {
		t.Fatal("blank is not off")
	}
	high := .8
	c.CompactWhenDonePct, c.CompactAtPct = &high, .7
	if c.SoftLine(c.CompactLine(.9)) != .7 {
		t.Fatal("the soft line went above the hard one")
	}
}

// Check 7: a run that ends as done past the soft line compacts before the next message, and
// the next message is answered on the compacted context; under it nothing happens; a run that
// is stopped, or ends any way but done, does not compact at its end.
func TestASoftLineCompactsWhenARunEndsAsDone36n(t *testing.T) {
	for _, row := range []struct {
		name  string
		share float64
		end   string
		want  bool
	}{{"done at 70", .70, "done", true}, {"done at 50", .50, "done", false}, {"stopped at 70", .70, "stopped", false}, {"empty reply at 70", .70, "empty", false}} {
		t.Run(row.name, func(t *testing.T) {
			var mu sync.Mutex
			sizes := []int{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, request *http.Request) {
				mu.Lock()
				body, _ := io.ReadAll(request.Body)
				if strings.Contains(string(body), `"stream":true`) { // the turn's own request, not the hand-off
					sizes = append(sizes, len(body))
					if strings.Contains(string(body), "Fresh-context hand-off:") || strings.Contains(string(body), "tokens removed; nothing summarized") {
						t.Errorf("compaction wording reached model request")
					}
				}
				mu.Unlock()
				content := "done"
				switch {
				case row.end == "empty":
					content = ""
				case row.end == "stopped":
					cancel()
				}
				writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}, "finish_reason": "stop"}}})
			}, func(*config.Config) {})
			defer closeServer()
			fill36n(t, runner, item, row.share)
			seen := watch36n(runner)
			reason, _, _ := runner.Run(ctx, item, "r1")
			ended := false
			for _, trigger := range seen.triggers {
				ended = ended || trigger == "run_end"
			}
			if ended != row.want {
				t.Fatalf("run ended %s; compactions %v %v, want at the end=%t", reason, seen.triggers, seen.data, row.want)
			}
			if !row.want {
				return
			}
			// the next message is answered on the compacted context
			before := sizes[len(sizes)-1]
			item.Append(events.Message{ID: "u3", Role: "user", Category: "history", Content: "next"})
			if reason, _, _ := runner.Run(context.Background(), item, "r2"); reason != "done" {
				t.Fatalf("next run %s", reason)
			}
			after := sizes[len(sizes)-1]
			if after*2 >= before {
				t.Fatalf("next request %d bytes after a crossing request of %d", after, before)
			}
		})
	}
}
