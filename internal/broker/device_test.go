package broker

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestSocketMeasuresTimeBetweenWrittenFrames(t *testing.T) {
	received := make(chan int, 2)
	server := httptest.NewServer(websocket.Handler(func(connection *websocket.Conn) {
		for range 2 {
			var frame []byte
			if err := websocket.Message.Receive(connection, &frame); err != nil {
				return
			}
			received <- len(frame)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	transport, err := Dial(server.URL)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close(1000, "done")
	socket := transport.(*socketTransport)
	gaps := make(chan time.Duration, 4)
	socket.mu.Lock()
	socket.silence, socket.lastWrite = func(gap time.Duration) { gaps <- gap }, time.Now()
	socket.mu.Unlock()
	write := func() {
		t.Helper()
		if err := transport.Send([]byte{1, FramePong}); err != nil {
			t.Fatal(err)
		}
		select {
		case size := <-received:
			if size != 2 {
				t.Fatalf("loopback read %d bytes", size)
			}
		case <-ctx.Done():
			t.Fatal("loopback did not receive the frame")
		}
	}
	write()
	time.Sleep(1150 * time.Millisecond)
	write()
	select {
	case gap := <-gaps:
		if gap < time.Second || gap >= 3*time.Second {
			t.Fatalf("measured write gap %v", gap)
		}
		t.Logf("measured a %v gap across two actual frame writes", gap)
	case <-ctx.Done():
		t.Fatal("the writer did not report the gap")
	}
}

type failingDeviceTransport struct {
	Transport
	kind byte
}

func TestDeviceTerminalProblems2z7(t *testing.T) {
	for _, mode := range []string{"hello", "revoked", "closed", "silent"} {
		t.Run(mode, func(t *testing.T) {
			id := newIdentity(t)
			b := newScriptedBroker(t, id, id, Pairing{})
			timeout := 5 * time.Second
			if mode == "silent" {
				timeout = 20 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var err error
			switch mode {
			case "hello":
				b.push(FrameError, ErrorPayload{Code: "revoked", Detail: "pairing revoked", Fatal: true})
				err = deviceRead(ctx, b, FrameChallenge, &challengePayload{})
			case "revoked":
				b.push(FrameRevoked, revokePayload{})
			case "closed":
				close(b.closed)
			}
			if mode != "hello" {
				err = NewDeviceClient(id, Pairing{}).serve(ctx, b, make(chan []byte, 1), func(string) {})
			}
			var problem *Problem
			if mode == "hello" || mode == "revoked" {
				if !errors.As(err, &problem) || problem.Code != "revoked" || !problem.Fatal {
					t.Fatalf("terminal error = %T %v", err, err)
				}
			} else if errors.As(err, &problem) || (mode == "silent" && !errors.Is(err, context.DeadlineExceeded)) || (mode == "closed" && err.Error() != "closed") {
				t.Fatalf("changed terminal error: %T %v", err, err)
			}
			if got, want := linkCloseReason(err, context.Background()), map[string]string{"hello": "user", "revoked": "user", "closed": "peer_closed", "silent": "network"}[mode]; got != want {
				t.Fatalf("close word = %s, want %s", got, want)
			}
		})
	}
}

func TestDeviceRevokedNotifiesCaller2z7(t *testing.T) {
	b, _, device := linkThroughStandIn(t, echo, func([]byte) {})
	ended := make(chan error, 1)
	device.OnClosed(func(err error) { _ = device.Counters(); ended <- err })
	b.sendTo("device", FrameRevoked, revokePayload{PairingID: hexID(device.Pairing().PairingID)})
	select {
	case err := <-ended:
		var problem *Problem
		if !errors.As(err, &problem) || problem.Code != "revoked" || !problem.Fatal {
			t.Fatalf("caller error = %T %v", err, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("caller did not receive typed closure outside the mutex")
	}
}

func TestCancelledSocketEndsSession2z6(t *testing.T) {
	for _, tc := range []struct{ role, reason string }{{"agent", "user"}, {"device", "user"}, {"device", "network_change"}} {
		role := tc.role
		t.Run(role+"/"+tc.reason, func(t *testing.T) {
			t.Parallel()
			b := newStandIn(t)
			b.deadline = time.Hour
			agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
			_, _ = rand.Read(pairingID)
			agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()}, Dial(b.address), echo)
			device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
			agentCtx, stopAgent := context.WithCancel(context.Background())
			deviceCtx, stopDevice := context.WithCancelCause(context.Background())
			defer stopAgent()
			defer stopDevice(nil)
			defer device.Close()
			closed := make(chan map[string]any, 1)
			observe := func(kind string, fields map[string]any) {
				if kind == "link.session" {
					select {
					case closed <- fields:
					default:
					}
				}
			}
			if role == "agent" {
				agent.OnTelemetry(observe)
			} else {
				device.OnTelemetry(observe)
			}
			go func() { _ = agent.Run(agentCtx) }()
			for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "holding"; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("agent not holding")
				}
			}
			ready := make(chan struct{}, 1)
			if err := device.Connect(deviceCtx, Dial(b.address), func([]byte) {}, func(line string) {
				if strings.HasPrefix(line, "session ") {
					select {
					case ready <- struct{}{}:
					default:
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				t.Fatal("session not ready")
			}
			// Let the peer's final frame reach its blocked socket read before cancellation.
			for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("agent session not ready")
				}
			}
			time.Sleep(50 * time.Millisecond)
			started := time.Now()
			if role == "agent" {
				stopAgent()
			} else if tc.reason == "user" {
				stopDevice(nil)
			} else {
				stopDevice(CloseReason(tc.reason))
				device.Close() // the phone also closes the transport after cancelling its attempt
			}
			select {
			case fields := <-closed:
				elapsed := time.Since(started)
				t.Logf("%s cancellation to link.session: %s; close=%v", role, elapsed, fields["close"])
				if elapsed >= 2*time.Second || fields["close"] != tc.reason {
					t.Fatalf("cancelled session ended late or with changed reason: %s %v", elapsed, fields["close"])
				}
			case <-time.After(95 * time.Second):
				t.Fatal("cancelled session did not end")
			}
		})
	}
}

func TestDialAndPairingBoundedAcrossTLSAndUpgrade2yt(t *testing.T) {
	for _, mode := range []string{"tls", "upgrade", "cancel", "pairing"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			accepted := make(chan net.Conn, 1)
			go func() {
				conn, err := listener.Accept()
				if err == nil {
					accepted <- conn
				}
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			address := "wss://" + listener.Addr().String()
			if mode == "upgrade" {
				address = "ws://" + listener.Addr().String()
			}
			result := make(chan error, 1)
			start := time.Now()
			go func() {
				if mode == "pairing" {
					_, err := NewDeviceClient(newIdentity(t), Pairing{}).BeginPair(ctx, Dial(address), "123456", nil)
					result <- err
					return
				}
				tr, err := Dial(address)(ctx)
				if tr != nil {
					_ = tr.Close(1000, "test complete")
				}
				result <- err
			}()
			var conn net.Conn
			select {
			case conn = <-accepted:
			case <-time.After(5 * time.Second):
				t.Fatal("listener not reached")
			}
			defer conn.Close()
			limit := 17 * time.Second
			if mode == "cancel" {
				cancel()
				start = time.Now()
				limit = time.Second
			}
			select {
			case err := <-result:
				elapsed := time.Since(start)
				t.Logf("%s dial ended after %s: %v", mode, elapsed, err)
				if err == nil || (mode != "cancel" && (elapsed < 15*time.Second || elapsed > 17*time.Second)) {
					t.Fatalf("wrong dial bound: %s %v", elapsed, err)
				}
			case <-time.After(limit):
				t.Errorf("%s dial still blocked after %s", mode, time.Since(start))
				_ = conn.Close()
				<-result
			}
		})
	}
}

func TestTimedOutDialUsesExistingBackoff2yt(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewClient(newIdentity(t), Pairing{}, Dial("wss://"+listener.Addr().String()), echo)
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	var first net.Conn
	select {
	case first = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("first dial missing")
	}
	defer first.Close()
	start := time.Now()
	select {
	case second := <-accepted:
		defer second.Close()
		elapsed := time.Since(start)
		t.Logf("next dial after %s (15s attempt plus existing 1s backoff)", elapsed)
		// Accept is observed after the dial deadline starts, and Windows timers
		// have finite resolution. Keep the one-second backoff distinguishable
		// from an immediate redial while allowing that observation skew.
		if elapsed < 16*time.Second-100*time.Millisecond || elapsed > 18*time.Second {
			t.Errorf("redial timing %s", elapsed)
		}
	case <-time.After(18 * time.Second):
		t.Error("no next dial within existing backoff")
	}
	cancel()
	_ = first.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("cancelled run did not finish")
	}
}

func TestOversizedDeliveryKeepsSessionUsable2z2(t *testing.T) {
	received := make(chan string, 4)
	_, agent, _ := linkThroughStandIn(t, echo, func(raw []byte) { received <- string(raw) })
	for deadline := time.Now().Add(2 * time.Second); agent.Status().State != "phone connected"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("session not ready")
		}
	}
	before := agent.Pending()
	if err := agent.DeliverNow(make([]byte, 8<<20)); err == nil {
		t.Fatal("oversized encrypted frame was accepted")
	}
	if agent.Pending() != before {
		t.Error("refused frame was retained for retry")
	}
	if err := agent.DeliverNow([]byte("small refusal")); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-received:
		if text != "small refusal" {
			t.Fatal(text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a rejected frame advanced the cipher and the refusal could not be read")
	}
}

func (f failingDeviceTransport) Send(raw []byte) error {
	frame, err := Decode(raw)
	if err == nil && frame.Type == f.kind {
		return errors.New("stand-in write failure")
	}
	return f.Transport.Send(raw)
}

func TestDeviceReceiveAndWriteFailures2y7(t *testing.T) {
	for _, kind := range []byte{FrameAck, FrameCiphertext} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			b := newStandIn(t)
			agentID, deviceID := newIdentity(t), newIdentity(t)
			pairID := make([]byte, 16)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := NewClient(agentID, Pairing{PairingID: pairID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()}, Dial(b.address), echo)
			go a.Run(ctx)
			d := NewDeviceClient(deviceID, Pairing{PairingID: pairID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
			defer d.CloseAndDrop()
			records := make(chan map[string]any, 4)
			d.OnTelemetry(func(kind string, fields map[string]any) {
				if kind == "link.session" {
					records <- fields
				}
			})
			ready := make(chan struct{}, 4)
			dial := func(ctx context.Context) (Transport, error) {
				tr, err := Dial(b.address)(ctx)
				if err != nil {
					return nil, err
				}
				return failingDeviceTransport{tr, kind}, nil
			}
			if err := d.Connect(ctx, dial, func([]byte) {}, func(line string) {
				if strings.HasPrefix(line, "session ") {
					ready <- struct{}{}
				}
			}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ready:
			case <-time.After(5 * time.Second):
				t.Fatal("no session")
			}
			h, err := d.SendWithHandle(ctx, []byte("fixture"))
			if kind == FrameCiphertext {
				if err == nil || h == nil || len(d.Retained()) != 1 {
					t.Fatal("failed write lost the retained handle")
				}
				d.CloseAndDrop()
				if h.Outcome() != "dropped" {
					t.Fatal("retained failed write did not end")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-records:
				if r["received"] != int64(1) || r["received_unacked"] != int64(1) || r["sent"] != int64(b.count("device 0x20", b.frames)) || b.count("device 0x21", b.frames) != 0 {
					t.Fatalf("receive/ACK accounting: %v", r)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no session record")
			}
		})
	}
}

func TestDeviceHandshakeTimeouts2y7(t *testing.T) {
	t.Run("peer query failure", func(t *testing.T) {
		d := NewDeviceClient(newIdentity(t), Pairing{PairingID: make([]byte, 16)})
		b := newScriptedBroker(t, Identity{}, Identity{}, Pairing{})
		b.push(FrameChallenge, challengePayload{Challenge: "AAAA"})
		b.push(FrameReady, readyPayload{})
		var got map[string]any
		d.OnTelemetry(func(_ string, fields map[string]any) { got = fields })
		err := d.Connect(context.Background(), func(context.Context) (Transport, error) { return failingDeviceTransport{b, FramePeerQuery}, nil }, func([]byte) {}, func(string) {})
		if err == nil || got["step"] != "peer" {
			t.Fatal("failed peer query had no handshake record")
		}
	})
	for _, step := range []string{"dial", "tls", "hello", "peer"} {
		t.Run(step, func(t *testing.T) {
			agent, device := newIdentity(t), newIdentity(t)
			p := Pairing{PairingID: make([]byte, 16), DeviceKeyID: agent.KeyID(), DeviceSigning: agent.SigningPublic(), DeviceAgreement: agent.AgreementPublic()}
			d := NewDeviceClient(device, p)
			records := make(chan map[string]any, 2)
			d.OnTelemetry(func(kind string, fields map[string]any) {
				if kind == "link.handshake" {
					records <- fields
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			b := newScriptedBroker(t, agent, device, p)
			if step == "peer" {
				handshake := make([]byte, 16)
				ephemeral := make([]byte, 32)
				_, _ = rand.Read(ephemeral)
				s, err := NewInitiator(agent, device.AgreementPublic(), SessionPrologue(p.PairingID, handshake, agent.KeyID(), device.KeyID()), ephemeral)
				if err != nil {
					t.Fatal(err)
				}
				m, err := s.WriteInit()
				if err != nil {
					t.Fatal(err)
				}
				b.push(FrameSessionInit, SessionFrame{PairingID: hexID(p.PairingID), HandshakeID: hexID(handshake), SenderKeyID: hexID(agent.KeyID()), Noise: base64.RawURLEncoding.EncodeToString(m), Signature: base64.RawURLEncoding.EncodeToString(s.InitSignature(m))})
				_ = d.serve(ctx, b, make(chan []byte, 1), func(string) {})
			} else {
				dial := func(ctx context.Context) (Transport, error) {
					if step == "hello" {
						return b, nil
					}
					<-ctx.Done()
					if step == "tls" {
						return nil, &handshakeFailure{step: "tls", err: ctx.Err()}
					}
					return nil, ctx.Err()
				}
				if err := d.Connect(ctx, dial, func([]byte) {}, func(string) {}); err == nil {
					t.Fatal("timeout was accepted")
				}
			}
			select {
			case r := <-records:
				if r["step"] != step || r["elapsed_ms"].(int64) <= 0 {
					t.Fatalf("timeout record: %v", r)
				}
			default:
				t.Fatal("no timeout record")
			}
		})
	}
}

func TestDeviceHelloClient2y7(t *testing.T) {
	for _, name := range []string{"", "android/1.2.3"} {
		d := NewDeviceClient(newIdentity(t), Pairing{})
		if err := d.SetClient(name); err != nil {
			t.Fatal(err)
		}
		b := newScriptedBroker(t, Identity{}, Identity{}, Pairing{})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := d.authenticate(ctx, b); done <- err }()
		f := b.next(t)
		var fields map[string]any
		if f.Type != FrameHello || DecodeInto(f.Payload, &fields) != nil {
			t.Fatal("no HELLO")
		}
		if name == "" {
			if _, ok := fields["client"]; ok {
				t.Fatal("unset client changed bytes")
			}
		} else if fields["client"] != name {
			t.Fatal("client absent")
		}
		cancel()
		<-done
	}
}

func TestDeviceCallerCloseReason35m(t *testing.T) {
	for _, tc := range []struct{ given, want string }{
		{"peer_closed", "peer_closed"}, {"network", "network"}, {"network_change", "network_change"},
		{"replaced", "replaced"}, {"suspended", "suspended"}, {"wake_done", "wake_done"}, {"user", "user"},
		{"other", "other"}, {"timeout", "timeout"}, {"server_closed", "server_closed"}, {"refused", "refused"},
		{"", "user"}, {"unknown fixture", "other"},
	} {
		t.Run(tc.given, func(t *testing.T) {
			closed := make(chan string, 1)
			_, _, device := linkThroughStandIn(t, echo, func([]byte) {}, func(d *DeviceClient) {
				d.OnTelemetry(func(kind string, fields map[string]any) {
					if kind == "link.session" {
						closed <- fields["close"].(string)
					}
				})
			})
			device.CloseWithReason(tc.given)
			select {
			case word := <-closed:
				if word != tc.want {
					t.Fatalf("close=%q, want %q", word, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("missing device close record")
			}
		})
	}
}

func TestDeviceRecords2y7(t *testing.T) {
	closed := make(chan map[string]any, 4)
	b, _, d := linkThroughStandIn(t, echo, func([]byte) {}, func(d *DeviceClient) {
		d.OnTelemetry(func(kind string, fields map[string]any) {
			if kind == "link.session" {
				closed <- fields
			}
		})
	})
	b.mu.Lock()
	b.swallow = "device"
	b.mu.Unlock()
	if err := d.Send(context.Background(), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	d.Close()
	select {
	case r := <-closed:
		if r["role"] != "device" || r["sent"] != int64(1) || r["acked"] != int64(0) || r["unacked"] != int64(1) || r["received_unacked"] != int64(0) {
			t.Fatalf("counts: %v", r)
		}
		if len(r) != 10 {
			t.Fatalf("record fields: %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no close record")
	}
	for _, step := range []string{"dial", "tls", "hello", "peer"} {
		t.Run(step, func(t *testing.T) {
			d := NewDeviceClient(newIdentity(t), Pairing{})
			var fields map[string]any
			d.OnTelemetry(func(kind string, got map[string]any) {
				if kind != "link.handshake" {
					t.Fatal(kind)
				}
				fields = got
			})
			started := time.Now().Add(-20 * time.Millisecond)
			d.reportHandshake(step, started, context.DeadlineExceeded)
			if fields["step"] != step || fields["elapsed_ms"].(int64) < 20 {
				t.Fatalf("handshake: %v", fields)
			}
			// item 35e: a peer handshake keeps its two fields; any other failed step says why
			if step == "peer" && len(fields) != 2 || step != "peer" && (fields["outcome"] != "failed" || fields["error"] != "timeout" || fields["attempt"] != 1 || fields["backoff_ms"] != int64(0)) {
				t.Fatalf("handshake: %v", fields)
			}
		})
	}
}

func TestDeviceDeliveryEnds2y7(t *testing.T) {
	for _, outcome := range []string{"delivered", "expired", "dropped", "reconnected"} {
		t.Run(outcome, func(t *testing.T) {
			b, agent, d := linkThroughStandIn(t, echo, func([]byte) {})
			b.mu.Lock()
			b.swallow = "device"
			b.mu.Unlock()
			h, err := d.SendWithHandle(context.Background(), []byte("fixture"))
			if err != nil || h == nil {
				t.Fatalf("send: %v", err)
			}
			if got := d.Retained(); len(got) != 1 || got[0] != h {
				t.Fatal("retained handle missing")
			}
			want := outcome
			switch outcome {
			case "delivered", "expired":
				kind := byte(FrameAck)
				if outcome == "expired" {
					kind = FrameExpired
				}
				b.sendTo("device", kind, IDOnlyFrame{MessageID: h.ID()})
				b.sendTo("device", kind, IDOnlyFrame{MessageID: h.ID()})
			case "dropped":
				d.CloseAndDrop()
			case "reconnected":
				for deadline := time.Now().Add(5 * time.Second); b.count("device 0x20", b.frames) == 0; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("stand-in did not receive the first frame")
					}
				}
				b.cut("device")
				deadline := time.Now().Add(5 * time.Second)
				for {
					d.mu.Lock()
					down := d.link == nil
					d.mu.Unlock()
					if down && agent.Status().State == "holding" {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("link did not close")
					}
					time.Sleep(time.Millisecond)
				}
				d.Close() // the existing Android reconnect path must retain this send
				b.mu.Lock()
				b.swallow = ""
				b.mu.Unlock()
				if err := d.Connect(context.Background(), Dial(b.address), func([]byte) {}, b.deviceEvent); err != nil {
					t.Fatal(err)
				}
				want = "delivered"
			}
			select {
			case <-h.Done():
			case <-time.After(10 * time.Second):
				b.mu.Lock()
				events := append([]string(nil), b.events...)
				b.mu.Unlock()
				t.Fatalf("no terminal result: counters=%+v events=%v", d.Counters(), events)
			}
			if h.Outcome() != want {
				t.Fatalf("outcome=%s want=%s", h.Outcome(), want)
			}
			d.CloseAndDrop()
			if h.Outcome() != want || len(d.Retained()) != 0 {
				t.Fatal("terminal result changed")
			}
		})
	}
}

// Item 2wo: a stand-in broker that does what the real one does to a burst. Over 240
// frames in a connection's second it holds the frame and reads nothing more until the
// second turns; it forwards each frame from the sender's reader to the recipient, giving
// up a write after 5 s; and it closes a connection whose next read does not come in time.
//
// Item 2wq adds the real broker's refusal and delivery rules (agent_b_server
// internal/broker/server.go): an ERROR from a client is answered with fatal
// ERROR malformed/unexpected_frame and a close (:991, :1867); a CIPHERTEXT for a
// recipient that is absent or has no session yet becomes a delivery intent answered
// QUEUED, at most 64 of them, the next refused with nonfatal ERROR queue_full (:45,
// :1683); a new session is followed by RESEND of every intent and every relayed message
// not yet acknowledged; an intent expires with DELIVERY_EXPIRED (:47, shortened here);
// PEER goes only to an endpoint that sent PEER_QUERY, on the other's AUTH and close; and
// pairing is v0's PAIR_BEGIN, PAIR_WAITING, PAIR_PEER, PAIR_CONFIRM, PAIR_COMPLETE.
type standInBroker struct {
	deadline    time.Duration
	expiry      time.Duration
	address     string
	mu          sync.Mutex
	wg          sync.WaitGroup         // every goroutine the stand-in spawns: the expiry ticker and each connection handler
	done        chan struct{}          // closed by cleanup; inject functions select on it to unblock at test end
	ends        map[string]*standInEnd // by HELLO role
	subscribed  map[string]bool
	sessionUp   bool
	intents     map[string]*standInIntent // undelivered, by message id
	swapRole    string
	observePair func(Frame)
	pairing     map[string]*standInPair // by role, while pairing
	pairingID   string
	forwarded   map[string]time.Time // ciphertext sent to the agent, by message id
	frames      map[string]int       // "<role> 0x<type>" for every frame a client sent
	sent        map[string]int       // "<role> 0x<type>" for every frame the stand-in sent
	inject      func(role string, frame Frame)
	swallow     string          // a role whose CIPHERTEXT the broker loses without a word
	lose        map[string]bool // "<role> 0x<type>": the next such frame is lost (item 2wr)
	worstAck    time.Duration
	acks        int
	holds       int
	closes      []string
	events      []string      // the device's event lines
	registers   []string      // "<role> <raw payload>" for each PUSH_REGISTER (item 2ww)
	refusePush  bool          // answer a device's PUSH_REGISTER with a nonfatal ERROR
	ackHold     chan struct{} // past ackPass agent ACKs, the rest wait until it is closed
	ackPass     int
}

type standInEnd struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
}

type standInIntent struct {
	sender string
	queued bool
	at     time.Time
}

type standInPair struct {
	end       *standInEnd
	signing   string
	agreement string
	confirmed bool
}

// newStandIn starts the expiry ticker and the HTTP server, and registers one cleanup
// that joins every goroutine the stand-in spawns before the next test runs. Without
// the join, httptest.Server.Close returns while a handler is still parked: its next
// read-deadline close() writes b.closes after the test body has returned, and that
// write races the unlocked reads below (the fault between device_test.go's close()
// and rate_limit_test.go:132). The bound turns a genuinely stuck handler into one
// named failure instead of a race in the following test.
func newStandIn(t *testing.T) *standInBroker {
	b := &standInBroker{deadline: 3 * time.Second, expiry: 5 * time.Second, done: make(chan struct{}), ends: map[string]*standInEnd{}, subscribed: map[string]bool{}, intents: map[string]*standInIntent{},
		pairing: map[string]*standInPair{}, forwarded: map[string]time.Time{}, frames: map[string]int{}, sent: map[string]int{}}
	ctx, stop := context.WithCancel(context.Background())
	tick := time.NewTicker(50 * time.Millisecond)
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				b.expire()
			}
		}
	}()
	server := httptest.NewServer(websocket.Handler(b.serve))
	b.address = "ws" + strings.TrimPrefix(server.URL, "http")
	t.Cleanup(func() {
		close(b.done)
		stop()
		tick.Stop()
		b.mu.Lock()
		ends := make([]*standInEnd, 0, len(b.ends))
		for _, end := range b.ends {
			ends = append(ends, end)
		}
		b.mu.Unlock()
		for _, end := range ends {
			_ = end.ws.Close()
		}
		server.Close()
		done := make(chan struct{})
		go func() {
			b.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the stand-in left a goroutine behind at cleanup")
		}
	})
	return b
}

// closesSnapshot and eventsSnapshot are the only way a test body reads those slices:
// the ticker and the handler goroutines append under mu, and an unlocked read races
// them even inside its own test.
func (b *standInBroker) closesSnapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.closes))
	copy(out, b.closes)
	return out
}

