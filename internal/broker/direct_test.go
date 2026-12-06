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
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(b.address), handle)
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
