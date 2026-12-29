package broker

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Item 34z check 1: a nonfatal rate_limited, in both roles. The stand-in refuses the
// sender's CIPHERTEXT as the server's relay does — the frame is not relayed and the
// sender gets ERROR rate_limited fatal:false with a standing word — `refusals` times
// (forever when negative), then relays it.

func quickRateRetry(t *testing.T) {
	t.Helper()
	first, ceiling, giveUp := rateRetryFirst.Load(), rateRetryMax.Load(), rateGiveUpAfter.Load()
	rateRetryFirst.Store(int64(100 * time.Millisecond))
	rateRetryMax.Store(int64(400 * time.Millisecond))
	rateGiveUpAfter.Store(int64(1500 * time.Millisecond))
	t.Cleanup(func() { rateRetryFirst.Store(first); rateRetryMax.Store(ceiling); rateGiveUpAfter.Store(giveUp) })
}

// refuseRelay makes the stand-in refuse role's next CIPHERTEXT frames and records when
// each of them arrived.
func refuseRelay(b *standInBroker, role string, refusals int) func() []time.Time {
	var mu sync.Mutex
	var arrivals []time.Time
	key := fmt.Sprintf("%s 0x%02x", role, FrameCiphertext)
	b.mu.Lock()
	b.deadline = time.Minute
	if b.lose == nil {
		b.lose = map[string]bool{}
	}
	b.inject = func(from string, frame Frame) {
		if from != role || frame.Type != FrameCiphertext {
			return
		}
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		refuse := refusals < 0 || len(arrivals) <= refusals
		mu.Unlock()
		if refuse {
			b.mu.Lock()
			b.lose[key] = true
			b.mu.Unlock()
			b.sendTo(role, FrameError, ErrorPayload{Code: "rate_limited", Detail: "over_allowance", Fatal: false})
		}
	}
	b.mu.Unlock()
	return func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Time(nil), arrivals...)
	}
}

func checkBackoff(t *testing.T, arrivals []time.Time) {
	t.Helper()
	for index := 1; index < len(arrivals); index++ {
		gap := arrivals[index].Sub(arrivals[index-1])
		want := rateRetryDelay(index - 1)
		if gap < want-20*time.Millisecond {
			t.Fatalf("resend %d came %s after the refusal, want at least %s", index, gap, want)
		}
	}
}

