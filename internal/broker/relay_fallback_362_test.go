package broker

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectLossKeepsTheRelayAndDeliveryOrder362(t *testing.T) {
	for _, role := range []string{"device", "agent"} {
		t.Run(role, func(t *testing.T) {
			every, loss := routeKeepaliveEvery.Swap(int64(100*time.Millisecond)), routeLossAfter.Swap(int64(1200*time.Millisecond))
			t.Cleanup(func() { routeKeepaliveEvery.Store(every); routeLossAfter.Store(loss) })
			b := newStandIn(t)
			b.deadline = time.Minute
			in, out := make(chan string, 8), make(chan string, 8)
			var starts atomic.Int32
			agent, phone := linkDirectVia(t, b, Dial(b.address), true, true, func(_, unit []byte) []byte {
				if !strings.Contains(string(unit), `"direct.hello"`) {
					in <- string(unit)
				}
				return nil
			}, func(unit []byte) { out <- string(unit) }, func(c *Client) { c.OnConnected(func(ctx context.Context) { starts.Add(1); <-ctx.Done() }) })
			waitRoute(t, agent, phone, RouteDirect, 10*time.Second)
			agent.mu.Lock()
			pc := agent.directNow.route
			agent.mu.Unlock()
			phone.mu.Lock()
			mobile := phone.directNow.route
			phone.mu.Unlock()
			pcBroker, mobileBroker := pc.currentBroker(), mobile.currentBroker()
			failed := mobile
			if role == "agent" {
				failed = pc
			}
			fallen := make(chan error, 1)
			phone.OnClosed(func(err error) { fallen <- err })
			failed.mu.Lock()
			endpoint := failed.endpoint
			failed.mu.Unlock()
			_ = endpoint.Close()
			started := time.Now()
			for _, label := range []string{"first", "second"} {
				_ = phone.Send(t.Context(), []byte("up "+label))
				_ = agent.Deliver([]byte("down " + label))
			}
			deadline := time.After(7 * time.Second)
			for _, check := range []struct {
				stream <-chan string
				want   string
			}{{in, "up first"}, {in, "up second"}, {out, "down first"}, {out, "down second"}} {
				select {
				case got := <-check.stream:
					if got != check.want {
						t.Fatalf("got %q, want %q", got, check.want)
					}
				case err := <-fallen:
					t.Fatalf("held relay closed after %s: %v", time.Since(started), err)
				case <-deadline:
					t.Fatalf("no %q after %s", check.want, time.Since(started))
				}
			}
			t.Logf("four units delivered after %s", time.Since(started).Round(time.Millisecond))
			select {
			case got := <-in:
				t.Fatalf("duplicate upstream: %s", got)
			case got := <-out:
				t.Fatalf("duplicate downstream: %s", got)
			case err := <-fallen:
				t.Fatal(err)
			case <-time.After(300 * time.Millisecond):
			}
			if pc.currentBroker() != pcBroker || mobile.currentBroker() != mobileBroker || starts.Load() != 1 || b.count("agent 0x03", b.frames) != 1 || b.count("device 0x03", b.frames) != 1 {
				t.Fatalf("fallback reopened a link or restarted application delivery (starts=%d)", starts.Load())
			}
		})
	}
}

func TestDirectAndRelayLossStillClosesTheDeviceLink362(t *testing.T) {
	b := newStandIn(t)
	b.deadline = time.Minute
	agent, phone := linkDirect(t, b, true, true, echoPrefix, func([]byte) {})
	waitRoute(t, agent, phone, RouteDirect, 10*time.Second)
	phone.mu.Lock()
	route := phone.directNow.route
	phone.mu.Unlock()
	closed := make(chan error, 1)
	phone.OnClosed(func(err error) { closed <- err })
	route.mu.Lock()
	endpoint := route.endpoint
	route.mu.Unlock()
	_ = endpoint.Close()
	b.cut("device")
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("relay loss had no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device held a disconnected relay")
	}
}

func TestDirectOnlyUnitWaitsAcrossRelayRecovery362(t *testing.T) {
	every, loss := routeKeepaliveEvery.Swap(int64(100*time.Millisecond)), routeLossAfter.Swap(int64(1200*time.Millisecond))
	t.Cleanup(func() { routeKeepaliveEvery.Store(every); routeLossAfter.Store(loss) })
	b := newStandIn(t)
	b.deadline = time.Minute
	got := make(chan int, 4)
	agent, phone := linkDirect(t, b, true, true, func(_, unit []byte) []byte {
		if strings.Contains(string(unit), `"kind":"part"`) {
			got <- len(unit)
		}
		return nil
	}, func([]byte) {})
	waitRoute(t, agent, phone, RouteDirect, 10*time.Second)
	phone.mu.Lock()
	route := phone.directNow.route
	phone.mu.Unlock()
	payload := []byte(`{"kind":"part","data":"` + strings.Repeat("x", 128<<10) + `"}`)
	handle := make(chan *DeviceDelivery, 1)
	phone.OnRoute(func(newRoute string) {
		if newRoute == RouteRelay {
			delivery, err := phone.SendWithHandle(t.Context(), payload)
			if !errors.Is(err, ErrDirectRouteRequired) || delivery == nil || phone.Held() != 1 {
				t.Errorf("bulk did not wait for the direct route: %v", err)
			}
			handle <- delivery
		}
	})
	route.mu.Lock()
	endpoint := route.endpoint
	route.mu.Unlock()
	_ = endpoint.Close()
	select {
	case delivery := <-handle:
		if delivery == nil {
			t.FailNow()
		}
		select {
		case <-delivery.Done():
			if delivery.Outcome() != "delivered" {
				t.Fatal(delivery.Outcome())
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the new direct route did not deliver the held transfer")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the device did not report returning to relay")
	}
	waitRoute(t, agent, phone, RouteDirect, 10*time.Second)
	select {
	case size := <-got:
		if size != len(payload) {
			t.Fatalf("the held unit arrived with %d bytes", size)
		}
	case <-time.After(time.Second):
		t.Fatal("delivery was acknowledged without reaching the application")
	}
}
