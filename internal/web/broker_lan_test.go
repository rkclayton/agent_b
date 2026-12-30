package web

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/broker"
)

// ticketServer signs as the server does, or answers refuse.
type ticketServer struct {
	*httptest.Server
	mu      sync.Mutex
	refuse  string
	expires time.Duration
	plan    string               // "paid" when empty
	asked   func(completes bool) // each ticket request
	key     ed25519.PrivateKey
}

func newTicketServer(t *testing.T) *ticketServer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &ticketServer{key: key, expires: 7 * 24 * time.Hour}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent map[string]any
		_ = json.NewDecoder(r.Body).Decode(&sent)
		body := map[string]string{}
		for name, value := range sent {
			body[name], _ = value.(string)
		}
		if s.asked != nil && strings.HasSuffix(r.URL.Path, "/ticket") {
			s.asked(sent["completes"] == true)
		}
		s.mu.Lock()
		refuse, expires := s.refuse, s.expires
		s.mu.Unlock()
		if refuse != "" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refuse})
			return
		}
		signing, _ := base64.RawURLEncoding.DecodeString(body["ed25519_public"])
		agreement, _ := base64.RawURLEncoding.DecodeString(body["x25519_public"])
		own := hex.EncodeToString(broker.KeyIDFor(signing, agreement))
		payload := map[string]any{"issued_at": time.Now().UTC().Format(time.RFC3339), "expires_at": time.Now().Add(expires).UTC().Format(time.RFC3339)}
		domain, name := "agentb/plan-token/v1", "token"
		if strings.HasSuffix(r.URL.Path, "/ticket") {
			domain, name = "agentb/pair-ticket/v1", "ticket"
			payload["agent_key_id"], payload["device_key_id"] = own, body["peer_key_id"]
		} else {
			payload["key_id"], payload["plan"] = own, cmp.Or(s.plan, "paid")
		}
		kid := sha256.Sum256(s.key.Public().(ed25519.PublicKey))
		payload["v"], payload["kid"] = 1, hex.EncodeToString(kid[:4])
		raw, _ := json.Marshal(payload)
		mark := ed25519.Sign(s.key, append([]byte(domain+"\x00"), raw...))
		_ = json.NewEncoder(w).Encode(map[string]string{name: base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mark)})
	}))
	t.Cleanup(s.Close)
	return s
}

func ticketedPC(t *testing.T, server *ticketServer) (*BrokerClient, broker.Pairing) {
	t.Helper()
	client, err := NewBrokerClient("ws://127.0.0.1:1/v1/connect")
	if err != nil {
		t.Fatal(err)
	}
	client.lan.ticketURL = server.URL
	client.lan.ticketKey = base64.RawURLEncoding.EncodeToString(server.key.Public().(ed25519.PublicKey))
	phone := broker.Identity{SigningSeed: make([]byte, 32), Agreement: make([]byte, 32)}
	_, _ = rand.Read(phone.SigningSeed)
	_, _ = rand.Read(phone.Agreement)
	return client, broker.Pairing{PairingID: make([]byte, 16), DeviceKeyID: phone.KeyID(), DeviceSigning: phone.SigningPublic(), DeviceAgreement: phone.AgreementPublic()}
}

// A new pairing is kept only with the server's ticket for this pair.
func TestANewPairingNeedsTheServersTicket3ct(t *testing.T) {
	server := newTicketServer(t)
	client, pairing := ticketedPC(t, server)
	if err := client.acceptPairing(pairing); err != nil {
		t.Fatal(err)
	}
	if client.lan.plan.Plan != "paid" {
		t.Fatal("no plan token was kept")
	}
	server.mu.Lock()
	server.refuse = "free_plan_limit"
	server.mu.Unlock()
	if err := client.acceptPairing(pairing); err == nil || !strings.Contains(err.Error(), "Free holds one phone") {
		t.Fatalf("a refused ticket gave %v", err)
	}
	client.lan.ticketKey = broker.ServerTicketKey
	server.mu.Lock()
	server.refuse = ""
	server.mu.Unlock()
	if client.acceptPairing(pairing) == nil {
		t.Fatal("a ticket signed by another key was accepted")
	}
}

// An expired plan token pauses the pairing and a renewal lifts it; a PC that never had a
// token, and one that cannot reach the server while its token is good, both go on.
func TestAnExpiredPlanPausesThePCsPairing3ct(t *testing.T) {
	server := newTicketServer(t)
	client, pairing := ticketedPC(t, server)
	client.pairing, client.device = &pairing, "phone"
	host, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	client.server = host
	if client.applyPlan() {
		t.Fatal("a PC that never had a plan token was paused")
	}
	client.mu.Lock()
	running := client.client != nil
	client.lan.plan = broker.PlanToken{Plan: "paid", IssuedAt: time.Now().Add(-8 * 24 * time.Hour), Expires: time.Now().Add(-24 * time.Hour)}
	client.mu.Unlock()
	if !running {
		t.Fatal("the paired session was not started")
	}
	if !client.applyPlan() {
		t.Fatal("an expired plan token did not pause the pairing")
	}
	if status := client.Status(); status.State != pausedState || !strings.Contains(status.LastError, "Offline too long") || status.PairedDevice != "phone" {
		t.Fatalf("paused shows %+v", status)
	}
	if err := client.renewPlan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if client.applyPlan() || client.Status().State == pausedState {
		t.Fatal("a renewed plan token did not lift the pause")
	}
	client.mu.Lock()
	client.stopSessionLocked()
	client.mu.Unlock()
}

