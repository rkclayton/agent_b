package broker

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// linkDirect links an agent and a device through the stand-in broker with the
// direct route enabled on the ends that ask for it (loopback candidates only).
func linkDirect(t *testing.T, b *standInBroker, agentDirect, deviceDirect bool, handle func(_, plaintext []byte) []byte, received func([]byte)) (*Client, *DeviceClient) {
	t.Helper()
	return linkDirectVia(t, b, Dial(b.address), agentDirect, deviceDirect, handle, received)
}

// linkDirectVia is linkDirect with the agent's own dialer.
func linkDirectVia(t *testing.T, b *standInBroker, dial Dialer, agentDirect, deviceDirect bool, handle func(_, plaintext []byte) []byte, received func([]byte), setup ...func(*Client)) (*Client, *DeviceClient) {
	t.Helper()
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		dial, handle)
	for _, configure := range setup {
		configure(agent)
	}
	if agentDirect {
		agent.EnableDirect("")
		agent.directLoop = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = agent.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "holding"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent client did not reach holding: %+v", agent.Status())
		}
	}
	device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	if deviceDirect {
		device.EnableDirect("")
		device.directLoop = true
	}
	ready := make(chan struct{}, 4)
	if err := device.Connect(ctx, Dial(b.address), received, func(line string) {
		b.deviceEvent(line)
		if strings.HasPrefix(line, "session ") {
			ready <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatalf("no session: %+v", agent.Status())
	}
	return agent, device
}

func waitRoute(t *testing.T, agent *Client, device *DeviceClient, want string, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); agent.Route() != want || device.Route() != want; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("route agent=%s device=%s, want %s", agent.Route(), device.Route(), want)
		}
	}
}

