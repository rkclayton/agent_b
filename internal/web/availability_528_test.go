package web

import (
	"context"
	"harness/internal/config"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestVisibleAvailabilityFreshness528(t *testing.T) {
	f := newHealthFixture(t, 32768)
	s := newProbeServer(t)
	c := runnableTestConnection("selected")
	c.BaseURL, c.Model = f.server.URL, "beta"
	other := c
	other.ID = "other"
	s.cfg.Connections = []config.Connection{c, other}
	now := time.Unix(100, 0)
	s.checks.Now = func() time.Time { return now }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.StartConnectionHealth(ctx)
	check := func(want int, remaining time.Duration) {
		t.Helper()
		got, err := s.checks.Visible(ctx, &c)
		if err != nil || got != remaining {
			t.Fatalf("remaining=%v err=%v", got, err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.paths) != want {
			t.Fatalf("%d requests want %d", len(f.paths), want)
		}
		for _, path := range f.paths {
			if path != "/v1/models" {
				t.Fatalf("availability fetched %s", path)
			}
		}
	}
	check(1, time.Minute)
	now = now.Add(59 * time.Second)
	s.checks.RealResult(c.ID, true)
	now = now.Add(time.Second)
	check(1, 59*time.Second)
	now = now.Add(59 * time.Second)
	check(2, time.Minute)
	f.mode.Store("down")
	now = now.Add(time.Minute)
	check(3, time.Minute)
	if s.checks.Current(c.ID).Lamp != "alarm" {
		t.Fatal("lost failure")
	}
	now = now.Add(time.Minute)
	f.mode.Store("up")
	check(4, time.Minute)
	if s.checks.Current(c.ID).Lamp != "ready" {
		t.Fatal("selector did not recover")
	}
}

func TestOlderAvailabilityProbeCannotOverwriteAnswer528(t *testing.T) {
	entered, allow := make(chan struct{}), make(chan struct{})
	f := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-allow; http.Error(w, "down", 503) }))
	defer f.Close()
	s := newProbeServer(t)
	c := runnableTestConnection("selected")
	c.BaseURL = f.URL
	s.cfg.Connections = []config.Connection{c}
	done := make(chan error, 2)
	check := func() { _, err := s.checks.Visible(t.Context(), &c); done <- err }
	go check()
	<-entered
	go check()
	s.checks.RealResult(c.ID, true)
	close(allow)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if h := s.checks.Current(c.ID); h.Lamp != "ready" {
		t.Fatalf("late probe changed lamp: %+v", h)
	}
}

func TestAvailabilityDeadlineIncludesSharedProbe761(t *testing.T) {
	entered := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer model.Close()
	s := newProbeServer(t)
	c := runnableTestConnection("selected")
	c.BaseURL = model.URL
	s.cfg.Connections = []config.Connection{c}
	first, cancelFirst := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.checks.Visible(first, &c) }()
	defer func() { cancelFirst(); <-done }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing probe")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "/api/connections/selected/availability", nil)
	result := httptest.NewRecorder()
	s.connection(result, req)
	if result.Code != http.StatusRequestTimeout {
		t.Fatal(result.Code)
	}
}