func (b *standInBroker) eventsSnapshot() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.events))
	copy(out, b.events)
	return out
}

func (b *standInBroker) close(role, reason string, ws *websocket.Conn) {
	b.mu.Lock()
	b.closes = append(b.closes, "closed role="+role+" reason="+reason)
	b.mu.Unlock()
	_ = ws.Close()
}

func (b *standInBroker) write(role string, end *standInEnd, raw []byte) {
	end.writeMu.Lock()
	defer end.writeMu.Unlock()
	_ = end.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := websocket.Message.Send(end.ws, raw); err != nil {
		b.close(role, "write timeout", end.ws)
	}
}

func (b *standInBroker) send(role string, end *standInEnd, kind byte, payload any) {
	raw, _ := Encode(kind, payload)
	b.mu.Lock()
	b.sent[fmt.Sprintf("%s 0x%02x", role, kind)]++
	b.mu.Unlock()
	b.write(role, end, raw)
}

// sendTo sends to whichever connection now holds role, if any.
func (b *standInBroker) sendTo(role string, kind byte, payload any) {
	b.mu.Lock()
	end := b.ends[role]
	b.mu.Unlock()
	if end != nil {
		b.send(role, end, kind, payload)
	}
}

func (b *standInBroker) other(role string) (string, *standInEnd) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return otherRole(role), b.ends[otherRole(role)]
}

