package broker

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReconnectSettlesOneRetainedReply(t *testing.T) {
	for _, name := range []string{"replay first", "request first", "late handshake response"} {
		t.Run(name, func(t *testing.T) {
			identity, device, pairing := testPair(t)
			wire := newScriptedBroker(t, identity, device, pairing)
			var executions atomic.Int32
			client := NewClient(identity, pairing, func(context.Context) (Transport, error) { return wire, nil },
				func(_ []byte, request []byte) []byte {
					executions.Add(1)
					return request
				})
			abandoned := make(chan struct{}, 1)
			client.OnSessionEvent(func(event string) {
				if strings.HasPrefix(event, "handshake abandoned:") {
					abandoned <- struct{}{}
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			go func() { _ = client.Run(ctx) }()
			wire.handshake(t)
			waitConnected(t, client)
			oldSession := client.Status().SessionID
			pairingID := hexID(pairing.PairingID)
			request, followup := make([]byte, 16), make([]byte, 16)
			request[15], followup[15] = 1, 2
			wire.sendToAgent(t, request, 0, "initial work")
			if ack := wire.next(t); ack.Type != FrameAck {
				t.Fatalf("initial request ACK = %02x", ack.Type)
			}
			if reply := wire.next(t); reply.Type != FrameCiphertext || wire.openFromAgent(t, reply) != "initial work" {
				t.Fatal("missing initial answer")
			}

			wire.push(FramePeer, peerPayload{PairingID: pairingID, Connected: false})
			if name == "late handshake response" {
				wire.push(FramePeer, peerPayload{PairingID: pairingID, Connected: true})
				first := wire.next(t)
				var opening SessionFrame
				if err := DecodeInto(first.Payload, &opening); first.Type != FrameSessionInit || err != nil {
					t.Fatalf("first replacement handshake: frame=%02x, err=%v", first.Type, err)
				}
				select {
				case <-abandoned:
				case <-ctx.Done():
					t.Fatal("no retry after the unanswered handshake")
				}
				retry := wire.next(t)
				wire.push(FrameSessionResp, SessionFrame{PairingID: pairingID, HandshakeID: opening.HandshakeID})
				wire.answerPeerHandshake(t, retry)
			} else {
				wire.peerHandshake(t)
			}
			waitConnected(t, client)
			currentSession := client.Status().SessionID
			if currentSession == oldSession {
				t.Fatal("phone reconnect kept the old session")
			}
			replay := IDOnlyFrame{PairingID: pairingID, MessageID: hexID(request)}
			if name != "request first" {
				wire.push(FrameResend, replay)
				if reply := wire.next(t); reply.Type != FrameCiphertext || wire.openFromAgent(t, reply) != "initial work" {
					t.Fatal("missing replayed answer")
				}
			}
			wire.sendToAgent(t, request, 0, "initial work")
			if ack := wire.next(t); ack.Type != FrameAck {
				t.Fatalf("retry request ACK = %02x", ack.Type)
			}
			if name == "request first" {
				if reply := wire.next(t); reply.Type != FrameCiphertext || wire.openFromAgent(t, reply) != "initial work" {
					t.Fatal("missing retained answer")
				}
				wire.push(FrameResend, replay)
			}

			// The PONG proves the reader processed the late ACK before pending is inspected.
			wire.push(FrameAck, IDOnlyFrame{PairingID: pairingID, SessionID: oldSession, MessageID: hexID(request)})
			otherPairing := make([]byte, 16)
			otherPairing[0] = pairing.PairingID[0] ^ 1
			wire.push(FrameAck, IDOnlyFrame{PairingID: hexID(otherPairing), SessionID: currentSession, MessageID: hexID(request)})
			wire.push(FramePing, struct{ Token string }{"barrier"})
			var extraReplies int
			for {
				frame := wire.next(t)
				if frame.Type == FramePong {
					break
				}
				if frame.Type == FrameCiphertext {
					extraReplies++
					_ = wire.openFromAgent(t, frame)
				}
			}
			if client.Pending() != 1 {
				t.Error("the previous session's delayed ACK cleared the retained reply")
			}
			// A distinct request is also a barrier for the ordered application worker.
			wire.sendToAgent(t, followup, 1, "follow-up")
			for {
				frame := wire.next(t)
				if frame.Type != FrameCiphertext {
					continue
				}
				if wire.openFromAgent(t, frame) == "follow-up" {
					break
				}
				extraReplies++
			}
			if extraReplies != 0 || executions.Load() != 2 {
				t.Errorf("extra replies = %d, executions including follow-up = %d", extraReplies, executions.Load())
			}
			for _, id := range [][]byte{request, followup} {
				wire.push(FrameAck, IDOnlyFrame{PairingID: pairingID, SessionID: currentSession, MessageID: hexID(id)})
			}
			wire.push(FramePing, struct{ Token string }{"settled"})
			if pong := wire.next(t); pong.Type != FramePong || client.Pending() != 0 || client.Status().Reconnects != 0 {
				t.Fatal("the replacement session did not settle both replies on the original connection")
			}
		})
	}
}

func TestBrokerRedialKeepsAcceptedRequestOrder(t *testing.T) {
	identity, device, pairing := testPair(t)
	first := newScriptedBroker(t, identity, device, pairing)
	second := newScriptedBroker(t, identity, device, pairing)
	dials := make(chan Transport, 2)
	dials <- first
	dials <- second
	entered := make(chan string, 4)
	unblock := make(chan struct{})
	var executions atomic.Int32
	client := NewClient(identity, pairing, func(ctx context.Context) (Transport, error) {
		select {
		case wire := <-dials:
			return wire, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}, func(_ []byte, request []byte) []byte {
		call := executions.Add(1)
		entered <- string(request)
		if call == 1 {
			<-unblock
		}
		return request
	})
	client.wait = func(time.Duration) <-chan time.Time {
		due := make(chan time.Time)
		close(due)
		return due
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defer func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	}()
	go func() { _ = client.Run(ctx) }()
	first.handshake(t)
	request, accepted, followup := make([]byte, 16), make([]byte, 16), make([]byte, 16)
	request[15], accepted[15], followup[15] = 1, 2, 3
	checkAck := func(wire *scriptedBroker) {
		t.Helper()
		if frame := wire.next(t); frame.Type != FrameAck {
			t.Fatalf("expected request ACK, got %02x", frame.Type)
		}
	}
	first.sendToAgent(t, request, 0, "initial")
	checkAck(first)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the first request did not start")
	}
	first.sendToAgent(t, accepted, 1, "accepted before the cut")
	checkAck(first)
	close(first.closed)
	second.handshake(t)
	second.sendToAgent(t, request, 0, "initial")
	checkAck(second)
	second.sendToAgent(t, followup, 1, "follow-up")
	checkAck(second)
	close(unblock)

	pairingID := hexID(pairing.PairingID)
	for _, answer := range []string{"initial", "accepted before the cut", "follow-up"} {
		frame := second.next(t)
		if frame.Type != FrameCiphertext || second.openFromAgent(t, frame) != answer {
			t.Fatalf("expected ordered reply %q on the replacement connection, got %02x", answer, frame.Type)
		}
		var delivery CiphertextFrame
		if err := DecodeInto(frame.Payload, &delivery); err != nil {
			t.Fatal(err)
		}
		second.push(FrameAck, IDOnlyFrame{PairingID: pairingID, SessionID: delivery.SessionID, MessageID: delivery.MessageID})
	}
	second.push(FramePing, struct{ Token string }{"settled"})
	if frame := second.next(t); frame.Type != FramePong || client.Pending() != 0 || executions.Load() != 3 {
		t.Fatalf("the replacement did not settle in order: frame=%02x pending=%d executions=%d", frame.Type, client.Pending(), executions.Load())
	}
}
