package broker

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Item 2wq: what a real phone sends, against the stand-in broker with the real broker's
// refusal and delivery rules.

func randomHex(t *testing.T) string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hexID(raw)
}

func TestHeldLinkSilenceAndBrokerPings2yt(t *testing.T) {
	for _, role := range []string{"agent", "device", "pinging"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			b := newStandIn(t)
			b.deadline = time.Hour
			var deviceReady time.Time
			a, d := linkThrough(t, b, echo, func([]byte) {}, func(*DeviceClient) { deviceReady = time.Now() })
			t.Cleanup(func() {
				a.mu.Lock()
				tr := a.transport
				a.mu.Unlock()
				if tr != nil {
					_ = tr.Close(1000, "test complete")
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				ticker := time.NewTicker(30 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						for _, target := range []string{"agent", "device"} {
							if role == "pinging" || target != role {
								b.sendTo(target, FramePing, map[string]string{"token": "fixture"})
							}
						}
					}
				}
			}()
			start := time.Now()
			if role == "device" {
				// The device starts its silence timer when its session callback returns.
				start = deviceReady
			}
			for {
				d.mu.Lock()
				connected := d.link != nil
				d.mu.Unlock()
				dropped := a.Status().Reconnects > 0
				elapsed := time.Since(start)
				if role == "pinging" {
					if dropped || !connected {
						t.Fatalf("pinging link dropped at %s", elapsed)
					}
					if elapsed >= 5*time.Minute {
						t.Logf("both roles held for %s with broker PING and no reconnect", elapsed)
						break
					}
				} else if (role == "agent" && dropped) || (role == "device" && !connected) {
					t.Logf("%s left holding after %s", role, elapsed)
					if elapsed < 90*time.Second || elapsed > 100*time.Second {
						t.Fatalf("%s silence duration %s outside 90–100s", role, elapsed)
					}
					if role == "agent" {
						for until := time.Now().Add(3 * time.Second); b.count("agent 0x02", b.sent) < 2; time.Sleep(10 * time.Millisecond) {
							if time.Now().After(until) {
								t.Fatal("agent did not redial after existing backoff")
							}
						}
					} else if err := d.Connect(ctx, Dial(b.address), func([]byte) {}, func(string) {}); err != nil {
						t.Fatalf("device caller cannot redial: %v", err)
					}
					break
				}
				if elapsed > 610*time.Second {
					t.Fatalf("%s still holding after %s", role, elapsed)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if b.count(fmt.Sprintf("agent 0x%02x", FramePing), b.frames)+b.count(fmt.Sprintf("device 0x%02x", FramePing), b.frames) != 0 {
				t.Fatal("client sent PING")
			}
		})
	}
}

func (b *standInBroker) pairingStarted() *standInPair {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pairing["agent"]
}

func (b *standInBroker) pairingHex() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pairingID
}

