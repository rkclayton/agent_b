package direct

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// pairOfEnds starts an agent and a device that trickle their candidates to each
// other directly, standing in for the broker's signaling.
func pairOfEnds(t *testing.T) (*Endpoint, *Endpoint, chan []byte, chan []byte) {
	t.Helper()
	return pairOfEndsAccepting(t, 0)
}

// pairOfEndsAccepting is pairOfEnds with a device that accepts at most deviceAccept
// bytes in one message (zero: MaxMessageSize), a stand-in for a smaller phone (item 35s).
func pairOfEndsAccepting(t *testing.T, deviceAccept int) (*Endpoint, *Endpoint, chan []byte, chan []byte) {
	t.Helper()
	var agent, device *Endpoint
	var mu sync.Mutex
	pending := map[Role][]string{}
	toAgent, toDevice := make(chan []byte, 64), make(chan []byte, 64)
	deliver := func(to Role, raw string) {
		mu.Lock()
		target := agent
		if to == Device {
			target = device
		}
		if target == nil {
			pending[to] = append(pending[to], raw)
			mu.Unlock()
			return
		}
		mu.Unlock()
		if raw != "" {
			_ = target.AddRemote(raw)
		}
	}
	var err error
	agentEnd, err := NewEndpoint(Agent, Options{Loopback: true, Candidate: func(raw string) { deliver(Device, raw) }, Receive: func(data []byte) { toAgent <- append([]byte(nil), data...) }})
	if err != nil {
		t.Fatal(err)
	}
	deviceEnd, err := NewEndpoint(Device, Options{Loopback: true, AcceptMax: deviceAccept, Candidate: func(raw string) { deliver(Agent, raw) }, Receive: func(data []byte) { toDevice <- append([]byte(nil), data...) }})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	agent, device = agentEnd, deviceEnd
	queued := pending
	pending = map[Role][]string{}
	mu.Unlock()
	for role, list := range queued {
		for _, raw := range list {
			deliver(role, raw)
		}
	}
	t.Cleanup(func() { _ = agent.Close(); _ = device.Close() })
	return agent, device, toAgent, toDevice
}

// Item 34d: two ends open a WebRTC data channel from their exchanged ICE
// credentials, fingerprints and trickled candidates, and carry messages both
// ways in order; the keepalive keeps the route heard.
func TestTwoEndsOpenARouteAndCarryMessages(t *testing.T) {
	agent, device, toAgent, toDevice := pairOfEnds(t)
	agentLocal, err := agent.Local()
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, err := device.Local()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(agentLocal.DTLSFingerprint, "sha-256 ") || agentLocal.ICEUfrag == "" {
		t.Fatalf("local=%+v", agentLocal)
	}
	ctx, cancel := context.WithTimeout(context.Background(), SetupBudget)
	defer cancel()
	errs := make(chan error, 2)
	go func() { errs <- agent.Start(ctx, deviceLocal) }()
	go func() { errs <- device.Start(ctx, agentLocal) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("the route did not open within the setup budget: %v", err)
		}
	}
	for _, end := range []*Endpoint{agent, device} {
		pair, err := end.ice.GetSelectedCandidatePair()
		if err != nil || pair == nil || pair.Local.Address == "" || pair.Remote.Address == "" {
			t.Fatal("selected pair missing")
		}
	}
	for index := range 20 {
		if err := agent.Send([]byte{byte(index)}); err != nil {
			t.Fatal(err)
		}
	}
	for index := range 20 {
		select {
		case got := <-toDevice:
			if len(got) != 1 || got[0] != byte(index) {
				t.Fatalf("message %d arrived as %v", index, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d did not arrive", index)
		}
	}
	if err := device.Send([]byte("back")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-toAgent:
		if string(got) != "back" {
			t.Fatalf("got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device's message did not arrive")
	}
	if err := device.Keepalive(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if silent := agent.Silent(time.Now()); silent > time.Second {
		t.Fatalf("the agent heard nothing for %s after a keepalive", silent)
	}
	select {
	case got := <-toAgent:
		t.Fatalf("a keepalive reached the session channel: %v", got)
	default:
	}
	if counts := agent.Counts(); counts["host"] == 0 {
		t.Fatalf("no host candidate was counted: %v", counts)
	}
	_ = agent.Close()
	if err := agent.Send([]byte("after")); err == nil {
		t.Fatal("a closed route still sent")
	}
}

// Item 34d § 4.4: an end aborts DTLS when the peer's certificate is not the one
// its signed description named.
func TestARouteWithAnotherFingerprintDoesNotOpen(t *testing.T) {
	agent, device, _, _ := pairOfEnds(t)
	agentLocal, _ := agent.Local()
	deviceLocal, _ := device.Local()
	forged := deviceLocal
	forged.DTLSFingerprint = "sha-256 " + strings.Repeat("AB:", 31) + "AB"
	ctx, cancel := context.WithTimeout(context.Background(), SetupBudget)
	defer cancel()
	errs := make(chan error, 2)
	go func() { errs <- agent.Start(ctx, forged) }()
	go func() { errs <- device.Start(ctx, agentLocal) }()
	if err := <-errs; err == nil {
		if err := <-errs; err == nil {
			t.Fatal("the route opened with a fingerprint the agent was not given")
		}
	}
}
