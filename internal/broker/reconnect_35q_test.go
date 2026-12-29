package broker

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// midHandshake is a PC holding a handshake open with a phone whose first connection
// answers late (a phone in the background), and the same phone's second, prompt
// connection, ready to connect (item 35q).
type midHandshake struct {
	*slowPhone
	slow   *atomic.Bool
	second *DeviceClient
}

func startMidHandshake(t *testing.T) *midHandshake {
	t.Helper()
	b := newStandIn(t)
	b.deadline = time.Minute
	slow := &atomic.Bool{}
	slow.Store(true)
	b.inject = func(role string, frame Frame) {
		if role == "device" && frame.Type == FrameSessionResp && slow.Load() {
			select {
			case <-time.After(30 * time.Second):
			case <-b.done:
			}
		}
	}
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(b.address), echo)
	pc := &eventLog{}
	agent.OnSessionEvent(pc.add)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = agent.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "holding"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent client did not reach holding: %+v", agent.Status())
		}
	}
	pairing := Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()}
	first, second := NewDeviceClient(deviceID, pairing), NewDeviceClient(deviceID, pairing)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	return &midHandshake{slowPhone: &slowPhone{b: b, agent: agent, device: first, pc: pc, ctx: ctx, cancel: cancel, address: b.address}, slow: slow, second: second}
}

// reconnect connects the prompt second connection and returns when its session is ready.
func (m *midHandshake) reconnect(t *testing.T, within time.Duration) time.Duration {
	t.Helper()
	ready := make(chan struct{}, 8)
	m.slow.Store(false)
	started := time.Now()
	if err := m.second.Connect(m.ctx, Dial(m.address), func([]byte) {}, func(line string) {
		if strings.HasPrefix(line, "session ") {
			ready <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(within):
		t.Fatalf("no session within %s of the phone connecting again; PC log:\n%s", within, m.pc.text())
	}
	return time.Since(started)
}

// Item 35q checks 1 and 2: the phone connects again while the PC waits on a handshake its
// earlier connection will not answer in time. Before this item the PC held the broker's
// connect report until that handshake ran out (5 s, doubling to 20 s) and then waited
// the retry; now the report starts a fresh handshake at once.
func TestAPhoneReconnectingMidHandshakeGetsItsSessionAtOnce35q(t *testing.T) {
	m := startMidHandshake(t)
	if err := m.device.Connect(m.ctx, Dial(m.address), func([]byte) {}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	// the PC is inside its first handshake, which the background phone answers late
	for deadline := time.Now().Add(5 * time.Second); m.b.count("agent 0x18", m.b.frames) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the PC sent no SESSION_INIT; log:\n%s", m.pc.text())
		}
	}
	time.Sleep(2 * time.Second)
	took := m.reconnect(t, 40*time.Second)
	inits := m.b.count("agent 0x18", m.b.frames)
	t.Logf("session %s after the phone connected again; SESSION_INITs %d; agent AUTHs %d; PC log:\n%s", took.Round(time.Millisecond), inits, m.b.count("agent 0x03", m.b.frames), m.pc.text())
	if took > time.Second {
		t.Fatalf("the session took %s after the phone connected again, want within 1 s", took.Round(time.Millisecond))
	}
	if m.b.count("agent 0x03", m.b.frames) != 1 {
		t.Fatal("the PC closed its own broker connection")
	}
}

// Item 35q check 3: ten reports that the phone connected, inside one second, start one
// handshake. The phone answers in 1.5 s, so every report arrives while it is pending.
func TestTenConnectReportsInASecondStartOneHandshake35q(t *testing.T) {
	m := startMidHandshake(t)
	m.b.mu.Lock()
	m.b.inject = func(role string, frame Frame) {
		if role == "device" && frame.Type == FrameSessionResp {
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-m.b.done:
			}
		}
	}
	m.b.mu.Unlock()
	ready := make(chan struct{}, 8)
	if err := m.device.Connect(m.ctx, Dial(m.address), func([]byte) {}, func(line string) {
		if strings.HasPrefix(line, "session ") {
			ready <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); m.b.count("agent 0x18", m.b.frames) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no SESSION_INIT")
		}
	}
	for range 9 {
		m.b.presence("device", true)
		time.Sleep(90 * time.Millisecond)
	}
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatalf("no session; PC log:\n%s", m.pc.text())
	}
	time.Sleep(500 * time.Millisecond)
	inits := m.b.count("agent 0x18", m.b.frames)
	t.Logf("ten connect reports within a second: SESSION_INITs %d; PC log:\n%s", inits, m.pc.text())
	if inits != 1 {
		t.Fatalf("%d handshakes for ten reports in a second", inits)
	}
}