// A PEER and an ACK from the previous session arrive between SESSION_INIT and
// SESSION_RESPONSE, as O3 saw when the phone reconnected with ACKs in flight.
func TestAPeerAndAStaleAckDuringTheHandshakeDoNotDropIt2wq(t *testing.T) {
	b := newStandIn(t)
	var once sync.Once
	b.inject = func(role string, frame Frame) {
		if role == "device" && frame.Type == FrameSessionResp {
			once.Do(func() {
				b.sendTo("agent", FramePeer, peerPayload{PairingID: b.pairingHex(), Connected: true})
				b.sendTo("agent", FrameAck, IDOnlyFrame{PairingID: b.pairingHex(), SessionID: randomHex(t), MessageID: randomHex(t)})
			})
		}
	}
	replies := make(chan string, 1)
	agent, device := linkThrough(t, b, echo, func(plaintext []byte) { replies <- string(plaintext) })
	if err := device.Send(context.Background(), []byte("after the handshake")); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replies:
		if reply != "echo: after the handshake" {
			t.Fatalf("reply %q", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no reply; agent %+v", agent.Status())
	}
	if status := agent.Status(); status.Reconnects != 0 {
		t.Fatalf("the handshake dropped: %+v", status)
	}
}

// The broker asks each end to RESEND a message it no longer holds. Each declines once with
// RESEND_DECLINED; the broker drops the intent and tells the other end DELIVERY_EXPIRED,
// so no RESEND comes again and nothing reconnects (item 2wr).
func TestAnUnknownResendIsDeclinedOnce2wr(t *testing.T) {
	b := newStandIn(t)
	b.expiry, b.deadline = 30*time.Second, 10*time.Second // the real broker: 5 min, 90 s
	agent, _ := linkThrough(t, b, echo, func([]byte) {})
	// The client can observe readiness before the stand-in finishes processing
	// SESSION_READY. Wait for that handler's intent scan before planting the
	// explicit RESEND, otherwise the fixture sends the same request twice.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		b.mu.Lock()
		ready := b.sessionUp
		b.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stand-in did not finish session readiness")
		}
	}
	for _, role := range []string{"agent", "device"} {
		id := randomHex(t)
		b.mu.Lock()
		b.intents[id] = &standInIntent{sender: role, queued: true, at: time.Now()}
		b.mu.Unlock()
		b.sendTo(role, FrameResend, IDOnlyFrame{PairingID: b.pairingHex(), MessageID: id})
		for deadline := time.Now().Add(5 * time.Second); b.count(role+" 0x28", b.frames) == 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: no RESEND_DECLINED; frames %v", role, b.frames)
			}
		}
		b.mu.Lock()
		_, held := b.intents[id]
		b.mu.Unlock()
		if held {
			t.Fatalf("%s: the stand-in kept the declined intent", role)
		}
	}
	time.Sleep(2 * time.Second)
	t.Logf("RESEND_DECLINED agent %d, device %d; DELIVERY_EXPIRED to device %d, to agent %d; ERROR from agent %d, from device %d; reconnects %d",
		b.count("agent 0x28", b.frames), b.count("device 0x28", b.frames), b.count("device 0x27", b.sent), b.count("agent 0x27", b.sent),
		b.count("agent 0x7f", b.frames), b.count("device 0x7f", b.frames), agent.Status().Reconnects)
	if b.count("agent 0x28", b.frames) != 1 || b.count("device 0x28", b.frames) != 1 || b.count("device 0x27", b.sent) != 1 || b.count("agent 0x27", b.sent) != 1 ||
		b.count("agent 0x7f", b.frames)+b.count("device 0x7f", b.frames) != 0 || agent.Status().Reconnects != 0 {
		t.Fatal("not one decline each, one expiry each, no ERROR and no reconnect")
	}
}

// O4 card 1: the phone's link drops after the device's "session" event and before the
// agent has SESSION_READY. The agent abandons the handshake at handshakeLimit, reconnects
// after the first backoff step, and the phone's redial reaches a session (item 2wr).
func TestADropBeforeSessionReadyIsAbandonedAndRedialed2wr(t *testing.T) {
	b := newStandIn(t)
	b.deadline = time.Minute // the real broker pings an idle link; this one must not cut it
	b.lose = map[string]bool{"device 0x1b": true}
	replies := make(chan string, 1)
	received := func(plaintext []byte) { replies <- string(plaintext) }
	agent, device := linkThrough(t, b, echo, received)
	for deadline := time.Now().Add(5 * time.Second); b.count("device 0x1b", b.frames) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in never took the device's SESSION_READY")
		}
	}
	b.cut("device")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		closed := strings.HasPrefix(b.events[len(b.events)-1], "closed")
		b.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the device never saw its link end")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	redialed := time.Now()
	if err := device.Connect(ctx, Dial(b.address), received, b.deviceEvent); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting 30 s after the redial: %+v", agent.Status())
		}
	}
	if err := device.Send(ctx, []byte("after the drop")); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replies:
		if reply != "echo: after the drop" {
			t.Fatalf("reply %q", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no reply; agent %+v", agent.Status())
	}
	t.Logf("session again %s after the redial; reconnects %d", time.Since(redialed).Round(time.Millisecond), agent.Status().Reconnects)
}

