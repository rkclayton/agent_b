package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"harness/internal/llm"
)

// Model failure classes (item 345 check 3): an explicit capacity refusal of a
// request the server had not accepted, a model still loading, a quota or rate
// limit, a timeout, a dropped connection, or any other provider failure.
const (
	failureCapacity   = "capacity"
	failureLoading    = "loading"
	failureQuota      = "quota"
	failureTimeout    = "timeout"
	failureDisconnect = "disconnect"
	failureProvider   = "provider"
)

// The longest a turn waits behind another chat's run on a busy server, and
// how many times it waits in one model call.
const (
	capacityWaitLimit = 10 * time.Minute
	capacityWaits     = 3
)

// modelFailureClass names why a model call failed, from its status, its own
// type word and fixed words in the server's answer — never from guessing.
func modelFailureClass(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failureTimeout
	}
	if kind := llm.TransportKindOf(err); kind != "" {
		if strings.Contains(strings.ToLower(string(kind)), "timeout") {
			return failureTimeout
		}
		return failureDisconnect
	}
	status, kind := serverRefusal(err)
	text := strings.ToLower(err.Error())
	switch {
	case status == 0:
		return failureProvider
	case status == 429 || status == 402 || strings.Contains(kind, "quota") || strings.Contains(kind, "rate_limit") || strings.Contains(text, "quota"):
		return failureQuota
	case status == 503 && strings.Contains(text, "loading"):
		return failureLoading
	case status == 529 || strings.Contains(kind, "overloaded"):
		return failureCapacity
	case status == 503 && (strings.Contains(text, "slot") || strings.Contains(text, "busy") || strings.Contains(text, "capacity") || strings.Contains(text, "overloaded") || strings.Contains(text, "too many")):
		return failureCapacity
	}
	return failureProvider
}

// failureSentence is the first line a stopped run shows for its class.
func failureSentence(class string) string {
	switch class {
	case failureCapacity:
		return "The model server refused the request because it was busy."
	case failureLoading:
		return "The model server was still loading the model."
	case failureQuota:
		return "The model provider refused the request: quota or rate limit."
	case failureTimeout:
		return "The model server did not answer in time."
	case failureDisconnect:
		return "The connection to the model server dropped."
	}
	return ""
}

// SetConnectionWaiter lets a turn whose request a busy server refused wait for
// the other chat's run on the same connection to end (the scheduler sets it).
func (r *Runner) SetConnectionWaiter(wait func(ctx context.Context, sessionID, connectionID string, limit time.Duration) bool) {
	r.connectionWaiter = wait
}

// waitConnectionFree blocks while another active run uses the connection, up to
// the limit, and reports whether there was one to wait for.
func (s *Scheduler) waitConnectionFree(ctx context.Context, sessionID, connectionID string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	waited := false
	for {
		s.mu.Lock()
		other := false
		for id := range s.active {
			if id == sessionID || s.paused[id] {
				continue
			}
			if item, ok := s.registry.Get(id); ok && item.ConnectionID == connectionID {
				other = true
				break
			}
		}
		s.mu.Unlock()
		if !other {
			return waited
		}
		waited = true
		if time.Now().After(deadline) {
			return waited
		}
		select {
		case <-ctx.Done():
			return waited
		case <-time.After(250 * time.Millisecond):
		}
	}
}
