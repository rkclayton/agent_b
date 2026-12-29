package broker

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// counterRule makes the stand-in hold the device's CIPHERTEXT to the server's rule
// (agent_b_server handleSessionCiphertext): the counter must be the session's next one,
// checked first; then, during the spell, the frame is refused rate_limited without
// spending its counter. A frame out of order is recorded and lost, as the server closes
// the session on it.
func counterRule(b *standInBroker, spell func() bool) func() []string {
	var mu sync.Mutex
	next := map[string]uint64{}
	var violations []string
	key := fmt.Sprintf("device 0x%02x", FrameCiphertext)
	b.mu.Lock()
	b.deadline = time.Minute
	if b.lose == nil {
		b.lose = map[string]bool{}
	}
	b.inject = func(from string, frame Frame) {
		if from != "device" || frame.Type != FrameCiphertext {
			return
		}
		var payload CiphertextFrame
		_ = DecodeInto(frame.Payload, &payload)
		mu.Lock()
		want, seen := next[payload.SessionID]
		if !seen {
			want = payload.Counter
		}
		lose, refuse := false, false
		switch {
		case payload.Counter != want:
			violations = append(violations, fmt.Sprintf("counter %d, the session's next is %d", payload.Counter, want))
			lose = true
		case spell():
			refuse, lose = true, true
			next[payload.SessionID] = want
		default:
			next[payload.SessionID] = want + 1
		}
		mu.Unlock()
		if lose {
			b.mu.Lock()
			b.lose[key] = true
			b.mu.Unlock()
		}
		if refuse {
			b.sendTo("device", FrameError, ErrorPayload{Code: "rate_limited", Detail: "blocked", Fatal: false})
		}
	}
	b.mu.Unlock()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), violations...)
	}
}

// Item 35k check 3: a six-second refusal spell with sends before, during and after it.
// Every message is delivered once and in order, and the session is never closed on the
// counter rule: what is sent during the spell waits behind the refused frame.
func TestARefusalSpellKeepsTheSessionAndTheOrder35k(t *testing.T) {
	b := newStandIn(t)
	received := make(chan string, 16)
	agent, device := linkThrough(t, b, func(_, plaintext []byte) []byte { received <- string(plaintext); return nil }, func([]byte) {})
	var mu sync.Mutex
	var spellFrom, spellTo time.Time
	violations := counterRule(b, func() bool {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		return !spellFrom.IsZero() && !now.Before(spellFrom) && now.Before(spellTo)
	})
	var handles []*DeviceDelivery
	send := func(text string) {
		handle, err := device.SendWithHandle(context.Background(), []byte(text))
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		handles = append(handles, handle)
	}
	send("before")
	if got := <-received; got != "before" {
		t.Fatalf("received %q", got)
	}
	mu.Lock()
	spellFrom = time.Now()
	spellTo = spellFrom.Add(6 * time.Second)
	mu.Unlock()
	send("first in the spell")
	time.Sleep(3 * time.Second)
	send("second in the spell")
	send("third in the spell")
	time.Sleep(time.Until(spellTo) + 200*time.Millisecond)
	send("after")
	want := []string{"first in the spell", "second in the spell", "third in the spell", "after"}
	var got []string
	for len(got) < len(want) {
		select {
		case text := <-received:
			got = append(got, text)
		case <-time.After(20 * time.Second):
			closes := b.closesSnapshot()
			t.Fatalf("received %v; counter violations %v; closes %v", got, violations(), closes)
		}
	}
	select {
	case extra := <-received:
		t.Fatalf("delivered twice: %q after %v", extra, got)
	case <-time.After(500 * time.Millisecond):
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order %v", got)
	}
	for _, handle := range handles {
		select {
		case <-handle.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("a handle has no outcome")
		}
		if handle.Outcome() != "delivered" {
			t.Fatalf("outcome %q", handle.Outcome())
		}
	}
	closes := b.closesSnapshot()
	if v := violations(); len(v) != 0 || len(closes) != 0 || agent.Status().Reconnects != 0 {
		t.Fatalf("counter violations %v, closes %v, reconnects %d", v, closes, agent.Status().Reconnects)
	}
	t.Logf("spell of 6 s: %d refusals counted; every message delivered once, in order", device.RateLimited()["blocked"])
}