// The broker's nonfatal queue_full, where the real broker gives it: the recipient has no
// session and 64 intents are held. The phone's link then drops and comes back; the
// refused message, which has no intent, is sent again under the new session, same
// message id, and arrives (item 2wr).
func TestQueueFullSendsTheSameMessageAgain2wr(t *testing.T) {
	b := newStandIn(t)
	replies := make(chan string, 1)
	received := func(plaintext []byte) {
		if string(plaintext) == "refused once" {
			replies <- string(plaintext)
		}
	}
	agent, device := linkThrough(t, b, echo, received)
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no session: %+v", agent.Status())
		}
	}
	var mu sync.Mutex
	var sent []CiphertextFrame
	b.mu.Lock()
	b.inject = func(role string, frame Frame) {
		if role == "agent" && frame.Type == FrameCiphertext {
			var ciphertext CiphertextFrame
			_ = DecodeInto(frame.Payload, &ciphertext)
			mu.Lock()
			sent = append(sent, ciphertext)
			mu.Unlock()
		}
	}
	b.sessionUp = false // the phone's session is going; its link has not closed yet
	for range 64 {
		b.intents[randomHex(t)] = &standInIntent{sender: "device", queued: true, at: time.Now()}
	}
	b.mu.Unlock()
	if err := agent.Deliver([]byte("refused once")); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); b.count("agent 0x7f", b.sent) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in never refused with queue_full")
		}
	}
	b.cut("device")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		closed := strings.HasPrefix(b.events[len(b.events)-1], "closed")
		b.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the device never saw its link end")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := device.Connect(ctx, Dial(b.address), received, b.deviceEvent); err != nil {
		t.Fatal(err)
	}
	select {
	case <-replies:
	case <-time.After(10 * time.Second):
		t.Fatalf("never delivered; agent %+v", agent.Status())
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("CIPHERTEXT for it %d: refused %s session %s counter %d; again %s session %s counter %d; queue_full %d, ERROR from agent %d",
		len(sent), sent[0].MessageID[:8], sent[0].SessionID[:8], sent[0].Counter, sent[len(sent)-1].MessageID[:8], sent[len(sent)-1].SessionID[:8], sent[len(sent)-1].Counter,
		b.count("agent 0x7f", b.sent), b.count("agent 0x7f", b.frames))
	if len(sent) != 2 || sent[1].MessageID != sent[0].MessageID || sent[1].SessionID == sent[0].SessionID || b.count("agent 0x7f", b.frames) != 0 {
		t.Fatal("not the same message id once more under the new session")
	}
}

// A refusal the broker makes fatal, every time the agent arrives: the reconnects back off
// 1 s doubling to 60 s instead of once a second.
func TestAFatalRefusalBacksOffToSixtySeconds2wq(t *testing.T) {
	b := newStandIn(t)
	b.inject = func(role string, frame Frame) {
		if role == "agent" && frame.Type == FramePeerQuery {
			b.sendTo("agent", FrameError, ErrorPayload{Code: "malformed", Detail: "unexpected_frame", Fatal: true})
		}
	}
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()}, Dial(b.address), echo)
	steps := make(chan time.Duration, 16)
	agent.wait = func(step time.Duration) <-chan time.Time {
		steps <- step
		fired := make(chan time.Time, 1)
		fired <- time.Now()
		return fired
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = agent.Run(ctx) }()
	var got []time.Duration
	for len(got) < 8 {
		select {
		case step := <-steps:
			got = append(got, step)
		case <-time.After(10 * time.Second):
			t.Fatalf("steps so far %v", got)
		}
	}
	cancel()
	t.Logf("backoff steps: %v", got)
	if fmt.Sprint(got) != "[1s 2s 4s 8s 16s 32s 1m0s 1m0s]" {
		t.Fatalf("backoff steps %v", got)
	}
}