func TestTheDeviceSendsARateLimitedMessageAgain34z(t *testing.T) {
	quickRateRetry(t)
	b := newStandIn(t)
	received := make(chan string, 4)
	agent, device := linkThrough(t, b, func(_, plaintext []byte) []byte { received <- string(plaintext); return nil }, func([]byte) {})
	arrivals := refuseRelay(b, "device", 3)
	handle, err := device.SendWithHandle(context.Background(), []byte("slowed"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatalf("no outcome; arrivals %d", len(arrivals()))
	}
	if handle.Outcome() != "delivered" {
		t.Fatalf("outcome %q", handle.Outcome())
	}
	if got := <-received; got != "slowed" {
		t.Fatalf("received %q", got)
	}
	select {
	case extra := <-received:
		t.Fatalf("delivered twice: %q", extra)
	case <-time.After(500 * time.Millisecond):
	}
	got := arrivals()
	checkBackoff(t, got)
	if len(got) != 4 || device.RateLimited()["over_allowance"] != 3 {
		t.Fatalf("arrivals %d, counted %v", len(got), device.RateLimited())
	}
	closes := b.closesSnapshot()
	if agent.Status().Reconnects != 0 || len(closes) != 0 {
		t.Fatalf("the link was cut: %v", closes)
	}
	t.Logf("device: refused 3 times, delivered on try 4 after %s", got[3].Sub(got[0]).Round(time.Millisecond))
}

func TestTheDeviceGivesUpOnAMessageTheRelayNeverAllows34z(t *testing.T) {
	quickRateRetry(t)
	b := newStandIn(t)
	received := make(chan string, 4)
	agent, device := linkThrough(t, b, func(_, plaintext []byte) []byte { received <- string(plaintext); return nil }, func([]byte) {})
	arrivals := refuseRelay(b, "device", -1)
	started := time.Now()
	handle, err := device.SendWithHandle(context.Background(), []byte("never"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-handle.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("no outcome")
	}
	if handle.Outcome() != "rate_limited" {
		t.Fatalf("outcome %q", handle.Outcome())
	}
	select {
	case got := <-received:
		t.Fatalf("a refused message arrived: %q", got)
	default:
	}
	closes := b.closesSnapshot()
	if agent.Status().State != "phone connected" || len(closes) != 0 || device.Counters().Unacknowledged != 0 {
		t.Fatalf("after giving up: %+v closes %v counters %+v", agent.Status(), closes, device.Counters())
	}
	checkBackoff(t, arrivals())
	t.Logf("device: gave up after %s and %d tries; link up", time.Since(started).Round(time.Millisecond), len(arrivals()))
}

func TestThePCSendsARateLimitedMessageAgain34z(t *testing.T) {
	quickRateRetry(t)
	b := newStandIn(t)
	received := make(chan string, 4)
	agent, _ := linkThrough(t, b, echo, func(plaintext []byte) { received <- string(plaintext) })
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no session")
		}
	}
	arrivals := refuseRelay(b, "agent", 3)
	if err := agent.Deliver([]byte("slowed")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if got != "slowed" {
			t.Fatalf("received %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("not delivered; arrivals %d", len(arrivals()))
	}
	select {
	case extra := <-received:
		t.Fatalf("delivered twice: %q", extra)
	case <-time.After(500 * time.Millisecond):
	}
	for deadline := time.Now().Add(3 * time.Second); agent.Pending() != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the ACK did not clear the pending message")
		}
	}
	got := arrivals()
	checkBackoff(t, got)
	if len(got) != 4 || agent.RateLimited()["over_allowance"] != 3 || agent.Status().Reconnects != 0 {
		t.Fatalf("arrivals %d counted %v reconnects %d", len(got), agent.RateLimited(), agent.Status().Reconnects)
	}
	t.Logf("PC: refused 3 times, delivered on try 4 after %s", got[3].Sub(got[0]).Round(time.Millisecond))
}

func TestThePCGivesUpOnAMessageTheRelayNeverAllows34z(t *testing.T) {
	quickRateRetry(t)
	b := newStandIn(t)
	received := make(chan string, 4)
	agent, _ := linkThrough(t, b, echo, func(plaintext []byte) { received <- string(plaintext) })
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no session")
		}
	}
	var events []string
	var mu sync.Mutex
	agent.OnSessionEvent(func(line string) { mu.Lock(); events = append(events, line); mu.Unlock() })
	arrivals := refuseRelay(b, "agent", -1)
	started := time.Now()
	if err := agent.Deliver([]byte("never")); err != nil {
		t.Fatal(err)
	}
	// The frame leaves the pending list before its line is recorded: wait for the line.
	gaveUp := func() int {
		mu.Lock()
		defer mu.Unlock()
		count := 0
		for _, line := range events {
			if strings.HasPrefix(line, "rate limited: 1 messages given up after ") {
				count++
			}
		}
		return count
	}
	for deadline := time.Now().Add(10 * time.Second); gaveUp() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never given up; arrivals %d, pending %d", len(arrivals()), agent.Pending())
		}
	}
	time.Sleep(200 * time.Millisecond)
	if gaveUp() != 1 || agent.Pending() != 0 || agent.Status().State != "phone connected" || agent.Status().Reconnects != 0 {
		t.Fatalf("given-up lines %d, pending %d, %+v", gaveUp(), agent.Pending(), agent.Status())
	}
	select {
	case got := <-received:
		t.Fatalf("a refused message arrived: %q", got)
	default:
	}
	checkBackoff(t, arrivals())
	t.Logf("PC: gave up after %s and %d tries; link up", time.Since(started).Round(time.Millisecond), len(arrivals()))
}
