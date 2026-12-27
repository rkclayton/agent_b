package broker

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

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