// CHECK 4, the O3 shape: the PC sends 3,000 units while the phone's link is cut and
// restored. Every unit arrives (or expires), the broker never refuses one as queue_full,
// and no client sends an ERROR frame.
func TestThreeThousandUnitsSurviveACutLink2wq(t *testing.T) {
	b := newStandIn(t)
	b.expiry = 20 * time.Second
	var mu sync.Mutex
	got := map[string]bool{}
	received := func(plaintext []byte) { mu.Lock(); got[string(plaintext)] = true; mu.Unlock() }
	agent, device := linkThrough(t, b, echo, received)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cut := make(chan struct{})
	go func() {
		for index := 0; index < 3000 && ctx.Err() == nil; index++ {
			if index == 1000 {
				close(cut)
			}
			// The application's part, not the client's: a unit is offered again once
			// a session is up, as the desktop resends by cursor after a reconnect.
			for ctx.Err() == nil {
				for agent.Status().State != "phone connected" && ctx.Err() == nil {
					time.Sleep(5 * time.Millisecond)
				}
				if agent.Deliver([]byte(fmt.Sprintf("unit %d", index))) == nil {
					break
				}
			}
		}
	}()
	<-cut
	b.cut("device")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		closed := len(b.events) > 0 && strings.HasPrefix(b.events[len(b.events)-1], "closed")
		b.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the device never saw its link end")
		}
	}
	time.Sleep(time.Second)
	if err := device.Connect(ctx, Dial(b.address), received, b.deviceEvent); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		mu.Lock()
		count := len(got)
		mu.Unlock()
		if count == 3000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of 3000 units arrived; queue_full %d, expired %d, agent %+v", count, b.count("agent 0x7f", b.sent), b.count("agent 0x27", b.sent), agent.Status())
		}
	}
	t.Logf("3000 units in %s after the restore; QUEUED %d, RESEND %d, expired %d, queue_full %d, ERROR from agent %d, from device %d",
		time.Since(started).Round(time.Millisecond), b.count("agent 0x22", b.sent), b.count("agent 0x26", b.sent), b.count("agent 0x27", b.sent),
		b.count("agent 0x7f", b.sent), b.count("agent 0x7f", b.frames), b.count("device 0x7f", b.frames))
	if b.count("agent 0x7f", b.sent) != 0 || b.count("agent 0x7f", b.frames) != 0 || b.count("device 0x7f", b.frames) != 0 {
		t.Fatal("an ERROR frame crossed the wire")
	}
}

// (c) The device client pairs in two steps: BeginPair returns the fingerprint the person
// compares, and only ConfirmPair commits; a scanned key that is not the PC's is refused.
func TestTheDeviceClientPairsInTwoSteps2wq(t *testing.T) {
	pairWith := func(t *testing.T, scanned func(agent Identity) []byte) (*DeviceClient, Identity, Identity, chan PairingOffer, chan Pairing, string, error) {
		b := newStandIn(t)
		tickets := newStandInTickets(t)
		agentID, deviceID := newIdentity(t), newIdentity(t)
		code, _, err := NewPairingCode()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		offers, paired := make(chan PairingOffer, 1), make(chan Pairing, 1)
		go func() {
			link, err := Dial(b.address)(ctx)
			if err != nil {
				return
			}
			receive := func() (Frame, error) {
				raw, err := link.Receive(ctx)
				if err != nil {
					return Frame{}, err
				}
				return Decode(raw)
			}
			if pairing, err := BeginPairing(link, agentID, code, receive, func(offer PairingOffer) bool {
				offers <- offer
				_, _ = AskPairTicket(ctx, tickets.Base, agentID, "agent", offer.DeviceKeyID)
				return true
			}); err == nil {
				paired <- pairing
			}
		}()
		for deadline := time.Now().Add(5 * time.Second); b.pairingStarted() == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the agent never began pairing")
			}
		}
		device := NewDeviceClient(deviceID, Pairing{})
		device.SetPairTickets(tickets.PairTickets) // item 3da
		if err := device.SetClient("android/1.2.3"); err != nil {
			t.Fatal(err)
		}
		fingerprint, err := device.BeginPair(ctx, Dial(b.address), code, scanned(agentID))
		return device, agentID, deviceID, offers, paired, fingerprint, err
	}
	t.Run("confirmed", func(t *testing.T) {
		device, agentID, deviceID, offers, paired, fingerprint, err := pairWith(t, func(agent Identity) []byte { return agent.SigningPublic() })
		if err != nil {
			t.Fatal(err)
		}
		offer := <-offers
		if fingerprint != offer.Fingerprint || len(device.Pairing().PairingID) != 0 {
			t.Fatalf("fingerprint %q vs the PC's %q; paired before confirming: %x", fingerprint, offer.Fingerprint, device.Pairing().PairingID)
		}
		if err := device.ConfirmPair(context.Background()); err != nil {
			t.Fatal(err)
		}
		agentSide := <-paired
		transport := newScriptedBroker(t, agentID, deviceID, agentSide)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := device.authenticate(ctx, transport); done <- err }()
		frame := transport.next(t)
		var hello helloPayload
		if frame.Type != FrameHello || DecodeInto(frame.Payload, &hello) != nil || hello.Client != "android/1.2.3" {
			t.Fatal("freshly paired HELLO lost client identity")
		}
		cancel()
		<-done
		if hexID(device.Pairing().DeviceKeyID) != hexID(agentID.KeyID()) || hexID(agentSide.DeviceKeyID) != hexID(deviceID.KeyID()) || hexID(device.Pairing().PairingID) != hexID(agentSide.PairingID) {
			t.Fatalf("device %+v, agent %+v", device.Pairing(), agentSide)
		}
		t.Logf("fingerprint shown between the steps: %s", fingerprint)
	})
	t.Run("a scanned key that is not the PC's", func(t *testing.T) {
		_, _, _, _, _, _, err := pairWith(t, func(Identity) []byte { return newIdentity(t).SigningPublic() })
		if err == nil || !strings.Contains(err.Error(), "scanned") {
			t.Fatalf("err %v", err)
		}
		t.Logf("refused: %v", err)
	})
}

