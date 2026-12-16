package agent

import (
	"math"
	"time"
	"unicode/utf8"

	"harness/internal/events"
	"harness/internal/tools"
)

// Item 357: a running helper's speed, measured as the main run's is (projection item 34p): the
// characters of its current model answer since its first one, over 3.6 characters a token, over
// the seconds since that first one. Published on the parent's helper progress at most twice a
// second; between answers the last figure stands on the page.
type helperSpeed struct {
	started time.Time
	chars   int
	sent    time.Time
}

const helperSpeedEvery = 500 * time.Millisecond

func (x *runState) helperAnswerBegins() {
	x.speed = helperSpeed{}
}

func (x *runState) helperDelta(text string, now time.Time) {
	if x.s.ParentSessionID == "" || text == "" {
		return
	}
	if x.speed.started.IsZero() {
		x.speed.started = now
	}
	x.speed.chars += utf8.RuneCountInString(text)
	if now.Sub(x.speed.sent) < helperSpeedEvery {
		return
	}
	x.speed.sent = now
	seconds := math.Max(.25, now.Sub(x.speed.started).Seconds())
	rate := int(math.Round(float64(x.speed.chars) / 3.6 / seconds))
	if rate <= 0 {
		return
	}
	x.r.bus.PublishTransient(events.New(events.DelegatedUsage, x.s.ParentSessionID, x.runID, map[string]any{"child_id": x.s.ID, "ref": helperReference(x.s), "status": "running", "stage": "call_model", "turn": x.turn, "live": true, "rate": rate}))
}

// helperTotals is a finished helper's total output tokens and its average speed over the time
// its answers were being written.
func helperTotals(steps []tools.DelegateStep) (tokens, rate int) {
	var ms int64
	for _, step := range steps {
		tokens += step.OutputTokens
		ms += step.OutputMS
	}
	if tokens > 0 && ms > 0 {
		rate = int(math.Round(float64(tokens) / (float64(ms) / 1000)))
	}
	return tokens, rate
}
