package broker

import (
	"testing"
	"time"
)

// Operator, 2026-12-23: the indicator is sampled through a whole connect. A link that settles
// on a direct route never says relay; one whose direct attempt fails says it only at the end.
func TestTheRouteIsNamedOnlyWhenItHasSettled(t *testing.T) {
	for _, tc := range []struct {
		name    string
		blocked bool
		want    string
	}{{"direct", false, RouteDirect}, {"direct blocked", true, RouteRelay}} {
		t.Run(tc.name, func(t *testing.T) {
			b := newStandIn(t)
			b.mu.Lock()
			b.lose = map[string]bool{"device 0x51": tc.blocked} // the phone's answer
			b.deadline = 30 * time.Second
			b.mu.Unlock()
			handler := &recordingHandler{}
			seen := []string{}
			agent, device := linkDirect(t, b, true, true, handler.handle, func([]byte) {})
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
				status := agent.Status()
				word := status.Route
				if status.State == "phone connected" && status.Settling != (word == "") {
					t.Fatalf("status=%+v", status)
				}
				if status.State == "phone connected" && status.Settling {
					word = "connecting"
				}
				if word != "" && (len(seen) == 0 || seen[len(seen)-1] != word) {
					seen = append(seen, word)
				}
				if word == tc.want {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("shown %v; the PC is on %s and the phone on %s", seen, agent.Route(), device.Route())
				}
			}
			for _, word := range seen[:len(seen)-1] {
				if word != "connecting" {
					t.Fatalf("shown %v", seen)
				}
			}
		})
	}
}

func TestAPhoneOnTheRelayStaysNamedWhileALaterAttemptRuns(t *testing.T) {
	now := time.Unix(1000, 0)
	client := &Client{directOn: true, now: func() time.Time { return now }}
	client.setState("phone connected", nil)
	shown := func(want string) {
		t.Helper()
		if got := client.Status(); got.Route != want || got.Settling != (want == "") {
			t.Fatalf("shown %q settling=%t, want %q", got.Route, got.Settling, want)
		}
	}
	shown("") // no direct.hello yet
	now = now.Add(time.Hour)
	shown(RouteRelay) // a phone that never says it
	client.directNow = &directState{decided: make(chan struct{})}
	shown(RouteRelay) // a later attempt
	client.setState("holding", nil)
	client.setState("phone connected", nil)
	shown("")
}
