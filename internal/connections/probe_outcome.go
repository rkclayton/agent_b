package connections

import (
	"strings"
	"time"

	"harness/internal/probe"
)

// A PROBE HAS THREE OUTCOMES.
//
// Yes, no, and INCONCLUSIVE - a timeout, a 503, a busy slot, no answer at all,
// or a reply that is neither a tool call nor a refusal. Only a clear no may
// downgrade a stored finding.
//
// acme's 08:06:27 findings are what this is for: `apply-template tools:
// available` written beside `tool calls: unavailable`, recorded while another
// agent held the GPU. A model that could not answer in time was written down as
// a model that cannot call tools, and that stored finding then stopped every
// run. The server had not changed; only its availability had.
//
// So an inconclusive probe keeps the previous finding, marks it `unverified
// since <time>`, and tries again on a backoff. Which outcome an error is, is
// decided in one place, internal/probe/outcome.go, shared with the checks Test
// runs.

// probeOutcome is which of the three a probe reached.
type probeOutcome int

const (
	probeAnswered probeOutcome = iota
	probeRefused
	probeInconclusive
)

func (o probeOutcome) String() string {
	switch o {
	case probeAnswered:
		return "yes"
	case probeRefused:
		return "no"
	default:
		return "inconclusive"
	}
}

// classifyProbe says which outcome an error is. A check's own error and a
// health check's reach the same decision from the same words.
func classifyProbe(err error) probeOutcome {
	switch probe.Classify(err) {
	case probe.Answered:
		return probeAnswered
	case probe.Refused:
		return probeRefused
	}
	return probeInconclusive
}

// unverifiedFinding is the line an inconclusive probe leaves behind. The stored
// capabilities are untouched; this says only that nobody has confirmed them
// since a given moment, which is a different claim from "this server cannot".
func unverifiedFinding(at time.Time, reason string) string {
	return "unverified since " + at.UTC().Format(time.RFC3339) + ": " + reason
}

// keepFindingsUnverified returns the capabilities to store after an
// inconclusive probe: the previous ones, with the unverified line added and any
// earlier unverified line replaced, so the findings never accumulate one per
// failed attempt.
func keepFindingsUnverified(previous []string, at time.Time, reason string) []string {
	kept := make([]string, 0, len(previous)+1)
	for _, finding := range previous {
		if strings.HasPrefix(finding, "unverified since ") || strings.HasPrefix(finding, "probe failed: ") {
			continue
		}
		kept = append(kept, finding)
	}
	return append(kept, unverifiedFinding(at, reason))
}
