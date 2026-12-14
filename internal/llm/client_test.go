package llm

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"harness/internal/config"
)

func TestConnectionTLSUsesSystemTrustAndNamesUnknownAuthority(t *testing.T) {
	if os.Getenv("AGENTB_TLS_MACHINE_STORE_LIVE") != "1" {
		t.Skip("set AGENTB_TLS_MACHINE_STORE_LIVE=1 for the Windows machine-store acceptance")
	}
	trusted, err := (&http.Client{Timeout: 15 * time.Second, Transport: sharedTransport}).Head("https://broker.agentb.app/")
	if err != nil {
		t.Fatalf("machine-store trusted endpoint failed: %v", err)
	}
	trusted.Body.Close()

	untrusted := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	untrusted.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	untrusted.StartTLS()
	defer untrusted.Close()
	_, err = (&http.Client{Timeout: 5 * time.Second, Transport: sharedTransport}).Get(untrusted.URL)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "certificate") || !strings.Contains(strings.ToLower(err.Error()), "unknown authority") {
		t.Fatalf("untrusted chain error=%v", err)
	}
}

func TestChatStreamRejectsMalformedChunk(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {not-json}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	client := New(&config.Connection{BaseURL: server.URL, RequestTimeoutS: 5})
	if _, err := client.ChatStream(context.Background(), Request{}, func(Delta) {}); err == nil || !strings.Contains(err.Error(), "decode chat stream chunk") {
		t.Fatalf("malformed stream error=%v", err)
	}
}

func TestTransportErrorsDistinguishDialFromConnectedDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	dialClient := New(&config.Connection{BaseURL: "http://" + address, RequestTimeoutS: 1})
	if _, _, err := dialClient.DoJSON(context.Background(), http.MethodGet, "/props", nil); TransportKindOf(err) != TransportDial {
		t.Fatalf("dial error kind=%q err=%v", TransportKindOf(err), err)
	}

	connected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	}))
	defer connected.Close()
	connectedClient := New(&config.Connection{BaseURL: connected.URL, RequestTimeoutS: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, _, err := connectedClient.DoJSON(ctx, http.MethodGet, "/props", nil); TransportKindOf(err) != TransportConnected {
		t.Fatalf("connected error kind=%q err=%v", TransportKindOf(err), err)
	}
}

func TestChatStreamRejectsEmptyStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()
	client := New(&config.Connection{BaseURL: server.URL, RequestTimeoutS: 5})
	if _, err := client.ChatStream(context.Background(), Request{}, func(Delta) {}); err == nil || !strings.Contains(err.Error(), "no decodable chunks") {
		t.Fatalf("empty stream error=%v", err)
	}
}

func TestReadBoundedRejectsTruncation(t *testing.T) {
	if raw, err := readBounded(strings.NewReader("123456"), 5); err == nil || raw != nil {
		t.Fatalf("oversize body raw=%q err=%v", raw, err)
	}
	if raw, err := readBounded(strings.NewReader("12345"), 5); err != nil || string(raw) != "12345" {
		t.Fatalf("at-limit body raw=%q err=%v", raw, err)
	}
}

// Item 381, the three stand-ins of its W0: what ends a first attempt that gets no answer.
func TestWhatEndsAFirstAttemptWithNoAnswer381(t *testing.T) {
	answer := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}
	request := Request{Messages: []Message{{Role: RoleUser, Content: "hello"}}}

	// 1. Accepts and never answers: our own request timeout ends it, as "timeout".
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body); <-r.Context().Done() }))
	defer silent.Close()
	started := time.Now()
	_, err := New(&config.Connection{BaseURL: silent.URL, RequestTimeoutS: 2}).ChatStream(context.Background(), request, func(Delta) {})
	var transport *TransportError
	if !errors.As(err, &transport) || transport.Cause() != "timeout" || transport.Kind != TransportConnected || time.Since(started) > 4*time.Second || transport.WaitMS < 1900 {
		t.Fatalf("silent server: %v %+v", err, transport)
	}

	// 2. Drops a kept-alive connection while it is idle: the next request goes out on a fresh
	// connection and is answered at once.
	var conns []net.Conn
	dropper := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w) }))
	dropper.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateIdle {
			conns = append(conns, conn)
		}
	}
	dropper.Start()
	defer dropper.Close()
	client := New(&config.Connection{BaseURL: dropper.URL, RequestTimeoutS: 30})
	if _, err := client.ChatStream(context.Background(), request, func(Delta) {}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	for _, conn := range conns {
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0) // closed with a reset, as a far end that forgot it
		}
		_ = conn.Close()
	}
	started = time.Now()
	if _, err := client.ChatStream(context.Background(), request, func(Delta) {}); err != nil || time.Since(started) > 2*time.Second {
		t.Fatalf("after a dropped idle connection: %v in %s", err, time.Since(started))
	}

	// 3. Answers slowly: it is waited for.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(3 * time.Second); answer(w) }))
	defer slow.Close()
	if response, err := New(&config.Connection{BaseURL: slow.URL, RequestTimeoutS: 30}).ChatStream(context.Background(), request, func(Delta) {}); err != nil || response.Content != "hi" {
		t.Fatalf("slow server: %v %q", err, response.Content)
	}
}

func TestTransportCauseWords381(t *testing.T) {
	for err, want := range map[error]string{
		context.Canceled: "canceled", context.DeadlineExceeded: "timeout", io.EOF: "closed",
		&net.OpError{Op: "read", Err: syscall.Errno(10054)}: "reset", &net.OpError{Op: "dial", Err: syscall.Errno(10061)}: "refused",
		errors.New("anything"): "other",
	} {
		if got := (&TransportError{Err: err}).Cause(); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
}
