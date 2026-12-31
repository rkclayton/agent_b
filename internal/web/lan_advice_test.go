package web

import (
	"context"
	"errors"
	"harness/internal/broker"
	"harness/internal/credential"
	"net"
	"testing"
)

func TestNearbyPhoneAdvice801(t *testing.T) {
	for _, tc := range []struct{ initial, scope, category, want, blocked string }{
		{"new", "blocked", "Private", "new", "firewall"},
		{"", "deny", "Private", "existing", "firewall"},
		{"", "private_domain", "Public", "existing", "public_network"},
		{"", "private_domain", "Private", "", ""},
		{"", "any", "Public", "", ""},
		{"", "policy", "Public", "", "firewall"},
		{"", "shielded", "Private", "", "firewall"},
	} {
		t.Run(tc.scope+tc.category, func(t *testing.T) {
			client, pairing := ticketedPC(t, newTicketServer(t))
			store, err := credential.NewPairingStore(t.TempDir(), "broker-pairing")
			if err != nil {
				t.Fatal(err)
			}
			pairing.LANAdvice = tc.initial
			client.pairingStore = store
			client.pairing = &pairing
			client.client = &broker.Client{}
			l := &client.lan
			l.session = t.Context()
			defer client.closeLANLocked()
			near, local, failed := false, false, false
			l.evidence = func() (bool, bool, bool) { return near, local, failed }
			l.listen = func(network, _ string) (net.Listener, error) { return net.Listen(network, "127.0.0.1:0") }
			scope := tc.scope
			var profileErr error
			l.rules = func(string) (string, error) { return scope, nil }
			cancelled := true
			client.EnableLAN(func() (bool, error) { return false, nil }, func() error {
				if cancelled {
					return errors.New("Windows permission was not given")
				}
				scope = "any"
				return nil
			}, nil, func(context.Context) (string, error) {
				if profileErr != nil {
					return "", profileErr
				}
				return tc.category, nil
			})
			client.refreshLANLocked(true)
			if l.blockWord != "" || client.lanAdviceLocked() != "" || tc.category == "Public" && l.listener != nil {
				t.Fatal("advice, word or Public port when away")
			}
			near = true
			client.refreshLANLocked(false)
			if l.blockWord != tc.blocked || client.lanAdviceLocked() != tc.want {
				t.Fatalf("word %q advice %q", l.blockWord, client.lanAdviceLocked())
			}
			if tc.want != "" {
				if l.listener != nil {
					t.Fatal("port open before consent")
				}
				if kind, err := client.claimLANAdvice(); kind != tc.want || err != nil {
					t.Fatalf("claim %q %v", kind, err)
				}
				reloaded, _, err := readBrokerPairingState(store)
				if err != nil || reloaded == nil {
					t.Fatalf("reload pairing %v", err)
				}
				client.pairing = reloaded
				if kind, err := client.claimLANAdvice(); kind != "" || err != nil {
					t.Fatal("Not now did not last")
				}
				if err := client.AllowLAN(); err == nil || l.listener != nil || l.blockWord == "" {
					t.Fatal("cancelled permission changed grant")
				}
				cancelled = false
				if err := client.AllowLAN(); err != nil {
					t.Fatal(err)
				}
			} else if tc.blocked != "" {
				if err := client.AllowLAN(); err == nil || l.listener != nil {
					t.Fatal("policy ignored")
				}
				return
			}
			if l.listener == nil || l.state != lanOn || l.blockWord != "" {
				t.Fatal("missing listener or stale word")
			}
			addr := l.listener.Addr().String()
			profileErr = errors.New("profile unavailable")
			failed = true
			client.refreshLANLocked(true)
			if l.category != tc.category || l.state != "unreachable" || client.lanAdviceLocked() != "" {
				t.Fatal("failed to retain profile or distinguish unreachable")
			}
			local = true
			client.refreshLANLocked(false)
			if client.shownRoute(broker.Status{Route: broker.RouteDirect}).Route != "local" || client.shownRoute(broker.Status{Route: broker.RouteLAN}).Route != "local" {
				t.Fatal("local route missing")
			}
			near, local, failed = false, false, false
			client.refreshLANLocked(false)
			if tc.category == "Public" {
				if l.listener != nil {
					t.Fatal("port left open")
				}
				if conn, err := net.Dial("tcp", addr); err == nil {
					conn.Close()
					t.Fatal("Public listener still reachable")
				}
			} else if l.listener == nil {
				t.Fatal("Private listener closed")
			}
		})
	}
}
func TestNoLANAdviceOutsideWindows801(t *testing.T) {
	c := &BrokerClient{pairing: &broker.Pairing{}, lan: brokerLAN{blockWord: "firewall", state: lanBlocked}}
	if c.lanAdviceLocked() != "" {
		t.Fatal("unexpected advice")
	}
}
