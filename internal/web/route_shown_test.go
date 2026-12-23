package web

import (
	"testing"

	"harness/internal/broker"
)

// Operator, 2026-12-23: "no need to show relay ever for a free user".
func TestTheRelayIsNamedOnlyOnPro(t *testing.T) {
	for plan, want := range map[string]string{"paid": "relay", "free": "", "": ""} {
		client := &BrokerClient{}
		client.lan.plan.Plan = plan
		if got := client.shownRoute(broker.Status{State: "phone connected", Route: broker.RouteRelay}); got.Route != want || got.State != "phone connected" || got.Settling {
			t.Errorf("plan %q shows %+v", plan, got)
		}
		if got := client.shownRoute(broker.Status{State: "phone connected", Route: broker.RouteDirect}); got.Route != broker.RouteDirect {
			t.Errorf("plan %q hides a direct route", plan)
		}
	}
}
