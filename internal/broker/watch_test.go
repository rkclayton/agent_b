package broker

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestWatchDirectSession(t *testing.T) {
	request := []byte(`{"v":1,"kind":"request","id":"w","route":"screen.watch","body":{"action":"start","display":1}}`)
	if ans, ok := directRouteRequiredAnswer(request); !ok || !bytes.Contains(ans, []byte(DirectRouteRequired)) || WaitsForDirect(request) {
		t.Fatal("Watch must refuse immediately without holding a start")
	}
	p := newLANPair(t, unreachable)
	p.device.SetLAN([]string{p.address}, nil)
	p.connect(t, unreachable)
	waitRoute(t, p.agent, p.device, RouteLAN, 2*time.Second)
	p.say(t, "ready")
	ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
	defer cancel()
	link := p.agent.WatchLink(ctx)
	data := []byte(`{"v":1,"kind":"screen.watch","seq":1}`)
	if err := link.Send(ctx, [][]byte{data}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-p.replies:
		if got != string(data) {
			t.Fatal("corrupt picture")
		}
	case <-ctx.Done():
		t.Fatal("no picture")
	}
	cancel()
	if link.Current() || link.Send(p.ctx, [][]byte{data}) != ErrDirectRouteRequired {
		t.Fatal("stale link")
	}
}
