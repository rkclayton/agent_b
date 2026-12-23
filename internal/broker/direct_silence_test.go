package broker

import (
	"context"
	"os"
	"testing"
	"time"

	"harness/internal/direct"
)

func TestPinnedDirectSessionHoldsTenMinutes35r(t *testing.T) {
	if os.Getenv("AGENTB_LONG_PHONE_WAIT") == "" {
		t.Skip("set AGENTB_LONG_PHONE_WAIT to run with production keepalive timing")
	}
	standIn := newStandIn(t)
	standIn.deadline = 12 * time.Minute
	replies := make(chan string, 4)
	agent, phone := linkDirectVia(t, standIn, Dial(standIn.address), true, true, echoPrefix, func(value []byte) { replies <- string(value) })
	waitRoute(t, agent, phone, "direct", 10*time.Second)
	roundTrip(t, phone, replies, "before silence")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		heartbeat := time.NewTicker(30 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeat.C:
				for _, role := range []string{"agent", "device"} {
					standIn.sendTo(role, FramePing, map[string]string{"token": "fixture-ping"})
				}
			}
		}
	}()
	session := agent.Status().SessionID
	agent.mu.Lock()
	pcRoute := agent.directNow.route
	agent.mu.Unlock()
	phone.mu.Lock()
	phoneRoute := phone.directNow.route
	phone.mu.Unlock()
	endpoint := func(route *routeTransport) *direct.Endpoint {
		route.mu.Lock()
		defer route.mu.Unlock()
		return route.endpoint.(*direct.Endpoint)
	}
	pc, mobile := endpoint(pcRoute), endpoint(phoneRoute)
	start := time.Now()
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	check := time.NewTicker(10 * time.Second)
	defer check.Stop()
	verify := func() {
		t.Helper()
		if agent.Route() != "direct" || phone.Route() != "direct" || agent.Status().SessionID != session || endpoint(pcRoute) != pc || endpoint(phoneRoute) != mobile {
			t.Fatalf("direct session changed after %s", time.Since(start).Round(time.Second))
		}
	}
	for {
		select {
		case <-check.C:
			verify()
		case <-timer.C:
			verify()
			a, b := pc.Keepalives()
			c, d := mobile.Keepalives()
			t.Logf("direct and the secure session held %s with zero application traffic; PC sent/heard %d/%d and phone sent/heard %d/%d", time.Since(start).Round(time.Second), a, b, c, d)
			if a < 35 || b < 35 || c < 35 || d < 35 {
				t.Fatal("fewer than 35 keepalives on a production clock")
			}
			roundTrip(t, phone, replies, "after silence")
			return
		}
	}
}