func otherRole(role string) string {
	return map[string]string{"agent": "device", "device": "agent"}[role]
}

// cut closes role's connection from the broker's side, as a dropped network does.
func (b *standInBroker) cut(role string) {
	b.mu.Lock()
	end := b.ends[role]
	b.mu.Unlock()
	if end != nil {
		_ = end.ws.Close()
	}
}

func (b *standInBroker) count(key string, in map[string]int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return in[key]
}

func (b *standInBroker) deviceEvent(line string) {
	b.mu.Lock()
	b.events = append(b.events, line)
	b.mu.Unlock()
}

func (b *standInBroker) expire() {
	b.mu.Lock()
	senders := map[string]string{}
	for id, intent := range b.intents {
		if time.Since(intent.at) >= b.expiry {
			senders[id] = intent.sender
			delete(b.intents, id)
		}
	}
	pairingID := b.pairingID
	b.mu.Unlock()
	for id, sender := range senders {
		b.sendTo(sender, FrameExpired, IDOnlyFrame{PairingID: pairingID, MessageID: id})
	}
}

// presence tells role's peer, when it subscribed, that role came or went.
func (b *standInBroker) presence(role string, connected bool) {
	b.mu.Lock()
	peer := otherRole(role)
	subscribed, pairingID := b.subscribed[peer], b.pairingID
	b.mu.Unlock()
	if subscribed {
		b.sendTo(peer, FramePeer, peerPayload{PairingID: pairingID, Connected: connected})
	}
}

