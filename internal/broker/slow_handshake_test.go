package broker

import (
	"context"
	"crypto/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Item 350 check 1: a phone that answers SESSION_INIT late. The stand-in holds every
// device SESSION_RESPONSE for `delay` before it relays it, as a phone woken in the
// background does. The PC must abandon only that handshake: its broker connection stays
// open (one agent AUTH, no reconnect) and the next handshake succeeds on it.
type slowPhone struct {
	b       *standInBroker
	agent   *Client
	device  *DeviceClient
	pc      *eventLog
	cancel  context.CancelFunc
	ctx     context.Context
	address string
}

type eventLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *eventLog) add(line string) {
	l.mu.Lock()
	l.lines = append(l.lines, time.Now().Format("15:04:05.000")+" "+line)
	l.mu.Unlock()
}

func (l *eventLog) count(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.HasPrefix(line[13:], prefix) {
			n++
		}
	}
	return n
}

func (l *eventLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func startSlowPhone(t *testing.T, delay time.Duration) *slowPhone {
	t.Helper()
	b := newStandIn(t)
	b.deadline = time.Minute // the real broker pings an idle link; this one must not cut it
	b.inject = func(role string, frame Frame) {
		if role == "device" && frame.Type == FrameSessionResp {
			select {
			case <-time.After(delay):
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
	device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	t.Cleanup(device.Close)
	return &slowPhone{b: b, agent: agent, device: device, pc: pc, ctx: ctx, cancel: cancel, address: b.address}
}

func (s *slowPhone) connectDevice(t *testing.T) chan struct{} {
	t.Helper()
	ready := make(chan struct{}, 8)
	if err := s.device.Connect(s.ctx, Dial(s.address), func([]byte) {}, func(line string) {
		s.b.deviceEvent(line)
		if strings.HasPrefix(line, "session ") {
			ready <- struct{}{}
		}
	}); err != nil {
		t.Fatal(err)
	}
	return ready
}

func TestASlowPhoneGetsItsSessionWithoutARedial350(t *testing.T) {
	s := startSlowPhone(t, 6*time.Second)
	started := time.Now()
	ready := s.connectDevice(t)
	select {
	case <-ready:
	case <-time.After(40 * time.Second):
		t.Fatalf("no session in 40 s; PC log:\n%s", s.pc.text())
	}
	for deadline := time.Now().Add(5 * time.Second); s.agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the PC never said phone connected: %+v\n%s", s.agent.Status(), s.pc.text())
		}
	}
	hellos := s.b.count("agent 0x03", s.b.frames)
	t.Logf("session after %s; agent AUTHs %d; reconnects %d; PC log:\n%s", time.Since(started).Round(time.Millisecond), hellos, s.agent.Status().Reconnects, s.pc.text())
	if hellos != 1 || s.agent.Status().Reconnects != 0 || s.pc.count("disconnected") != 0 {
		t.Fatalf("the PC closed its own broker connection: AUTHs %d, reconnects %d", hellos, s.agent.Status().Reconnects)
	}
	if s.pc.count("handshake abandoned") == 0 {
		t.Fatal("the 6 s answer was not late: no handshake was abandoned")
	}
	if err := s.device.Send(s.ctx, []byte("after a slow handshake")); err != nil {
		t.Fatal(err)
	}
}

// The ten-minute run of check 1, a measurement and not part of the suite: the phone
// drops and redials every 30 s and every handshake answer is late; the count of
// closes the PC caused itself must stay 0. AGENTB_SLOW_PHONE_MINUTES sets the length.
func TestASlowPhoneOverMinutesCausesNoSelfClose350(t *testing.T) {
	minutes, _ := strconv.Atoi(os.Getenv("AGENTB_SLOW_PHONE_MINUTES"))
	if minutes <= 0 {
		t.Skip("set AGENTB_SLOW_PHONE_MINUTES to run the measurement")
	}
	s := startSlowPhone(t, 6*time.Second)
	end := time.Now().Add(time.Duration(minutes) * time.Minute)
	sessions := 0
	for time.Now().Before(end) {
		ready := s.connectDevice(t)
		select {
		case <-ready:
			sessions++
		case <-time.After(60 * time.Second):
			t.Fatalf("no session in 60 s; PC log:\n%s", s.pc.text())
		}
		time.Sleep(30 * time.Second)
		s.b.cut("device")
		time.Sleep(time.Second)
	}
	hellos := s.b.count("agent 0x03", s.b.frames)
	t.Logf("minutes %d sessions %d abandoned %d agent AUTHs %d self-closes %d", minutes, sessions, s.pc.count("handshake abandoned"), hellos, s.pc.count("disconnected"))
	if hellos != 1 || s.pc.count("disconnected") != 0 {
		t.Fatalf("the PC closed its own connection %d times", hellos-1)
	}
}