// (c) Presence: the device asks after READY and is told when the PC comes and goes.
func TestTheDeviceClientFollowsThePC2wq(t *testing.T) {
	b, _, _ := linkThroughStandIn(t, echo, func([]byte) {})
	waitEvent := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			b.mu.Lock()
			events := strings.Join(b.events, "; ")
			b.mu.Unlock()
			if strings.Contains(events, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no %q in: %s", want, events)
			}
		}
	}
	waitEvent("peer connected")
	b.mu.Lock()
	b.events = nil
	b.mu.Unlock()
	b.cut("agent")
	waitEvent("peer gone")
	waitEvent("peer connected")
}

// (c) A message the broker never answers frees its slot at the broker's own expiry; one
// the broker reports expired frees it at once.
func TestTheDeviceClientExpiresWhatTheBrokerNeverAnswers2wq(t *testing.T) {
	b, _, device := linkThroughStandIn(t, echo, func([]byte) {})
	var ids []string
	b.mu.Lock()
	b.swallow = "device"
	b.inject = func(role string, frame Frame) {
		if role == "device" && frame.Type == FrameCiphertext {
			var ciphertext CiphertextFrame
			_ = DecodeInto(frame.Payload, &ciphertext)
			b.mu.Lock()
			ids = append(ids, ciphertext.MessageID)
			b.mu.Unlock()
		}
	}
	b.mu.Unlock()
	for range 3 {
		if err := device.Send(context.Background(), []byte("never answered")); err != nil {
			t.Fatal(err)
		}
	}
	waitCounters(t, device, Counters{Sent: 3, Unacknowledged: 3}, 5*time.Second)
	var first string
	for deadline := time.Now().Add(5 * time.Second); first == ""; time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		if len(ids) == 3 {
			first = ids[0]
		}
		b.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the broker never saw the three messages")
		}
	}
	b.sendTo("device", FrameExpired, IDOnlyFrame{PairingID: b.pairingHex(), MessageID: first})
	waitCounters(t, device, Counters{Sent: 3, Unacknowledged: 2}, 5*time.Second)
	device.mu.Lock()
	device.now = func() time.Time { return time.Now().Add(deliveryLifetime + time.Second) }
	device.mu.Unlock()
	b.sendTo("device", FramePing, map[string]string{"token": "expiry"})
	waitCounters(t, device, Counters{Sent: 3, Unacknowledged: 0}, 5*time.Second)
}

