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

// rel-1.73.15: the person's three words for how the phone is connected — local on the
// same network, direct straight to the PC, relay through the server. The wire word lan
// becomes local at this boundary; direct and relay stay; any other word passes through
// unchanged for the page to hide.
func TestPhoneRouteWordsForPeople(t *testing.T) {
	client := &BrokerClient{}
	client.lan.plan.Plan = "paid"
	for wire, want := range map[string]string{broker.RouteLAN: "local", broker.RouteDirect: "direct", broker.RouteRelay: "relay", "odd": "odd"} {
		if got := client.shownRoute(broker.Status{State: "phone connected", Route: wire}).Route; got != want {
			t.Errorf("wire %q shows %q, want %q", wire, got, want)
		}
	}
}