func (b *standInBroker) pair(end *standInEnd, frame Frame) {
	b.mu.Lock()
	observe := b.observePair
	b.mu.Unlock()
	if observe != nil {
		observe(frame)
	}
	if frame.Type == FramePairProof {
		b.mu.Lock()
		target := b.pairing["agent"].end
		if target == end {
			target = b.pairing["device"].end
		}
		b.mu.Unlock()
		var payload map[string]string
		_ = DecodeInto(frame.Payload, &payload)
		b.send("pairing", target, FramePairProof, payload)
		return
	}
	if frame.Type == FramePairBegin {
		var begin struct {
			Proof     string `json:"proof,omitempty"`
			Role      string `json:"role"`
			Signing   string `json:"ed25519_public"`
			Agreement string `json:"x25519_public"`
			CodeHash  string `json:"code_hash"`
			Code      string `json:"code"`
		}
		_ = DecodeInto(frame.Payload, &begin)
		b.mu.Lock()
		if begin.Role == b.swapRole {
			begin.Agreement = base64.RawURLEncoding.EncodeToString(make([]byte, 32))
		}
		b.pairing[begin.Role] = &standInPair{end: end, signing: begin.Signing, agreement: begin.Agreement}
		agent, device := b.pairing["agent"], b.pairing["device"]
		b.mu.Unlock()
		if begin.Role == "agent" {
			b.send("agent", end, FramePairWaiting, pairWaitingPayload{ExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339)})
			return
		}
		if _, err := DecodePairingCode(begin.Code); err != nil || agent == nil {
			b.send("device", end, FrameError, ErrorPayload{Code: "malformed", Detail: "no_pending_for_code"})
			return
		}
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		b.mu.Lock()
		b.pairingID = hexID(id)
		b.mu.Unlock()
		for _, pair := range [][2]*standInPair{{agent, device}, {device, agent}} {
			signing, _ := base64.RawURLEncoding.DecodeString(pair[1].signing)
			agreement, _ := base64.RawURLEncoding.DecodeString(pair[1].agreement)
			b.send("pairing", pair[0].end, FramePairPeer, PairPeerPayload{PairingID: hexID(id), PeerKeyID: hexID(KeyIDFor(signing, agreement)), Ed25519: pair[1].signing, X25519: pair[1].agreement})
		}
		return
	}
	b.mu.Lock()
	var confirmed []*standInPair
	for _, pair := range b.pairing {
		if pair.end == end {
			pair.confirmed = true
		}
		if pair.confirmed {
			confirmed = append(confirmed, pair)
		}
	}
	pairingID := b.pairingID
	b.mu.Unlock()
	if len(confirmed) == 2 {
		b.mu.Lock()
		clear(b.pairing)
		b.mu.Unlock()
		for _, pair := range confirmed {
			b.send("pairing", pair.end, FramePairComplete, pairCompletePayload{PairingID: pairingID})
		}
	}
}

