package broker

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Item 350 check 4: on the relay, a command's response is not held behind bulk stream
// units. During rel-1.62.372's 400-unit downstream transfer the command's round trip is
// under 250 ms, and the units still arrive in the order they were sent.
func TestAResponseIsNotHeldBehindBulkOnTheRelay350(t *testing.T) {
	const count, size = 400, 1024
	b := newStandIn(t)
	b.mu.Lock()
	b.deadline = 30 * time.Second
	b.mu.Unlock()
	var mu sync.Mutex
	var order []int
	done := make(chan struct{})
	replies := make(chan string, 4)
	bulk := strings.Repeat("x", size)
	received := func(plaintext []byte) {
		if strings.HasPrefix(string(plaintext), "echo:") {
			replies <- string(plaintext)
			return
		}
		index, err := strconv.Atoi(string(plaintext[:6]))
		if err != nil {
			t.Errorf("unit %q", plaintext[:6])
			return
		}
		mu.Lock()
		order = append(order, index)
		if len(order) == count {
			close(done)
		}
		mu.Unlock()
	}
	var handledMu sync.Mutex
	handled := map[string]time.Time{}
	handle := func(id, plaintext []byte) []byte {
		if strings.HasPrefix(string(plaintext), "stop") {
			handledMu.Lock()
			handled[string(plaintext)] = time.Now()
			handledMu.Unlock()
		}
		return echoPrefix(id, plaintext)
	}
	agent, device := linkDirect(t, b, false, false, handle, received)
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent's session is not up: %+v", agent.Status())
		}
	}
	started := time.Now()
	go func() {
		for index := range count {
			if err := agent.Deliver([]byte(fmt.Sprintf("%06d%s", index, bulk))); err != nil {
				t.Errorf("unit %d: %v", index, err)
				return
			}
		}
	}()
	var worst time.Duration
	for index := range 3 {
		time.Sleep(300 * time.Millisecond)
		asked := time.Now()
		text := fmt.Sprintf("stop %d", index)
		roundTrip(t, device, replies, text)
		worst = max(worst, time.Since(asked))
		handledMu.Lock()
		t.Logf("%s: up %s, down %s", text, handled[text].Sub(asked).Round(time.Millisecond), time.Since(handled[text]).Round(time.Millisecond))
		handledMu.Unlock()
	}
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the transfer did not finish")
	}
	took := time.Since(started)
	mu.Lock()
	defer mu.Unlock()
	for index, got := range order {
		if got != index {
			t.Fatalf("unit %d arrived in place %d", got, index)
		}
	}
	t.Logf("relay: %d units of %d B in %s (%.0f units/s); worst command round trip during the transfer %s",
		count, size, took.Round(time.Millisecond), float64(count)/took.Seconds(), worst.Round(time.Millisecond))
	if worst >= 250*time.Millisecond {
		t.Fatalf("a command's round trip took %s during the transfer, want under 250 ms", worst)
	}
}
