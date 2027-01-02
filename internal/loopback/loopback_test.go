package loopback

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func gone(t *testing.T, base string) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second)
		if err != nil {
			return true
		}
		_ = conn.Close()
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestOneAnswerEndsTheListener(t *testing.T) {
	listener, err := Listen("/cb", nil, func(values url.Values) string { return "page:" + values.Get("a") })
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	resp, err := http.Get(listener.Base() + "/cb?a=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	values, err := listener.Answer(context.Background())
	if err != nil || values.Get("a") != "1" {
		t.Fatalf("answer %v %v", values, err)
	}
	if !gone(t, listener.Base()) {
		t.Fatal("the listener is still open after its one answer")
	}
}

func TestWrongPathAndOtherChallengeChangeNothing(t *testing.T) {
	pageRuns := 0
	listener, err := Listen("/cb", func(values url.Values) bool { return values.Get("challenge_id") == "one" }, func(url.Values) string { pageRuns++; return "ok" })
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, address := range []string{"/other?a=1", "/cb?challenge_id=two"} {
		resp, err := http.Get(listener.Base() + address)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("%s: status %d", address, resp.StatusCode)
		}
	}
	if pageRuns != 0 {
		t.Fatal("a refused answer ran the page")
	}
	resp, err := http.Get(listener.Base() + "/cb?challenge_id=one")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	values, err := listener.Answer(context.Background())
	if err != nil || values.Get("challenge_id") != "one" || pageRuns != 1 {
		t.Fatalf("the matching answer did not land: %v %v %d", values, err, pageRuns)
	}
}

func TestSecondAnswerChangesNothing(t *testing.T) {
	listener, err := Listen("/cb", nil, func(url.Values) string { return "ok" })
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	first, err := http.Get(listener.Base() + "/cb?a=1")
	if err != nil {
		t.Fatal(err)
	}
	first.Body.Close()
	if _, err := listener.Answer(context.Background()); err != nil {
		t.Fatal(err)
	}
	second, err := http.Get(listener.Base() + "/cb?a=2")
	if err == nil {
		second.Body.Close()
		if second.StatusCode != 404 {
			t.Fatalf("a second answer got %d", second.StatusCode)
		}
	}
	if !gone(t, listener.Base()) {
		t.Fatal("the listener is still open")
	}
}

func TestCloseAndContextEndTheListener(t *testing.T) {
	listener, err := Listen("/cb", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	listener.Close() // any number of times is fine
	if !gone(t, listener.Base()) {
		t.Fatal("Close left the listener open")
	}
	other, err := Listen("/cb", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := other.Answer(ctx); err == nil {
		t.Fatal("Answer waited past a finished context")
	}
	if !gone(t, other.Base()) {
		t.Fatal("the ended listener is still open")
	}
}

func TestBaseIsLoopbackOnly(t *testing.T) {
	listener, err := Listen("/cb", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if !strings.HasPrefix(listener.Base(), "http://127.0.0.1:") {
		t.Fatalf("base %s", listener.Base())
	}
	host, _, err := net.SplitHostPort(strings.TrimPrefix(listener.Base(), "http://"))
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("host %q %v", host, err)
	}
}