func (b *standInBroker) serve(ws *websocket.Conn) {
	b.wg.Add(1)
	defer b.wg.Done()
	end, role := &standInEnd{ws: ws}, "unauthenticated"
	defer func() {
		b.mu.Lock()
		current := b.ends[role] == end
		if current {
			delete(b.ends, role)
			b.sessionUp = false
		}
		b.mu.Unlock()
		if current {
			b.presence(role, false)
		}
	}()
	window, count := time.Now(), 0
	for {
		b.mu.Lock()
		deadline := b.deadline
		b.mu.Unlock()
		_ = ws.SetReadDeadline(time.Now().Add(deadline))
		var raw []byte
		if err := websocket.Message.Receive(ws, &raw); err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				b.close(role, "read deadline", ws)
			}
			return
		}
		if count++; time.Since(window) >= time.Second {
			window, count = time.Now(), 1
		} else if count > 240 {
			b.mu.Lock()
			b.holds++
			b.mu.Unlock()
			time.Sleep(time.Until(window.Add(time.Second)))
			window, count = time.Now(), 1
		}
		frame, err := Decode(raw)
		if err != nil {
			b.close(role, "malformed", ws)
			return
		}
		key := fmt.Sprintf("%s 0x%02x", role, frame.Type)
		b.mu.Lock()
		b.frames[key]++
		inject := b.inject
		b.mu.Unlock()
		if inject != nil {
			inject(role, frame)
		}
		b.mu.Lock()
		lost := b.lose[key]
		delete(b.lose, key)
		b.mu.Unlock()
		if lost {
			continue
		}
		switch frame.Type {
		case FramePong:
			// PONG answers the broker; it is never relayed to the peer.
		case FrameHello:
			var hello helloPayload
			_ = DecodeInto(frame.Payload, &hello)
			role = hello.Role
			b.send(role, end, FrameChallenge, challengePayload{ConnectionID: hello.ConnectionID, Challenge: "AAAA"})
		case FrameAuth:
			b.send(role, end, FrameReady, readyPayload{ConnectionID: "stand-in", ServerTime: time.Now().UTC().Format(time.RFC3339)})
			b.mu.Lock()
			if previous := b.ends[role]; previous != nil {
				_ = previous.ws.Close()
			}
			b.ends[role], b.sessionUp = end, false
			b.mu.Unlock()
			b.presence(role, true)
		case FramePeerQuery:
			var query peerQueryPayload
			_ = DecodeInto(frame.Payload, &query)
			b.mu.Lock()
			b.pairingID, b.subscribed[role] = query.PairingID, true
			present := b.ends[otherRole(role)] != nil
			b.mu.Unlock()
			b.send(role, end, FramePeer, peerPayload{PairingID: query.PairingID, Connected: present})
		case FramePairBegin, FramePairProof, FramePairConfirm:
			b.pair(end, frame)
		case FrameError:
			b.send(role, end, FrameError, ErrorPayload{Code: "malformed", Detail: "unexpected_frame", Fatal: true})
			b.close(role, "unexpected_frame", ws)
			return
		case FrameCiphertext:
			var ciphertext CiphertextFrame
			_ = DecodeInto(frame.Payload, &ciphertext)
			name, to := b.other(role)
			b.mu.Lock()
			if b.swallow == role {
				b.mu.Unlock()
				continue
			}
			if to == nil || !b.sessionUp {
				queued := 0
				for _, intent := range b.intents {
					if intent.queued {
						queued++
					}
				}
				full := queued >= 64
				if !full {
					b.intents[ciphertext.MessageID] = &standInIntent{sender: role, queued: true, at: time.Now()}
				}
				b.mu.Unlock()
				if full {
					b.send(role, end, FrameError, ErrorPayload{Code: "queue_full", Detail: "delivery intent queue full"})
				} else {
					b.send(role, end, FrameQueued, IDOnlyFrame{PairingID: ciphertext.PairingID, MessageID: ciphertext.MessageID, ExpiresAt: time.Now().Add(b.expiry).UTC().Format(time.RFC3339)})
				}
				continue
			}
			b.intents[ciphertext.MessageID] = &standInIntent{sender: role, at: time.Now()}
			if role == "device" {
				b.forwarded[ciphertext.MessageID] = time.Now()
			}
			b.mu.Unlock()
			b.write(name, to, raw)
		case FramePushRegister:
			// The real broker (server.go:1064): a device registers for itself; an
			// agent's registration ends its connection.
			b.mu.Lock()
			b.registers = append(b.registers, role+" "+string(frame.Payload))
			refuse := b.refusePush
			b.mu.Unlock()
			if role != "device" {
				b.close(role, "invalid push registration", ws)
				return
			}
			if refuse {
				b.send(role, end, FrameError, ErrorPayload{Code: "malformed", Detail: "provider"})
			}
		case FrameResendDeclined:
			// The real broker's handleResendDeclined (server.go:1792): the sender's intent
			// is dropped and the recipient, when connected, told DELIVERY_EXPIRED.
			var declined IDOnlyFrame
			_ = DecodeInto(frame.Payload, &declined)
			b.mu.Lock()
			intent := b.intents[declined.MessageID]
			if intent != nil && intent.sender == role {
				delete(b.intents, declined.MessageID)
			}
			b.mu.Unlock()
			if intent != nil && intent.sender == role {
				b.sendTo(otherRole(role), FrameExpired, declined)
			}
		case FrameAck:
			var ack IDOnlyFrame
			_ = DecodeInto(frame.Payload, &ack)
			b.mu.Lock()
			delete(b.intents, ack.MessageID)
			if sent, ok := b.forwarded[ack.MessageID]; ok && role == "agent" {
				b.acks, b.worstAck = b.acks+1, max(b.worstAck, time.Since(sent))
				delete(b.forwarded, ack.MessageID)
			}
			hold := b.ackHold
			if role == "agent" && hold != nil {
				if b.ackPass > 0 {
					b.ackPass, hold = b.ackPass-1, nil
				}
			} else {
				hold = nil
			}
			b.mu.Unlock()
			if hold != nil {
				<-hold
			}
			if name, to := b.other(role); to != nil {
				b.write(name, to, raw)
			}
		default:
			name, to := b.other(role)
			if to == nil {
				continue
			}
			b.write(name, to, raw)
			if frame.Type != FrameSessionReady {
				continue
			}
			b.mu.Lock()
			b.sessionUp = true
			resend := map[string]string{}
			for id, intent := range b.intents {
				resend[id], intent.queued = intent.sender, false
			}
			pairingID := b.pairingID
			b.mu.Unlock()
			for id, sender := range resend {
				b.sendTo(sender, FrameResend, IDOnlyFrame{PairingID: pairingID, MessageID: id})
			}
		}
	}
}