// Without the firewall's permission nothing listens, and Allow turns it on.
func TestTheLANListensOnlyWhenAllowed3ct(t *testing.T) {
	client, pairing := ticketedPC(t, newTicketServer(t))
	client.pairing = &pairing
	host, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	client.server = host
	allowed := false
	client.EnableLAN(func() (bool, error) { return allowed, nil }, func() error { return errors.New("Windows permission was not given") }, nil, nil)
	client.startSession(pairing)
	defer func() {
		client.mu.Lock()
		client.stopSessionLocked()
		client.mu.Unlock()
	}()
	if client.lanStatus() != "blocked" || client.lan.listener != nil {
		t.Fatalf("listening without permission: %q", client.lanStatus())
	}
	if err := client.AllowLAN(); err == nil || client.lanStatus() != "blocked" {
		t.Fatalf("a refused permission gave %v and %q", err, client.lanStatus())
	}
	for _, address := range localAddresses(lanPort) {
		if !strings.HasSuffix(address, ":47831") {
			t.Errorf("address %q", address)
		}
	}
}

func TestAllowShowsTheWindowsNetworkProfile754(t *testing.T) {
	for _, item := range []struct {
		name, profile, want string
		profileError        error
	}{
		{name: "public", profile: "Public", want: lanPublicNetwork},
		{name: "private", profile: "Private", want: lanOn},
		{name: "domain", profile: "DomainAuthenticated", want: lanOn},
		{name: "unreadable", profile: "", want: lanOn, profileError: errors.New("unavailable")},
	} {
		t.Run(item.name, func(t *testing.T) {
			host, _, writers, _, _, _ := consoleServer(t)
			defer writers.Close()
			client, pairing := ticketedPC(t, newTicketServer(t))
			client.server = host
			client.pairing = &pairing
			client.lan.listen = func(network, _ string) (net.Listener, error) {
				return net.Listen(network, "127.0.0.1:0")
			}
			allowed := false
			client.EnableLAN(func() (bool, error) { return allowed, nil }, func() error {
				allowed = true
				return nil
			}, nil, func(context.Context) (string, error) { return item.profile, item.profileError })
			client.startSession(pairing)
			defer func() {
				client.mu.Lock()
				client.stopSessionLocked()
				client.mu.Unlock()
			}()
			if client.lanStatus() != lanBlocked || client.lan.listener != nil {
				t.Fatal("the listener started before Allow")
			}
			if err := client.AllowLAN(); err != nil {
				t.Fatal(err)
			}
			wantDiagnostic := item.want
			if item.profileError != nil {
				wantDiagnostic = lanProfileUnreadable
			}
			for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
				client.mu.Lock()
				state, diagnostic := client.lan.state, client.lan.diagnostic
				client.mu.Unlock()
				if state == item.want && diagnostic == wantDiagnostic {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("LAN state %q and diagnostic %q, want %q and %q", state, diagnostic, item.want, wantDiagnostic)
				}
			}
		})
	}
}

func TestLANListenDiagnostics751(t *testing.T) {
	for _, item := range []struct {
		allowed bool
		err     error
		want    string
	}{
		{false, nil, lanBlocked},
		{false, errors.New("fixture firewall read error"), lanFirewallUnreadable},
		{true, nil, lanPortUnavailable},
	} {
		t.Run(item.want, func(t *testing.T) {
			client := &BrokerClient{client: &broker.Client{}}
			client.EnableLAN(func() (bool, error) { return item.allowed, item.err }, nil, nil, nil)
			client.lan.listen = func(string, string) (net.Listener, error) {
				if !item.allowed {
					t.Error("attempted to listen without permission")
				}
				return nil, errors.New("fixture cannot bind")
			}
			client.listenLANLocked()
			if client.lan.diagnostic != item.want {
				t.Fatalf("LAN diagnostic %q, want %q", client.lan.diagnostic, item.want)
			}
			client.stopSessionLocked()
			if client.lan.diagnostic != "off" {
				t.Fatalf("LAN diagnostic %q after stopping", client.lan.diagnostic)
			}
		})
	}
}

// A held Free token refuses no Pocket tool until the server has been asked again, one answer
// serves the requests refused together, and a server that is down refuses nothing.
func TestAPocketToolIsRefusedOnlyByAFreshPlan3ct(t *testing.T) {
	server := newTicketServer(t)
	client, _ := ticketedPC(t, server)
	free := broker.PlanToken{Plan: "free", IssuedAt: time.Now(), Expires: time.Now().Add(time.Hour)}
	client.lan.plan = free
	if !client.pocketPaidPlan() || client.lan.plan.Plan != "paid" {
		t.Fatal("a purchase made since the held token did not count")
	}
	server.plan, client.lan.plan = "free", free
	client.lan.asked = time.Time{}
	if client.pocketPaidPlan() {
		t.Fatal("a Free plan got a Pro tool")
	}
	asked := client.lan.asked
	if client.pocketPaidPlan() || client.lan.asked != asked {
		t.Fatal("the next request asked the server again")
	}
	client.lan.asked = time.Time{}
	server.Close()
	if !client.pocketPaidPlan() {
		t.Fatal("refused on a held token alone")
	}
}
