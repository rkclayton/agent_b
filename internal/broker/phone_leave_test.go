package broker

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// The byte pacer can already have taken a data frame out of the channel
// when the phone leaves. It still belongs to the ended session.
func TestLeavingPhoneDiscardsPacedData(t *testing.T) {
	received := make(chan int, 4)
	server := httptest.NewServer(websocket.Handler(func(c *websocket.Conn) {
		for {
			var data []byte
			if err := websocket.Message.Receive(c, &data); err != nil {
				return
			}
			received <- len(data)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	conn, err := Dial(server.URL)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(1000, "done")
	s := conn.(*socketTransport)
	payload := make([]byte, SendByteRate*3/4)
	payload[1] = FrameCiphertext
	read := func() int {
		select {
		case n := <-received:
			return n
		case <-ctx.Done():
			t.Fatal("no delivery")
			return 0
		}
	}
	for range 2 {
		if err := s.SendFor(s.Generation(), payload); err != nil {
			t.Fatal(err)
		}
	}
	if read() != len(payload) {
		t.Fatal("missing first frame")
	}
	for len(s.data) > 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	dropped := s.DropData()
	if err := s.Send([]byte{1, FramePeerQuery}); err != nil {
		t.Fatal(err)
	}
	next := read()
	if len(dropped) != 1 || next != 2 {
		t.Fatalf("returned %d unsent frames, next write %d bytes", len(dropped), next)
	}
}

// A stream part is confirmed only once. A PEER departure during a run
// retires the phone's session without ending the broker connection.
func TestPhoneLeavesDuringStream(t *testing.T) {
	pc, mobile, pair := testPair(t)
	server := newScriptedBroker(t, pc, mobile, pair)
	var dials, acks atomic.Int64
	client := NewClient(pc, pair, func(context.Context) (Transport, error) { dials.Add(1); return server, nil }, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = client.Run(ctx) }()
	defer func() { cancel(); <-done }()
	server.handshake(t)
	waitConnected(t, client)
	send := func() IDOnlyFrame {
		if err := client.DeliverWithAck(ctx, []byte("stream part"), func() { acks.Add(1) }); err != nil {
			t.Fatal(err)
		}
		f := server.next(t)
		var sent CiphertextFrame
		if f.Type != FrameCiphertext || DecodeInto(f.Payload, &sent) != nil {
			t.Fatal("missing stream part")
		}
		return IDOnlyFrame{PairingID: sent.PairingID, SessionID: sent.SessionID, MessageID: sent.MessageID}
	}
	first := send()
	stale := first
	stale.SessionID = "wrong"
	client.acknowledge(stale)
	if acks.Load() != 0 {
		t.Fatal("a stale ACK advanced the stream")
	}
	client.acknowledge(first)
	client.acknowledge(first)
	send()
	server.push(FramePeer, peerPayload{PairingID: hexID(pair.PairingID), Connected: false})
	for deadline := time.Now().Add(3 * time.Second); client.Status().State != "holding"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("link did not return to holding")
		}
	}
	if err := client.Deliver([]byte("late")); err == nil {
		t.Fatal("sent after departure")
	}
	server.peerHandshake(t)
	waitConnected(t, client)
	if dials.Load() != 1 || acks.Load() != 1 {
		t.Fatalf("dials=%d ACKs=%d", dials.Load(), acks.Load())
	}
}