func newIdentity(t *testing.T) Identity {
	seed, agreement := make([]byte, 32), make([]byte, 32)
	_, _ = rand.Read(seed)
	_, _ = rand.Read(agreement)
	return Identity{SigningSeed: seed, Agreement: agreement}
}

func echo(_, plaintext []byte) []byte { return append([]byte("echo: "), plaintext...) }

// linkThroughStandIn starts a stand-in broker, the PC's agent Client answering through
// handle and a paired DeviceClient, and returns once their session is up; onSession, when
// set, runs inside the device's "session" event.
func linkThroughStandIn(t *testing.T, handle func(_, plaintext []byte) []byte, received func([]byte), onSession ...func(*DeviceClient)) (*standInBroker, *Client, *DeviceClient) {
	t.Helper()
	b := newStandIn(t)
	agent, device := linkThrough(t, b, handle, received, onSession...)
	return b, agent, device
}

func linkThrough(t *testing.T, b *standInBroker, handle func(_, plaintext []byte) []byte, received func([]byte), onSession ...func(*DeviceClient)) (*Client, *DeviceClient) {
	t.Helper()
	address := b.address
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(address), handle)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = agent.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "holding"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent client did not reach holding: %+v", agent.Status())
		}
	}
	device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	ready := make(chan struct{}, 1)
	if err := device.Connect(ctx, Dial(address), received, func(line string) {
		b.deviceEvent(line)
		if strings.HasPrefix(line, "session ") {
			for _, hook := range onSession {
				hook(device)
			}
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

func waitCounters(t *testing.T, device *DeviceClient, want Counters, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); device.Counters() != want; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("counters %+v, want %+v", device.Counters(), want)
		}
	}
}

