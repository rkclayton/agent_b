package broker

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancelInterruptsStalledWebSocketUpgrade(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Dial("ws://" + listener.Addr().String())(ctx)
		done <- err
	}()
	_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	var request [1]byte
	if _, err := connection.Read(request[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stalled upgrade returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not interrupt the stalled upgrade")
	}
}

func TestWebSocketCloseReplacedStopsBrokerRedial(t *testing.T) {
	var dials atomic.Int32
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		connection, stream, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		accept := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		if _, err := fmt.Fprintf(stream, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(accept[:])); err != nil {
			t.Error(err)
			return
		}
		// Server close frame containing the application status code 4001.
		if _, err := stream.Write([]byte{0x88, 2, 0x0f, 0xa1}); err != nil {
			t.Error(err)
			return
		}
		if err := stream.Flush(); err != nil {
			t.Error(err)
			return
		}
		<-finished
	}))
	defer server.Close()
	defer close(finished)
	agent, _, pairing := testPair(t)
	client := NewClient(agent, pairing, Dial(server.URL), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := client.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if dials.Load() != 1 || client.Status().EndedReason != "connection_replaced: a newer connection for this key" {
		t.Fatalf("dial count %d, ended reason %q", dials.Load(), client.Status().EndedReason)
	}
}
