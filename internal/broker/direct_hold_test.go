package broker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Item 350 check 3: the contract's section 8 table, row "direct healthy, broker lost".

// gatedDial is the stand-in's dialer with a switch: while closed, every dial fails as
// an unreachable broker does.
func gatedDial(address string, open *atomic.Bool) Dialer {
	dial := Dial(address)
	return func(ctx context.Context) (Transport, error) {
		if !open.Load() {
			return nil, errors.New("dial tcp: connection refused")
		}
		return dial(ctx)
	}
}

func holdDirectFor(t *testing.T, hold time.Duration) {
	t.Helper()
	previous := routeBrokerHold.Load()
	routeBrokerHold.Store(int64(hold))
	t.Cleanup(func() { routeBrokerHold.Store(previous) })
}

func agentEndpointClosed(agent *Client) func() bool {
	agent.mu.Lock()
	route := agent.directNow.route
	agent.mu.Unlock()
	route.mu.Lock()
	endpoint := route.endpoint
	route.mu.Unlock()
	// a keepalive is harmless on a live route and fails on a closed one
	return func() bool { return endpoint.Keepalive() != nil }
}

// The broker connection is lost and the direct route is healthy: the route is kept,
// application traffic continues on it, the agent dials the broker again meanwhile,
// and when it is back the same session and route carry on.
func TestABrokerLossKeepsAHealthyDirectRoute350(t *testing.T) {
	holdDirectFor(t, 10*time.Second)
	b := newStandIn(t)
	b.deadline = time.Minute
	open := &atomic.Bool{}
	open.Store(true)
	replies := make(chan string, 8)
	agent, device := linkDirectVia(t, b, gatedDial(b.address, open), true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	roundTrip(t, device, replies, "before the loss")
	session := agent.Status().SessionID

	open.Store(false)
	b.cut("agent")
	time.Sleep(300 * time.Millisecond)
	roundTrip(t, device, replies, "while the broker is lost")
	if agent.Route() != "direct" || agent.Status().SessionID != session {
		t.Fatalf("the route or session changed while the broker was lost: route=%s %+v", agent.Route(), agent.Status())
	}

	open.Store(true)
	for deadline := time.Now().Add(15 * time.Second); b.count("agent 0x03", b.frames) < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent never dialled the broker again: %+v", agent.Status())
		}
	}
	time.Sleep(300 * time.Millisecond) // the PEER answering its PEER_QUERY
	roundTrip(t, device, replies, "after the broker came back")
	if agent.Route() != "direct" || agent.Status().SessionID != session || agent.Status().State != "phone connected" {
		t.Fatalf("after the broker came back: route=%s %+v", agent.Route(), agent.Status())
	}
	if offers := b.count("agent 0x50", b.frames); offers != 1 {
		t.Fatalf("offers=%d: the session was set up again", offers)
	}
}

// When the hold passes without the broker re-authenticating, the route ends.
func TestADirectRouteEndsWhenTheBrokerStaysAway350(t *testing.T) {
	const hold = 2 * time.Second
	holdDirectFor(t, hold)
	b := newStandIn(t)
	b.deadline = time.Minute
	open := &atomic.Bool{}
	open.Store(true)
	replies := make(chan string, 8)
	agent, device := linkDirectVia(t, b, gatedDial(b.address, open), true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	log := &eventLog{}
	agent.OnSessionEvent(log.add)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("PC log:\n%s", log.text())
		}
	})
	closed := agentEndpointClosed(agent)
	open.Store(false)
	lost := time.Now()
	b.cut("agent")
	time.Sleep(hold / 2)
	if closed() {
		t.Fatal("the route closed before the hold passed")
	}
	for !closed() {
		if time.Since(lost) > hold+2*time.Second {
			t.Fatalf("the route was still open %s after the broker went", time.Since(lost).Round(time.Millisecond))
		}
		time.Sleep(20 * time.Millisecond)
	}
	took := time.Since(lost)
	if took < hold {
		t.Fatalf("the route closed after %s, before the %s hold", took, hold)
	}
	t.Logf("the route closed %s after the broker went (hold %s)", took.Round(time.Millisecond), hold)
}

// A revocation that arrives once signaling is back closes the route at once.
func TestARevocationAfterTheBrokerReturnsClosesTheRoute350(t *testing.T) {
	holdDirectFor(t, 10*time.Second)
	b := newStandIn(t)
	b.deadline = time.Minute
	open := &atomic.Bool{}
	open.Store(true)
	replies := make(chan string, 8)
	agent, device := linkDirectVia(t, b, gatedDial(b.address, open), true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	closed := agentEndpointClosed(agent)
	b.cut("agent")
	for deadline := time.Now().Add(15 * time.Second); b.count("agent 0x03", b.frames) < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the agent never dialled the broker again")
		}
	}
	time.Sleep(300 * time.Millisecond)
	if closed() {
		t.Fatal("the route closed when the broker came back")
	}
	revoked := time.Now()
	b.sendTo("agent", FrameRevoked, revokePayload{PairingID: hexID(agent.pairing.PairingID), Reason: "user"})
	for !closed() {
		if time.Since(revoked) > time.Second {
			t.Fatal("the direct channel was still open a second after REVOKED")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("direct channel closed %s after REVOKED on the regained connection", time.Since(revoked).Round(time.Millisecond))
}