func roundTrip(t *testing.T, device *DeviceClient, replies chan string, text string) {
	t.Helper()
	if err := device.Send(context.Background(), []byte(text)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-replies:
		if got != "echo:"+text {
			t.Fatalf("reply %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no reply to %q", text)
	}
}

func echoPrefix(_, plaintext []byte) []byte {
	if strings.Contains(string(plaintext), `"direct.hello"`) {
		return nil
	}
	return append([]byte("echo:"), plaintext...)
}

// Item 34d checks 2-4: a device that says direct.hello gets an offer; the route
// opens, the agent runs a fresh Noise session on the channel and both ends pin
// it; from then on the session's messages and acknowledgements travel on the
// channel — the broker carries no CIPHERTEXT — and a round trip still works.
func TestADirectRouteIsPinnedAndCarriesTheSession(t *testing.T) {
	b := newStandIn(t)
	replies := make(chan string, 8)
	var routes []string
	var mu sync.Mutex
	agent, device := linkDirect(t, b, true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	device.OnRoute(func(route string) { mu.Lock(); routes = append(routes, route); mu.Unlock() })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	before := b.count("device 0x20", b.frames) + b.count("agent 0x20", b.frames)
	for index := range 5 {
		roundTrip(t, device, replies, fmt.Sprintf("message %d", index))
	}
	after := b.count("device 0x20", b.frames) + b.count("agent 0x20", b.frames)
	if after != before {
		t.Fatalf("the broker carried %d CIPHERTEXT frames on a direct route", after-before)
	}
	if b.count("agent 0x50", b.frames) != 1 {
		t.Fatalf("offers through the broker: %d", b.count("agent 0x50", b.frames))
	}
}

// Item 34d check 3: a device that never says direct.hello is never offered, and
// the relay carries the session as before.
func TestAnOlderDeviceStaysOnTheRelay(t *testing.T) {
	b := newStandIn(t)
	replies := make(chan string, 4)
	agent, device := linkDirect(t, b, true, false, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	roundTrip(t, device, replies, "on the relay")
	if agent.Route() != "relay" || b.count("agent 0x50", b.frames) != 0 {
		t.Fatalf("route=%s offers=%d", agent.Route(), b.count("agent 0x50", b.frames))
	}
}

// Item 34d check 3: when the setup cannot complete (the device's answer is lost),
// the relay carries the session after the budget, nothing is sent twice, and a
// unit sent during the setup arrives once.
func TestALostAnswerFallsBackToTheRelay(t *testing.T) {
	b := newStandIn(t)
	b.mu.Lock()
	b.lose = map[string]bool{"device 0x51": true}
	// the real broker closes a link after 90 s silent; the stand-in's 3 s would end
	// a link that is waiting out the 5 s setup budget
	b.deadline = 30 * time.Second
	b.mu.Unlock()
	replies := make(chan string, 4)
	agent, device := linkDirect(t, b, true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	roundTrip(t, device, replies, "during the setup")
	// the agent gives up at the budget and says so through the broker
	started := time.Now()
	for b.count("agent 0x53", b.frames) == 0 {
		if time.Since(started) > 8*time.Second {
			t.Fatalf("the agent never ended the attempt: frames=%v events=%v", b.frames, b.events)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if took := time.Since(started); took > 6*time.Second {
		t.Fatalf("the fallback took %s", took)
	}
	roundTrip(t, device, replies, "after the fallback")
	select {
	case extra := <-replies:
		t.Fatalf("a unit arrived twice: %q", extra)
	case <-time.After(300 * time.Millisecond):
	}
	if agent.Route() != "relay" || device.Route() != "relay" {
		t.Fatalf("route agent=%s device=%s", agent.Route(), device.Route())
	}
	if b.count("agent 0x50", b.frames) != 1 {
		t.Fatalf("a second attempt in the same transport session: %d offers", b.count("agent 0x50", b.frames))
	}
}

// Item 34d § 10: the existing revocation on the broker connection closes the
// direct channel within one second.
func TestRevocationClosesTheDirectRouteWithinASecond(t *testing.T) {
	b := newStandIn(t)
	replies := make(chan string, 4)
	agent, device := linkDirect(t, b, true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	pong := fmt.Sprintf("agent 0x%02x", FramePong)
	before := b.count(pong, b.frames)
	b.sendTo("agent", FrameRevoked, revokePayload{PairingID: "00112233445566778899aabbccddeeff", Reason: "user"})
	b.sendTo("agent", FramePing, map[string]string{"token": "after stale removal"})
	for deadline := time.Now().Add(time.Second); b.count(pong, b.frames) == before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the broker connection stopped after revocation of an older pairing")
		}
	}
	agent.mu.Lock()
	route := agent.directNow.route
	agent.mu.Unlock()
	route.mu.Lock()
	endpoint := route.endpoint
	route.mu.Unlock()
	revoked := time.Now()
	b.sendTo("agent", FrameRevoked, revokePayload{PairingID: hexID(agent.pairing.PairingID), Reason: "user"})
	for endpoint.Send([]byte("x")) == nil {
		if time.Since(revoked) > time.Second {
			t.Fatal("the direct channel was still open a second after REVOKED")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("direct channel closed %s after REVOKED", time.Since(revoked).Round(time.Millisecond))
}

// A phone that closes its relay as well comes back on a fresh session, and the
// PC's broker connection stays through that phone reconnect.
func TestAPhoneThatClosesBothPathsReconnectsDirectly(t *testing.T) {
	keepalive, loss := routeKeepaliveEvery.Load(), routeLossAfter.Load()
	routeKeepaliveEvery.Store(int64(100 * time.Millisecond))
	routeLossAfter.Store(int64(1500 * time.Millisecond))
	t.Cleanup(func() { routeKeepaliveEvery.Store(keepalive); routeLossAfter.Store(loss) })
	b := newStandIn(t)
	b.deadline = time.Minute // the real broker pings an idle link; this one must not cut it
	replies := make(chan string, 8)
	received := func(plaintext []byte) { replies <- string(plaintext) }
	pc := &eventLog{}
	agent, device := linkDirectVia(t, b, Dial(b.address), true, true, echoPrefix, received, func(c *Client) { c.OnSessionEvent(pc.add) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	roundTrip(t, device, replies, "before the loss")
	// the phone's network goes away: its end of the route stops without a word
	device.mu.Lock()
	deviceRoute := device.directNow.route
	device.mu.Unlock()
	deviceRoute.mu.Lock()
	gone := deviceRoute.endpoint
	deviceRoute.mu.Unlock()
	_ = gone.Close()
	device.Close()
	// the phone comes back: a new transport session, a fresh negotiation
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready := make(chan struct{}, 4)
	for deadline := time.Now().Add(10 * time.Second); agent.Status().State != "holding"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent did not return to holding: %+v", agent.Status())
		}
	}
	again := NewDeviceClient(device.identity, device.Pairing())
	again.EnableDirect("")
	again.directLoop = true
	if err := again.Connect(ctx, Dial(b.address), received, func(line string) {
		if strings.HasPrefix(line, "session ") {
			ready <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(again.Close)
	select {
	case <-ready:
	case <-time.After(15 * time.Second):
		t.Fatalf("the phone's new connection got no session; PC log:\n%s", pc.text())
	}
	waitRoute(t, agent, again, "direct", 10*time.Second)
	roundTrip(t, again, replies, "after the loss")
	select {
	case extra := <-replies:
		t.Fatalf("a unit arrived twice: %q", extra)
	case <-time.After(300 * time.Millisecond):
	}
	if offers := b.count("agent 0x50", b.frames); offers != 2 {
		t.Fatalf("offers=%d, want one per transport session", offers)
	}
	// item 35q: the lost route ended alone; the PC's broker connection stayed (§ 8)
	if auths := b.count("agent 0x03", b.frames); auths != 1 {
		t.Fatalf("the PC authenticated %d times: a lost route closed its broker connection", auths)
	}
}

// transfer sends count units of size bytes from the agent and measures how long
// the device takes to receive them all, and a command's round trip meanwhile.
func transfer(t *testing.T, direct bool, count, size int) (time.Duration, time.Duration, int, int) {
	t.Helper()
	b := newStandIn(t)
	b.mu.Lock()
	b.deadline = 30 * time.Second
	b.mu.Unlock()
	var got sync.WaitGroup
	got.Add(count)
	replies := make(chan string, 4)
	bulk := strings.Repeat("x", size)
	received := func(plaintext []byte) {
		if strings.HasPrefix(string(plaintext), "echo:") {
			replies <- string(plaintext)
			return
		}
		got.Done()
	}
	agent, device := linkDirect(t, b, direct, direct, echoPrefix, received)
	if direct {
		waitRoute(t, agent, device, "direct", 10*time.Second)
	}
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent's session is not up: %+v", agent.Status())
		}
	}
	before := b.count("agent 0x20", b.frames)
	started := time.Now()
	go func() {
		for index := range count {
			if err := agent.Deliver([]byte(fmt.Sprintf("%06d%s", index, bulk))); err != nil {
				t.Errorf("unit %d: %v; status=%+v route=%s events=%v closes=%v", index, err, agent.Status(), agent.Route(), b.eventsSnapshot(), b.closesSnapshot())
				return
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	asked := time.Now()
	roundTrip(t, device, replies, "stop")
	latency := time.Since(asked)
	done := make(chan struct{})
	go func() { got.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the transfer did not finish")
	}
	return time.Since(started), latency, b.count("agent 0x20", b.frames) - before, b.count("agent 0x50", b.frames) + b.count("agent 0x52", b.frames) + b.count("agent 0x53", b.frames)
}

// Item 34d check 4: on a verified direct route the relay's client-side pacing
// (200 frames a second) does not apply and the broker carries none of the
// payload; the relay still paces. A command answered during the transfer is
// not queued behind it. The figures are logged for the report.
func TestADirectRouteHasNoRelayPacing(t *testing.T) {
	const count, size = 1000, 1024
	directTook, directLatency, directBroker, signaling := transfer(t, true, count, size)
	relayTook, relayLatency, relayBroker, _ := transfer(t, false, 400, size)
	t.Logf("direct: %d units of %d B in %s (%.0f units/s), broker CIPHERTEXT frames %d, signaling frames %d, command round trip during the transfer %s",
		count, size, directTook.Round(time.Millisecond), float64(count)/directTook.Seconds(), directBroker, signaling, directLatency.Round(time.Millisecond))
	t.Logf("relay: 400 units of %d B in %s (%.0f units/s), broker CIPHERTEXT frames %d, command round trip during the transfer %s",
		size, relayTook.Round(time.Millisecond), 400/relayTook.Seconds(), relayBroker, relayLatency.Round(time.Millisecond))
	if directBroker != 0 {
		t.Fatalf("the broker carried %d CIPHERTEXT frames on a direct route", directBroker)
	}
	if rate := float64(count) / directTook.Seconds(); rate <= SendFrameRate {
		t.Fatalf("the direct route ran at %.0f units/s, under the relay's %d", rate, SendFrameRate)
	}
	if relayBroker < 400 {
		t.Fatalf("the relay carried %d of 400", relayBroker)
	}
}