// Item 35q check 4b: a phone that connects five times in a minute leaves the PC's broker
// connection as it is: one AUTH, no reconnect, no close of its own; on the relay and with
// a direct route set up on each connection.
func TestFivePhoneConnectionsLeaveThePCsConnection35q(t *testing.T) {
	for _, direct := range []bool{false, true} {
		name := map[bool]string{false: "relay", true: "direct"}[direct]
		t.Run(name, func(t *testing.T) { fivePhoneConnections(t, direct) })
	}
}

func fivePhoneConnections(t *testing.T, direct bool) {
	b := newStandIn(t)
	b.deadline = time.Minute
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(b.address), echo)
	pc := &eventLog{}
	agent.OnSessionEvent(pc.add)
	if direct {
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
	pairing := Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()}
	pinned := 0
	for index := range 5 {
		phone := NewDeviceClient(deviceID, pairing)
		if direct {
			phone.EnableDirect("")
			phone.directLoop = true
		}
		ready := make(chan struct{}, 4)
		if err := phone.Connect(ctx, Dial(b.address), func([]byte) {}, func(line string) {
			if strings.HasPrefix(line, "session ") {
				ready <- struct{}{}
			}
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ready:
		case <-time.After(15 * time.Second):
			t.Fatalf("connection %d: no session; PC log:\n%s", index+1, pc.text())
		}
		if direct {
			for deadline := time.Now().Add(10 * time.Second); agent.Route() != "direct"; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					break
				}
			}
			if agent.Route() == "direct" {
				pinned++
			}
		}
		time.Sleep(time.Second)
		if index%2 == 0 {
			phone.Close() // the app closed
		} else {
			b.cut("device") // the link dropped
		}
		time.Sleep(500 * time.Millisecond)
	}
	auths := b.count("agent 0x03", b.frames)
	t.Logf("five phone connections (%s; direct pinned %d): agent AUTHs %d; reconnects %d; self-closes %d; sessions %d; PC log:\n%s",
		map[bool]string{false: "relay", true: "direct"}[direct], pinned, auths, agent.Status().Reconnects, pc.count("disconnected"), pc.count("session ready"), pc.text())
	if auths != 1 || agent.Status().Reconnects != 0 || pc.count("disconnected") != 0 {
		t.Fatalf("the PC's broker connection did not stay: AUTHs %d, reconnects %d", auths, agent.Status().Reconnects)
	}
}

// Item 35q check 4a: a pinned route with a phone that stays on screen lives through run
// silence, its keepalives going both ways. The keepalive is shortened to 100 ms; 4 s is 40
// intervals, ten minutes at the real 15 s. At this length the 100 ms ticker sometimes
// skips a send (production ticks each second for a 15 s interval, so it does not), so
// loss is set at 500 ms and each way must carry at least one keepalive per loss window.
// Its end is logged with its age and both counts.
func TestAPinnedRouteLivesThroughSilence35q(t *testing.T) {
	keepalive, loss := routeKeepaliveEvery.Load(), routeLossAfter.Load()
	routeKeepaliveEvery.Store(int64(100 * time.Millisecond))
	routeLossAfter.Store(int64(500 * time.Millisecond))
	t.Cleanup(func() { routeKeepaliveEvery.Store(keepalive); routeLossAfter.Store(loss) })
	b := newStandIn(t)
	b.deadline = time.Minute
	pc := &eventLog{}
	agent, device := linkDirectVia(t, b, Dial(b.address), true, true, echoPrefix, func([]byte) {}, func(c *Client) { c.OnSessionEvent(pc.add) })
	waitRoute(t, agent, device, "direct", 10*time.Second)
	time.Sleep(4 * time.Second)
	if agent.Route() != "direct" || device.Route() != "direct" {
		t.Fatalf("the route did not live through 40 silent intervals: %s/%s; PC log:\n%s", agent.Route(), device.Route(), pc.text())
	}
	device.Close()
	var ended string
	for deadline := time.Now().Add(5 * time.Second); ended == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, line := range strings.Split(pc.text(), "\n") {
			if strings.Contains(line, "direct route ended") {
				ended = line
			}
		}
	}
	var age, sent, heard int
	if _, err := fmt.Sscanf(ended[strings.Index(ended, "pinned"):], "pinned %d s; keepalives sent %d heard %d", &age, &sent, &heard); err != nil {
		t.Fatalf("no end line with counts: %q (%v); PC log:\n%s", ended, err, pc.text())
	}
	t.Logf("route lived %d s of silence; keepalives PC to phone %d, phone to PC %d; %q", age, sent, heard, ended)
	if sent < 8 || heard < 8 {
		t.Fatalf("keepalives sent %d heard %d over 40 intervals, fewer than one per loss window", sent, heard)
	}
	if b.count("agent 0x03", b.frames) != 1 {
		t.Fatal("the PC closed its own broker connection")
	}
}