// CHECK 3: the O1 shape, one message from the device answered by the PC's own client.
func TestDeviceClientRoundTripsThroughTheAgentClient2wo(t *testing.T) {
	replies := make(chan string, 1)
	_, _, device := linkThroughStandIn(t, echo, func(plaintext []byte) { replies <- string(plaintext) })
	if err := device.Send(context.Background(), []byte("hello from the phone")); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replies:
		if reply != "echo: hello from the phone" {
			t.Fatalf("reply %q", reply)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
	}
	waitCounters(t, device, Counters{Sent: 1, Received: 1}, 5*time.Second)
	t.Logf("counters sent/received/resent/unacknowledged: %+v", device.Counters())
}

// CHECK 2, (c): the O1 burst. 256 messages from the device, each answered by the PC, must
// all come back with no connection closed, and the PC's ACK for each must reach the broker
// within 100 ms of the broker forwarding the message. At 4 KiB (O1's size) an unpaced link
// only slows; at 64 KiB the buffers fill and it wedges until a write times out.
func TestABurstNeitherStallsNorClosesTheLink2wo(t *testing.T) {
	for _, size := range []int{4 << 10, 64 << 10} {
		t.Run(strconv.Itoa(size), func(t *testing.T) { burst(t, size) })
	}
}

func burst(t *testing.T, size int) {
	var mu sync.Mutex
	answered := 0
	b, _, device := linkThroughStandIn(t, echo, func([]byte) { mu.Lock(); answered++; mu.Unlock() })
	payload := make([]byte, size)
	started := time.Now()
	for index := 0; index < 256; index++ {
		if err := device.Send(context.Background(), payload); err != nil {
			b.mu.Lock()
			defer b.mu.Unlock()
			t.Fatalf("send %d: %v; stand-in: %s", index, err, strings.Join(b.closes, "; "))
		}
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		done := answered
		mu.Unlock()
		b.mu.Lock()
		closes, acks, worst, holds := strings.Join(b.closes, "; "), b.acks, b.worstAck, b.holds
		b.mu.Unlock()
		if closes != "" || time.Now().After(deadline) {
			t.Fatalf("answered %d of 256, acks %d, holds %d; stand-in: %s", done, acks, holds, closes)
		}
		if done == 256 && acks == 256 {
			t.Logf("256 answered in %s, broker holds %d, worst ACK %s", time.Since(started).Round(time.Millisecond), holds, worst.Round(time.Millisecond))
			// Under -race the PC's reader opens and answers slower than the 200 frames a
			// second the device is paced to, so the ACK then measures that backlog, not a
			// write it waited behind: CI measured 123 ms and 1.5 s at 64 KiB (item 2wp).
			if worst > 100*time.Millisecond && !raceDetector {
				t.Fatalf("worst ACK %s, over 100 ms", worst)
			}
			break
		}
	}
	waitCounters(t, device, Counters{Sent: 256, Received: 256}, 5*time.Second)
}