// Item 2wv (b): a message the device sealed in a session that died unacknowledged is
// sealed again, same id, under the next session, and answered once.
func TestADeviceMessageFromADeadSessionIsSentInTheNext2wv(t *testing.T) {
	for run := 0; run < 8; run++ {
		replies := make(chan string, 4)
		b, _, device := linkThroughStandIn(t, echo, func(plaintext []byte) { replies <- string(plaintext) })
		var ids []string
		b.mu.Lock()
		b.swallow = "device"
		b.inject = func(role string, frame Frame) {
			if role == "device" && frame.Type == FrameCiphertext {
				var ciphertext CiphertextFrame
				_ = DecodeInto(frame.Payload, &ciphertext)
				b.mu.Lock()
				ids = append(ids, ciphertext.MessageID)
				b.mu.Unlock()
			}
		}
		b.mu.Unlock()
		if err := device.Send(context.Background(), []byte("sealed in a dead session")); err != nil {
			t.Fatal(err)
		}
		waitCounters(t, device, Counters{Sent: 1, Unacknowledged: 1}, 5*time.Second)
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			b.mu.Lock()
			seen := len(ids)
			b.mu.Unlock()
			if seen == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("run %d: the broker never saw the message", run)
			}
		}
		b.mu.Lock()
		b.swallow = ""
		b.mu.Unlock()
		b.cut("device")
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			device.mu.Lock()
			gone := device.link == nil
			device.mu.Unlock()
			if gone {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("run %d: the device link did not end", run)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := device.Connect(ctx, Dial(b.address), func(plaintext []byte) { replies <- string(plaintext) }, b.deviceEvent); err != nil {
			t.Fatal(err)
		}
		select {
		case reply := <-replies:
			if reply != "echo: sealed in a dead session" {
				t.Fatalf("run %d: reply %q", run, reply)
			}
		case <-time.After(5 * time.Second):
			b.mu.Lock()
			lines := append([]string(nil), b.events...)
			b.mu.Unlock()
			t.Fatalf("run %d: never answered; device counters %+v; events %v", run, device.Counters(), lines)
		}
		select {
		case reply := <-replies:
			t.Fatalf("run %d: answered twice: %q", run, reply)
		case <-time.After(300 * time.Millisecond):
		}
		b.mu.Lock()
		sent := append([]string(nil), ids...)
		b.mu.Unlock()
		if len(sent) != 2 || sent[0] != sent[1] {
			t.Fatalf("run %d: the device sent ids %v", run, sent)
		}
		cancel()
	}
}

