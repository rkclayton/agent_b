package web

import (
	"context"
	"harness/internal/broker"
	"harness/internal/hostplatform"
	"sync/atomic"
	"testing"
	"time"
)

type watchFixture struct {
	direct atomic.Bool
	frames chan []byte
	closed atomic.Bool
}

func (w *watchFixture) Current() bool                    { return w.direct.Load() }
func (w *watchFixture) Budget() int                      { return 1 << 20 }
func (w *watchFixture) Dimensions() (int, int)           { return 1920, 1080 }
func (w *watchFixture) Close()                           { w.closed.Store(true) }
func (w *watchFixture) Next(int64, bool) ([]byte, error) { return []byte{0, 0, 0, 1, 0x65}, nil }
func (w *watchFixture) Send(ctx context.Context, parts [][]byte) error {
	select {
	case w.frames <- parts[0]:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func TestWatchScopeAndIndicator(t *testing.T) {
	f := newPhoneAccessFixture(t)
	w := &watchFixture{frames: make(chan []byte, 4)}
	f.stream.watchLink = func() watchTransport { return w }
	f.server.watch.open = func(int) (hostplatform.ScreenWatch, error) { return w, nil }
	f.server.pocketDesktopOps = &pocketDesktopOps{screenAvailable: func() bool { return true }, readScreen: func(int) (hostplatform.PocketScreen, error) { return hostplatform.PocketScreen{Width: 11}, nil }}
	start := map[string]any{"action": "start", "display": 1}
	f.stream.pocketPaid = func() bool { return false }
	f.request("screen.watch", start, 403)
	f.stream.pocketPaid = func() bool { return true }
	if f.request("screen.watch", start, 409)["error"] != broker.DirectRouteRequired {
		t.Fatal("relay")
	}
	w.direct.Store(true)
	f.request("screen.look", map[string]any{}, 200)
	f.requestID("first", "screen.watch", start, 200)
	if !f.server.watch.visible.Load() {
		t.Fatal("eye missing")
	}
	if f.request("screen.watch", start, 409)["error"] != "another_phone_is_watching" {
		t.Fatal("second watcher")
	}
	f.request("screen.watch", map[string]any{"action": "keep", "stream": "first"}, 200)
	select {
	case <-w.frames:
	case <-time.After(time.Second):
		t.Fatal("first watcher lost")
	}
	f.server.watch.mu.Lock()
	done := f.server.watch.active.done
	f.server.watch.mu.Unlock()
	w.direct.Store(false)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("kept watching")
	}
	if !w.closed.Load() || f.server.watch.visible.Load() {
		t.Fatal("indicator or encoder leak")
	}
	w.direct.Store(true)
	f.requestID("again", "screen.watch", start, 200)
	f.request("screen.watch", map[string]any{"action": "stop", "stream": "again"}, 200)
	if f.server.watch.visible.Load() {
		t.Fatal("eye after stop")
	}
	f.server.watch.open = func(int) (hostplatform.ScreenWatch, error) { return nil, hostplatform.ErrNoEncoder }
	if f.request("screen.watch", start, 409)["error"] != "no_encoder" {
		t.Fatal("missing encoder")
	}
	f.request("screen.look", map[string]any{}, 200)
}
