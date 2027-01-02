package probe

import (
	"context"
	"errors"
	"net"
	"strings"

	"harness/internal/config"
)

// A CHECK HAS THREE OUTCOMES: yes, no, and INCONCLUSIVE - a timeout, a 503, a busy
// slot, no answer at all. Only a clear no may change a stored capability. The same
// three outcomes are what the periodic health check follows
// (internal/connections/probe_outcome.go); this is the one classifier, and both
// readers call it.
//
// The case it exists for: a model that could not answer in time while another agent
// held the GPU was written down as a model that cannot call tools, and that stored
// finding then stopped every run. The server had not changed; only its availability
// had.

// Outcome is which of the three a check reached.
type Outcome int

const (
	// Answered is a server that said it can.
	Answered Outcome = iota
	// Refused is a server that answered and said it cannot.
	Refused
	// Inconclusive is a check that reached no conclusion.
	Inconclusive
)

// inconclusiveMarkers are what "could not get an answer" looks like in the error
// text a check returns. Each names a failure to REACH a conclusion, not a
// conclusion: the server never said what it can do.
var inconclusiveMarkers = []string{
	"timeout", "timed out", "deadline exceeded",
	"connection refused", "connection reset", "no such host", "unreachable",
	"eof", "broken pipe", "temporarily unavailable",
	"503", "502", "504", "429",
	"busy", "overloaded", "model is loading", "slot unavailable",
}

// NotChecked is a check that never ran — there is nothing to ask yet, such as a tool
// check with no model chosen. It reaches no conclusion, so it changes nothing that is
// stored. It is named here because it means the same thing as a timeout does to the
// value on disk.
var NotChecked = errors.New("probe: nothing asked")

// Classify reads a check's error. No error at all is an answer; anything that names
// an unreachable or busy server is inconclusive; a server that answered and said no
// is a refusal.
func Classify(err error) Outcome {
	if err == nil {
		return Answered
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, NotChecked) {
		return Inconclusive
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return Inconclusive
	}
	text := strings.ToLower(err.Error())
	for _, marker := range inconclusiveMarkers {
		if strings.Contains(text, marker) {
			return Inconclusive
		}
	}
	return Refused
}

// KeepOnNoAnswer is what to store for one capability after a check: the value the
// check found when it reached a conclusion, and the value already stored when it did
// not. The caller says which case it took in the check's own finding line, so the
// screen can show that nobody has confirmed this since.
func KeepOnNoAnswer[T any](found T, err error, saved T) (value T, kept bool) {
	if Classify(err) == Inconclusive {
		return saved, true
	}
	return found, false
}

// checkFinding is the one line a capability check leaves for the screen. When the
// check reached no conclusion it says the stored value was kept and why, rather
// than reporting the model as unable to do what nobody got an answer about.
func checkFinding(name string, value bool, kept bool) string {
	if kept {
		return name + ": kept " + availability(value) + " (no answer)"
	}
	return name + ": " + availability(value)
}

// Words is what these capabilities amount to, in the few words a result line holds.
func Words(caps config.Capabilities) string {
	can := make([]string, 0, 3)
	if caps.ToolCalls {
		can = append(can, "call tools")
	}
	switch caps.Vision {
	case config.VisionReadsImages:
		can = append(can, "read pictures")
	case config.VisionAcceptsUnreadable:
		can = append(can, "take pictures it cannot read")
	}
	if caps.DocumentInput {
		can = append(can, "read documents")
	}
	if len(can) == 0 {
		return "text only"
	}
	return "can " + strings.Join(can, ", ")
}