// Item 2ww: a device registers its own push token, with its provider.
func TestADeviceRegistersItsOwnPushToken2ww(t *testing.T) {
	b, _, device := linkThroughStandIn(t, echo, func([]byte) {})
	registers := func(want int) []string {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			b.mu.Lock()
			got := append([]string(nil), b.registers...)
			b.mu.Unlock()
			if len(got) >= want || time.Now().After(deadline) {
				return got
			}
		}
	}
	pairing := `"pairing_id":"` + b.pairingHex() + `"`
	if err := device.RegisterPush("fcm", "token-1:abc_DEF"); err != nil {
		t.Fatal(err)
	}
	// Golden bytes captured from 18a0e6a before FID support. Existing token forms
	// must remain byte-for-byte stable.
	if got := registers(1); len(got) != 1 || got[0] != `device {`+pairing+`,"device_token":"token-1:abc_DEF","provider":"fcm"}` {
		t.Fatalf("fcm registration sent %q", got)
	}
	apns := strings.Repeat("ab", 32)
	if err := device.RegisterPush("apns", apns); err != nil {
		t.Fatal(err)
	}
	if got := registers(2); len(got) != 2 || got[1] != `device {`+pairing+`,"device_token":"`+apns+`"}` {
		t.Fatalf("apns registration sent %q", got)
	}
	if err := device.RegisterPushFID("fid-1:abc_DEF"); err != nil {
		t.Fatal(err)
	}
	if got := registers(3); len(got) != 3 || got[2] != `device {`+pairing+`,"provider":"fcm","fid":"fid-1:abc_DEF"}` {
		t.Fatalf("fid registration sent %q", got)
	}
	for _, bad := range []string{"has space", "", strings.Repeat("a", 513)} {
		if err := device.RegisterPushFID(bad); err == nil || !strings.Contains(err.Error(), "Firebase Installation ID") {
			t.Fatalf("RegisterPushFID(%q) error = %v", bad, err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	b.mu.Lock()
	gotAfterInvalidFID := append([]string(nil), b.registers...)
	b.mu.Unlock()
	if got := gotAfterInvalidFID; len(got) != 3 {
		t.Fatalf("an invalid FID registration was sent: %q", got)
	}
	for _, bad := range [][2]string{{"fcm", "has space"}, {"fcm", ""}, {"fcm", strings.Repeat("a", 513)}, {"apns", "abc"}, {"other", "token"}} {
		if err := device.RegisterPush(bad[0], bad[1]); err == nil {
			t.Fatalf("RegisterPush(%q, %q) was not refused", bad[0], bad[1])
		}
	}
	b.mu.Lock()
	b.refusePush = true
	b.events = nil
	b.mu.Unlock()
	if err := device.RegisterPush("fcm", "refused-token"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.mu.Lock()
		lines := append([]string(nil), b.events...)
		b.mu.Unlock()
		if slices.Contains(lines, "error malformed provider") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the refusal was not reported: %v", lines)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if got := registers(4); len(got) != 4 {
		t.Fatalf("a refused registration was sent %d times", len(got)-3)
	}
}

// Item 2wx (c): the stand-in refuses an agent's PUSH_REGISTER, as the real broker
// does: the registration is recorded and the agent's connection ends.
func TestTheStandInRefusesAnAgentsPushRegistration2wx(t *testing.T) {
	b := newStandIn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	transport, err := Dial(b.address)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close(1000, "done")
	send := func(kind byte, payload any) {
		t.Helper()
		frame, err := Encode(kind, payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := transport.Send(frame); err != nil {
			t.Fatal(err)
		}
	}
	send(FrameHello, helloPayload{Role: "agent", ConnectionID: "agent-connection"})
	send(FrameAuth, authPayload{ConnectionID: "agent-connection", Signature: "AAAA"})
	agent := NewClient(newIdentity(t), Pairing{PairingID: make([]byte, 16)}, nil, nil)
	if err := agent.RegisterPush(transport, strings.Repeat("ab", 32)); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := transport.Receive(ctx); err != nil {
			break
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.registers) != 1 || !strings.HasPrefix(b.registers[0], "agent ") || !slices.Contains(b.closes, "closed role=agent reason=invalid push registration") {
		t.Fatalf("registers %q closes %q", b.registers, b.closes)
	}
}

func TestNonfatalRateLimitResendsIdenticalFrame(t *testing.T) {
	b := newStandIn(t)
	type observation struct {
		at   time.Time
		data []byte
	}
	arrived := make(chan observation, 2)
	agent, device := linkThrough(t, b, echo, func(data []byte) {
		select {
		case arrived <- observation{time.Now(), data}:
		default:
		}
	})
	const phaseLimit = 4 * time.Second
	deadline := time.Now().Add(5 * time.Second)
	for agent.Status().State != "phone connected" {
		if time.Now().After(deadline) {
			t.Fatal("session did not open")
		}
		time.Sleep(time.Millisecond)
	}
	// The stand-in uses a three-second idle deadline. Keep both peers alive
	// while the maximum-size frame is refused and sent again.
	keepalives, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		stop()
		<-done
	})
	go func() {
		defer close(done)
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-keepalives.Done():
				return
			case <-tick.C:
				b.sendTo("device", FramePing, map[string]string{"token": "transfer"})
				b.sendTo("agent", FramePing, map[string]string{"token": "transfer"})
			}
		}
	}()
	frames := make(chan observation, 3)
	observe := func(phase string, channel <-chan observation) observation {
		t.Helper()
		select {
		case event := <-channel:
			return event
		case <-time.After(phaseLimit):
			t.Fatalf("%s did not finish within %s", phase, phaseLimit)
			return observation{}
		}
	}
	ciphertextKey := fmt.Sprintf("agent 0x%02x", FrameCiphertext)
	b.mu.Lock()
	b.lose = map[string]bool{ciphertextKey: true}
	first := true
	b.inject = func(role string, f Frame) {
		if role != "agent" || f.Type != FrameCiphertext {
			return
		}
		seen := observation{time.Now(), f.Payload}
		if first {
			first = false
			b.sendTo("agent", FrameError, ErrorPayload{Code: "rate_limited", Fatal: false})
		}
		select {
		case frames <- seen:
		default:
		}
	}
	b.mu.Unlock()
	payload := bytes.Repeat([]byte("x"), 6_290_000)
	if err := agent.Deliver(payload); err != nil {
		t.Fatal(err)
	}
	queuedAt := time.Now()
	// Deliver queues the original frame. Observe its refusal, then the resend,
	// before timing the recipient's decode and ACK of a full-size wire frame.
	refused := observe("first frame and refusal", frames)
	retried := observe("retry after refusal", frames)
	received := observe("receiver delivery after retry", arrived)
	if got := retried.at.Sub(refused.at); got < queueFullWait {
		t.Fatalf("retried after %s, before the %s refusal delay", got, queueFullWait)
	}
	if !bytes.Equal(refused.data, retried.data) || !bytes.Equal(received.data, payload) {
		t.Fatal("retry changed the wire frame or delivered payload")
	}
	for deadline := time.Now().Add(phaseLimit); ; time.Sleep(time.Millisecond) {
		agent.mu.Lock()
		acknowledged := len(agent.pending) == 0 && agent.retryTimer == nil
		agent.mu.Unlock()
		if acknowledged {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("receiver delivered the retry but its ACK did not clear the pending frame")
		}
	}
	attempts, deliveries := b.count(ciphertextKey, b.frames), device.Counters().Received
	agentConnections := b.count(fmt.Sprintf("agent 0x%02x", FrameReady), b.sent)
	deviceConnections := b.count(fmt.Sprintf("device 0x%02x", FrameReady), b.sent)
	if reconnects := agent.Status().Reconnects; attempts != 2 || deliveries != 1 || agentConnections != 1 || deviceConnections != 1 || reconnects != 0 {
		t.Fatalf("attempts=%d deliveries=%d agent connections=%d device connections=%d reconnects=%d",
			attempts, deliveries, agentConnections, deviceConnections, reconnects)
	}
	t.Logf("%d-byte wire payload: first frame %s, refusal to retry %s, retry to delivery %s, delivery to ACK %s",
		len(refused.data), refused.at.Sub(queuedAt), retried.at.Sub(refused.at), received.at.Sub(retried.at), time.Since(received.at))
}

func TestRateLimitRetriesTwoOutstandingInCounterOrder(t *testing.T) {
	b := newStandIn(t)
	arrived := make(chan string, 2)
	agent, _ := linkThrough(t, b, echo, func(raw []byte) { arrived <- string(raw) })
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no session")
		}
	}
	b.mu.Lock()
	b.lose = map[string]bool{}
	count := 0
	b.inject = func(role string, f Frame) {
		if role != "agent" || f.Type != FrameCiphertext {
			return
		}
		count++
		if count <= 2 {
			b.mu.Lock()
			b.lose[fmt.Sprintf("agent 0x%02x", FrameCiphertext)] = true
			b.mu.Unlock()
			b.sendTo("agent", FrameError, ErrorPayload{Code: "rate_limited", Fatal: false})
		}
	}
	b.mu.Unlock()
	for _, value := range []string{"first", "second"} {
		if err := agent.Deliver([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"first", "second"} {
		select {
		case got := <-arrived:
			if got != want {
				t.Fatalf("received %q, want %q", got, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("outstanding frame never arrived")
		}
	}
}
