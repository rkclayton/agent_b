package direct

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"testing"
	"time"
)

type testPair struct {
	agentPeer, devicePeer Peer
	relay                 Relay
}

func newTestPair(t *testing.T) testPair {
	t.Helper()
	random := func(n int) []byte {
		out := make([]byte, n)
		if _, err := rand.Read(out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	agentPublic, agentKey, _ := ed25519.GenerateKey(rand.Reader)
	devicePublic, deviceKey, _ := ed25519.GenerateKey(rand.Reader)
	pairing, agentID, deviceID := random(16), random(16), random(16)
	return testPair{
		agentPeer:  Peer{PairingID: pairing, LocalKeyID: agentID, PeerKeyID: deviceID, Identity: agentKey, PeerKey: devicePublic},
		devicePeer: Peer{PairingID: pairing, LocalKeyID: deviceID, PeerKeyID: agentID, Identity: deviceKey, PeerKey: agentPublic},
		relay:      Relay{ChannelBinding: random(32), SessionID: random(16)},
	}
}

// stubBroker forwards each frame to the other end, as § 4.2 does for an active
// pairing; drop silences one direction.
type stubBroker struct {
	mu          sync.Mutex
	agent       *Attempt
	device      *Attempt
	onOffer     func(Frame)
	dropToAgent bool
	toAgent     []func()
}

func (b *stubBroker) agentSend(frameType byte, frame Frame) error {
	go func() {
		b.mu.Lock()
		device, onOffer := b.device, b.onOffer
		b.mu.Unlock()
		if frameType == FrameOffer && onOffer != nil {
			onOffer(frame)
			return
		}
		if device != nil {
			device.Handle(frameType, frame)
		}
	}()
	return nil
}

func (b *stubBroker) deviceSend(frameType byte, frame Frame) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dropToAgent {
		return nil
	}
	deliver := func() { b.agent.Handle(frameType, frame) }
	if b.agent == nil {
		b.toAgent = append(b.toAgent, deliver)
		return nil
	}
	go deliver()
	return nil
}

func (b *stubBroker) setAgent(agent *Attempt) {
	b.mu.Lock()
	b.agent = agent
	queued := b.toAgent
	b.toAgent = nil
	b.mu.Unlock()
	for _, deliver := range queued {
		go deliver()
	}
}

// Item 34d checks 2 and 3: an offer, an answer and trickled candidates through
// the broker open a direct channel within the setup budget; both ends carry
// session messages on it.
func TestASignaledAttemptOpensTheRoute(t *testing.T) {
	pair := newTestPair(t)
	broker := &stubBroker{}
	toDevice, toAgent := make(chan []byte, 4), make(chan []byte, 4)
	deviceDone := make(chan *Endpoint, 1)
	broker.onOffer = func(offer Frame) {
		device, err := Answer(Config{Role: Device, Peer: pair.devicePeer, Relay: pair.relay, Send: broker.deviceSend, Loopback: true, Receive: func(b []byte) { toDevice <- b }}, offer)
		if err != nil {
			t.Error(err)
			deviceDone <- nil
			return
		}
		broker.mu.Lock()
		broker.device = device
		broker.mu.Unlock()
		endpoint, result := device.Wait(context.Background())
		if endpoint == nil {
			t.Errorf("device: %+v", result)
		}
		deviceDone <- endpoint
	}
	agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Send: broker.agentSend, Loopback: true, Receive: func(b []byte) { toAgent <- b }})
	if err != nil {
		t.Fatal(err)
	}
	broker.setAgent(agent)
	endpoint, result := agent.Wait(context.Background())
	if endpoint == nil || result.Stage != StageSession || result.Took > SetupBudget {
		t.Fatalf("agent: %+v", result)
	}
	device := <-deviceDone
	if device == nil {
		t.FailNow()
	}
	defer endpoint.Close()
	defer device.Close()
	if err := endpoint.Send([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-toDevice:
		if string(got) != "hello" {
			t.Fatalf("got %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived on the route")
	}
	if pinned := agent.Pinned(); pinned.Stage != StagePinned || pinned.Class != ClassNone {
		t.Fatalf("pinned=%+v", pinned)
	}
}

func TestOfferRegistersBeforeSending(t *testing.T) {
	pair := newTestPair(t)
	var registered *Attempt
	attempt, err := Offer(Config{
		Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Loopback: true,
		Ready: func(a *Attempt) { registered = a },
		Send: func(kind byte, frame Frame) error {
			if kind == FrameOffer && (registered == nil || registered.ID() != frame.AttemptID) {
				t.Error("the reader could receive a response before the outgoing attempt was registered")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := attempt.endpoint.Close(); err != nil {
		t.Fatal(err)
	}
}

// Item 34d check 2: an answer signed by another key, an incompatible version and
// a peer that never answers each end the attempt with their class.
func TestAttemptsEndWithTheirClass(t *testing.T) {
	t.Run("device timed out before an offer was answered", func(t *testing.T) {
		attempt := &Attempt{
			config:  Config{Role: Device, Send: func(byte, Frame) error { return nil }},
			started: time.Now().Add(-SetupBudget),
			stage:   StageOffered,
			remote:  make(chan Local),
			done:    make(chan struct{}),
		}
		if endpoint, result := attempt.Wait(t.Context()); endpoint != nil || result.Class != ClassPeerTimeout {
			t.Fatalf("result=%+v", result)
		}
	})
	t.Run("forged answer", func(t *testing.T) {
		pair := newTestPair(t)
		_, impostor, _ := ed25519.GenerateKey(rand.Reader)
		forged := pair.devicePeer
		forged.Identity = impostor
		broker := &stubBroker{}
		broker.onOffer = func(offer Frame) {
			device, err := Answer(Config{Role: Device, Peer: forged, Relay: pair.relay, Send: broker.deviceSend, Loopback: true}, offer)
			if err == nil {
				broker.mu.Lock()
				broker.device = device
				broker.mu.Unlock()
			}
		}
		agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Send: broker.agentSend, Loopback: true})
		if err != nil {
			t.Fatal(err)
		}
		broker.setAgent(agent)
		if endpoint, result := agent.Wait(context.Background()); endpoint != nil || result.Class != ClassProof {
			t.Fatalf("result=%+v", result)
		}
	})
	t.Run("offer under another relay session", func(t *testing.T) {
		pair := newTestPair(t)
		broker := &stubBroker{}
		results := make(chan Result, 1)
		other := pair.relay
		other.SessionID = make([]byte, 16)
		broker.onOffer = func(offer Frame) {
			device, err := Answer(Config{Role: Device, Peer: pair.devicePeer, Relay: other, Send: broker.deviceSend, Loopback: true}, offer)
			if err != nil {
				results <- Result{Class: "error"}
				return
			}
			_, result := device.Wait(context.Background())
			results <- result
		}
		agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Send: broker.agentSend, Loopback: true})
		if err != nil {
			t.Fatal(err)
		}
		broker.setAgent(agent)
		if result := <-results; result.Class != ClassProof {
			t.Fatalf("device result=%+v", result)
		}
		agent.Wait(context.Background())
	})
	t.Run("no answer", func(t *testing.T) {
		pair := newTestPair(t)
		broker := &stubBroker{onOffer: func(Frame) {}}
		agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Send: broker.agentSend, Loopback: true})
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		endpoint, result := agent.Wait(context.Background())
		if endpoint != nil || result.Class != ClassPeerTimeout || time.Since(started) > SetupBudget+time.Second {
			t.Fatalf("result=%+v after %s", result, time.Since(started))
		}
	})
	t.Run("refused by the broker", func(t *testing.T) {
		for _, item := range []struct {
			refusal       Refused
			class, reason string
			skew          int64
		}{
			{Refused{Reason: "peer_absent"}, ClassSignalingLost, "peer_absent", 0},
			{Refused{Reason: "direct_stale", Clock: "agrees", ClockSkewS: -45}, ClassPeerTimeout, "direct_stale", -45},
			{Refused{Reason: "direct_stale", Clock: "ahead", ClockSkewS: 100000}, ClassPeerTimeout, "direct_stale", 86400},
			{Refused{Reason: "direct_stale", Clock: "not_milliseconds", ClockSkewS: -100000}, ClassSignalingLost, "direct_stale", 0},
			{Refused{Reason: "unexpected value"}, ClassSignalingLost, ClassUnknown, 0},
		} {
			pair := newTestPair(t)
			broker := &stubBroker{onOffer: func(Frame) {}}
			agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, Send: broker.agentSend, Loopback: true})
			if err != nil {
				t.Fatal(err)
			}
			item.refusal.AttemptID = agent.ID()
			agent.Refused(item.refusal)
			if endpoint, result := agent.Wait(t.Context()); endpoint != nil || result.Stage != StageOffered ||
				result.Class != item.class || result.RefusalReason != item.reason || result.ClockSkewS != item.skew {
				t.Fatalf("refusal=%+v result=%+v", item.refusal, result)
			}
		}
	})
}