// Item 2wp: a handler that replies from inside received while all 256 pending slots are
// taken. The agent holds its reader on the first message until the device's pending set
// is full, then answers it; the reply's Send needs the ACKs that follow on the device's
// reader, so it completes only if received does not run there.
func TestASendFromInsideReceivedCompletes2wp(t *testing.T) {
	release, replied := make(chan struct{}), make(chan error, 1)
	var device *DeviceClient
	handle := func(_, plaintext []byte) []byte {
		if string(plaintext) != "first" {
			return nil
		}
		<-release
		return []byte("answer me")
	}
	var b *standInBroker
	b, _, device = linkThroughStandIn(t, handle, func(plaintext []byte) {
		if string(plaintext) == "answer me" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			replied <- device.Send(ctx, []byte("the reply"))
		}
	})
	// The desktop's reader acknowledges while its handler runs (item 309), so the
	// window fills as on a slow link: the broker holds every ACK after the first.
	acks := make(chan struct{})
	b.mu.Lock()
	b.ackHold, b.ackPass = acks, 1
	b.mu.Unlock()
	defer func() {
		select {
		case <-acks:
		default:
			close(acks)
		}
	}()
	for index := 0; index <= deliveryIntentLimit; index++ {
		if err := device.Send(context.Background(), []byte(map[bool]string{true: "first", false: "fill"}[index == 0])); err != nil {
			t.Fatal(err)
		}
	}
	if got := device.Counters().Unacknowledged; got != deliveryIntentLimit {
		t.Fatalf("unacknowledged %d, want %d", got, deliveryIntentLimit)
	}
	close(acks)
	close(release)
	select {
	case err := <-replied:
		if err != nil {
			t.Fatalf("Send from inside received: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Send from inside received did not return")
	}
	waitCounters(t, device, Counters{Sent: deliveryIntentLimit + 2, Received: 1}, 10*time.Second)
}

// Item 2wp: a Send the moment the session exists must reach the agent after SESSION_READY.
// The race detector's scheduling found it: the burst began on the "session" event while
// SESSION_READY was still unsent, and the agent dropped the session on the CIPHERTEXT.
func TestASendOnTheSessionEventFollowsSessionReady2wp(t *testing.T) {
	replies := make(chan string, 1)
	b, agent, _ := linkThroughStandIn(t, echo, func(plaintext []byte) { replies <- string(plaintext) }, func(device *DeviceClient) {
		if err := device.Send(context.Background(), []byte("at once")); err != nil {
			t.Error(err)
		}
	})
	select {
	case reply := <-replies:
		if reply != "echo: at once" {
			t.Fatalf("reply %q", reply)
		}
	case <-time.After(5 * time.Second):
		b.mu.Lock()
		defer b.mu.Unlock()
		t.Fatalf("no reply; agent %+v; stand-in: %s", agent.Status(), strings.Join(b.closes, "; "))
	}
}

// Item 3cy: both ends of a replaced pairing read why it ended, and neither tries again.
func TestAReplacedPairingEndsWithItsReason3cy(t *testing.T) {
	b, agent, device := linkThroughStandIn(t, echo, func([]byte) {})
	closed := make(chan error, 1)
	device.OnClosed(func(err error) { closed <- err })
	waitFor := func(state string) {
		t.Helper()
		for limit := time.Now().Add(5 * time.Second); agent.Status().State != state; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(limit) {
				t.Fatalf("the PC's link is not %q: %+v", state, agent.Status())
			}
		}
	}
	waitFor("phone connected")
	notice := ErrorPayload{Code: PairingReplaced, Detail: "the Free plan holds one phone and PC connection; a new one replaced this"}
	revoked := revokePayload{PairingID: hexID(device.Pairing().PairingID)}
	for _, end := range []string{"device", "agent"} {
		b.sendTo(end, FrameError, notice)
		b.sendTo(end, FrameRevoked, revoked)
	}
	waitFor("not paired")
	if reason := agent.Status().EndedReason; reason != "revoked: "+PairingReplaced {
		t.Fatalf("the PC read %q", reason)
	}
	select {
	case err := <-closed:
		var problem *Problem
		if !errors.As(err, &problem) || problem.Code != "revoked" || problem.Detail != PairingReplaced {
			t.Fatalf("the phone read %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the phone was not told")
	}
}
