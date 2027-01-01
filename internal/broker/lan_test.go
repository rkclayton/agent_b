package broker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/direct"
)

type lanPair struct {
	agent    *Client
	device   *DeviceClient
	deviceID Identity
	address  string
	ctx      context.Context
	replies  chan string
	ready    chan string
	closed   chan error
	pc       *eventLog
	routes   chan string // "role route" for each route.use
}

// record keeps each route.use one end reports.
func (p *lanPair) record(role string) func(string, map[string]any) {
	return func(kind string, fields map[string]any) {
		if ms, _ := fields["ms"].(int64); kind == "route.use" && fields["count"] == int64(1) && ms >= 1 && len(fields) == 3 {
			p.routes <- fmt.Sprintf("%s %v", role, fields["route"])
		}
	}
}

// newLANPair is a PC listening on loopback, standing in for its LAN address, and its phone.
func newLANPair(t *testing.T, pcDial Dialer) *lanPair {
	t.Helper()
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	p := &lanPair{deviceID: deviceID, replies: make(chan string, 64), ready: make(chan string, 16), closed: make(chan error, 4), pc: &eventLog{}, routes: make(chan string, 64)}
	p.agent = NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()}, pcDial, echo)
	p.agent.OnSessionEvent(p.pc.add)
	p.agent.OnTelemetry(p.record("agent"))
	p.agent.EnableDirect("")
	p.agent.directLoop = true
	ctx, cancel := context.WithCancel(context.Background())
	p.ctx = ctx
	t.Cleanup(cancel)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.address = listener.Addr().String()
	p.agent.SetLANAddresses(func() []string { return []string{p.address} })
	go p.agent.ServeLAN(ctx, listener)
	go func() { _ = p.agent.Run(ctx) }()
	p.device = NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	p.device.OnTelemetry(p.record("device"))
	p.device.EnableDirect("")
	p.device.directLoop = true
	p.device.OnClosed(func(err error) { p.closed <- err })
	t.Cleanup(p.device.Close)
	return p
}

func (p *lanPair) connect(t *testing.T, dial Dialer) {
	t.Helper()
	if err := p.device.Connect(p.ctx, dial, func(unit []byte) { p.replies <- string(unit) }, func(line string) {
		if strings.HasPrefix(line, "session ") {
			p.ready <- line
		}
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.ready:
	case <-time.After(5 * time.Second):
		t.Fatalf("no session; PC log:\n%s", p.pc.text())
	}
}

func (p *lanPair) say(t *testing.T, text string) {
	t.Helper()
	if err := p.device.Send(p.ctx, []byte(text)); err != nil {
		t.Fatal(err)
	}
	for limit := time.After(20 * time.Second); ; {
		select {
		case got := <-p.replies:
			if got == "echo: "+text {
				return
			}
		case <-limit:
			t.Fatalf("no answer to a %d-byte unit; PC log:\n%s", len(text), p.pc.text())
		}
	}
}

func unreachable(context.Context) (Transport, error) {
	return nil, errors.New("broker dial: unreachable")
}

// Acceptance 1: the broker cannot be reached by either end and the phone still connects.
func TestThePhoneConnectsOnTheLANWithNoBroker3ct(t *testing.T) {
	p := newLANPair(t, unreachable)
	p.device.SetLAN([]string{p.address}, nil)
	started := time.Now()
	p.connect(t, unreachable)
	waitRoute(t, p.agent, p.device, RouteLAN, 2*time.Second)
	t.Logf("connected on the LAN in %s", time.Since(started).Round(time.Millisecond))
	if status := p.agent.Status(); status.State != "phone connected" || status.Route != RouteLAN {
		t.Fatalf("the PC shows %q on %q", status.State, status.Route)
	}
	p.say(t, "hello")
	// a waiting kind does not wait on the LAN, and the largest unit fits
	if err := p.agent.DeliverWhenDirect([]byte(`{"v":1,"kind":"part","data":"x"}`)); err != nil || p.agent.Held() != 0 {
		t.Fatalf("a part was held on the LAN: %v, held %d", err, p.agent.Held())
	}
	p.say(t, strings.Repeat("x", 5<<20))

	// the phone leaves and comes back
	p.device.Close()
	for deadline := time.Now().Add(5 * time.Second); p.agent.Status().State == "phone connected"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the PC did not notice the phone leave the LAN")
		}
	}
	p.connect(t, unreachable)
	p.say(t, "again")
	p.wantRoutes(t, "agent lan", "device lan")
}

func (p *lanPair) wantRoutes(t *testing.T, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	for limit := time.After(5 * time.Second); ; {
		missing := slices.DeleteFunc(slices.Clone(want), func(word string) bool { return seen[word] })
		if len(missing) == 0 {
			return
		}
		select {
		case word := <-p.routes:
			seen[word] = true
		case <-limit:
			t.Fatalf("no record states %q; stated %v", missing, seen)
		}
	}
}

func TestAllowTellsTheConnectedPhoneBeforeItsNextOpen754(t *testing.T) {
	b := newStandIn(t)
	b.mu.Lock()
	b.deadline = time.Minute
	b.lose = map[string]bool{"device 0x51": true} // keep the relay by dropping the direct answer
	b.mu.Unlock()
	p := newLANPair(t, Dial(b.address))
	p.agent.SetLANAddresses(nil)

	learned := make(chan []string, 8)
	p.device.SetLAN(nil, func(addresses []string) { learned <- addresses })
	p.connect(t, Dial(b.address))
	for deadline := time.Now().Add(10 * time.Second); b.count("agent 0x53", b.frames) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in link did not finish falling back to the relay")
		}
	}
	waitRoute(t, p.agent, p.device, RouteRelay, 2*time.Second)

	expectAddress := func(address string) {
		t.Helper()
		select {
		case got := <-learned:
			if !slices.Equal(got, []string{address}) {
				t.Fatalf("received LAN addresses %v, want %q", got, address)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the connected phone received no updated LAN address")
		}
	}
	p.agent.SetLANAddresses(func() []string { return []string{p.address} })
	expectAddress(p.address)

	p.agent.SetLANAddresses(func() []string { return []string{"127.0.0.1:40123"} })
	expectAddress("127.0.0.1:40123")
	waitRoute(t, p.agent, p.device, RouteRelay, 2*time.Second)
	p.agent.SetLANAddresses(func() []string { return []string{p.address} })
	expectAddress(p.address)

	p.device.Close()
	p.connect(t, Dial(b.address))
	waitRoute(t, p.agent, p.device, RouteLAN, 2*time.Second)
	p.say(t, "next open")
}

// The broker is up: the LAN still carries the session, the broker comes in beneath it for
// push, and when the LAN is lost the same link goes on without it and loses nothing.
func TestTheLANCarriesTheSessionAndItsLossKeepsTheLink3ct(t *testing.T) {
	b := newStandIn(t)
	b.deadline = time.Minute // the real broker pings an idle link; this one must not cut it
	p := newLANPair(t, Dial(b.address))
	for deadline := time.Now().Add(5 * time.Second); p.agent.Status().State != "holding"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the PC did not reach the broker")
		}
	}
	// first by the broker: that session tells the phone the PC's LAN address
	learned := make(chan []string, 4)
	p.device.SetLAN(nil, func(addresses []string) { learned <- addresses })
	p.connect(t, Dial(b.address))
	select {
	case got := <-learned:
		if len(got) != 1 || got[0] != p.address {
			t.Fatalf("learned %v, want %s", got, p.address)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("no LAN address was told; PC log:\n%s", p.pc.text())
	}
	waitRoute(t, p.agent, p.device, RouteDirect, 10*time.Second)
	p.device.Close()
	time.Sleep(100 * time.Millisecond)

	p.connect(t, Dial(b.address))
	waitRoute(t, p.agent, p.device, RouteLAN, 2*time.Second)
	p.say(t, "on the lan")
	p.wantRoutes(t, "agent relay", "agent direct", "device relay", "device direct")
	link := p.device.link
	for deadline := time.Now().Add(5 * time.Second); asRoute(link).absent(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the broker did not come under the LAN route")
		}
	}
	// a phone's own broker connection may be reported during the LAN handshake, where it is
	// set aside; report it once more now that the session is up
	b.sendTo("agent", FramePeer, peerPayload{PairingID: hexID(p.agent.pairing.PairingID), Connected: true})
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(p.pc.text(), "PEER kept: the phone is on the LAN") && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if p.agent.Route() != RouteLAN || !strings.Contains(p.pc.text(), "PEER kept: the phone is on the LAN") {
		t.Fatalf("the PC left the LAN for the broker's PEER; route %s\n%s", p.agent.Route(), p.pc.text())
	}
	p.say(t, "still on the lan")

	route := asRoute(link)
	route.mu.Lock()
	channel := route.endpoint
	route.mu.Unlock()
	_ = channel.Close()
	p.say(t, "after the lan") // held or sent, never lost
	if p.device.link != link {
		t.Fatal("losing the LAN ended the phone's link")
	}
	waitRoute(t, p.agent, p.device, RouteDirect, 20*time.Second)
}

// Acceptance 2: another network. The kept LAN address is dead and nothing waits on it.
func TestADeadLANAddressDoesNotDelayTheDirectRoute3ct(t *testing.T) {
	b := newStandIn(t)
	b.deadline = time.Minute // as above: the stand-in's own idle limit is 3 s
	p := newLANPair(t, Dial(b.address))
	silent, err := net.Listen("tcp", "127.0.0.1:0") // accepts and never speaks
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	p.device.SetLAN([]string{silent.Addr().String()}, nil)
	started := time.Now()
	p.connect(t, Dial(b.address))
	if took := time.Since(started); took > lanDialLimit-500*time.Millisecond {
		t.Fatalf("the session waited %s on a dead LAN address", took)
	}
	waitRoute(t, p.agent, p.device, RouteDirect, 10*time.Second)
	p.say(t, "direct")
}

func testToken(t *testing.T, key ed25519.PrivateKey, domain string, payload map[string]any) string {
	t.Helper()
	kid := sha256.Sum256(key.Public().(ed25519.PublicKey))
	payload["v"], payload["kid"] = 1, hex.EncodeToString(kid[:4])
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	mark := ed25519.Sign(key, append([]byte(domain+"\x00"), raw...))
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mark)
}

func (p *lanPair) plan(t *testing.T, plan string, expires time.Time) {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	p.device.SetTicketService(TicketService{Key: base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))})
	token := testToken(t, key, "agentb/plan-token/v1", map[string]any{"key_id": hexID(p.deviceID.KeyID()), "plan": plan,
		"issued_at": expires.Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339), "expires_at": expires.UTC().Format(time.RFC3339)})
	if err := p.device.SetPlanToken(token); err != nil {
		t.Fatal(err)
	}
}

// Acceptance 3: direct is blocked. A paid plan keeps the relay; a free one is told why not.
func TestTheRelayIsForAPaidPlan3ct(t *testing.T) {
	for _, plan := range []string{"paid", "free"} {
		t.Run(plan, func(t *testing.T) {
			t.Parallel()
			b := newStandIn(t)
			b.deadline = time.Minute // as above: the stand-in's own idle limit is 3 s
			p := newLANPair(t, Dial(b.address))
			p.device.directAccept = 0
			b.mu.Lock()
			b.inject = func(role string, frame Frame) {
				if frame.Type == direct.FrameAnswer { // the answer comes after the budget
					time.Sleep(direct.SetupBudget + time.Second)
				}
			}
			b.mu.Unlock()
			p.planService(t, plan)
			p.connect(t, Dial(b.address))
			if plan == "free" {
				select {
				case err := <-p.closed:
					if !errors.Is(err, ErrRelayNeedsPro) {
						t.Fatalf("the link ended with %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("a free plan stayed on the relay")
				}
				return
			}
			p.say(t, "over the relay")
			if p.device.Route() != RouteRelay {
				t.Fatalf("route %s, want relay", p.device.Route())
			}
		})
	}
}

// An expired plan token pauses the pairing on every route, for a paid plan too, and a
// renewed one lifts it.
func TestAnExpiredPlanTokenPausesThePairing3ct(t *testing.T) {
	p := newLANPair(t, unreachable)
	p.device.SetLAN([]string{p.address}, nil)
	p.plan(t, "paid", time.Now().Add(-time.Hour))
	err := p.device.Connect(p.ctx, unreachable, func([]byte) {}, func(string) {})
	if !errors.Is(err, ErrPlanExpired) {
		t.Fatalf("an expired token gave %v", err)
	}
	p.plan(t, "free", time.Now().Add(time.Hour))
	p.connect(t, unreachable)
	p.say(t, "refreshed")
}

// Only the paired phone's key opens the LAN route.
func TestTheLANRefusesAnotherDevice3ct(t *testing.T) {
	p := newLANPair(t, unreachable)
	pairing := p.device.Pairing()
	if channel, err := dialLAN(p.ctx, newIdentity(t), pairing, []string{p.address}, direct.MaxMessageSize); err == nil {
		_ = channel.Close()
		t.Fatal("another device's key opened the LAN route")
	}
	if p.agent.Status().State == "phone connected" {
		t.Fatal("the PC took it for the phone")
	}
	for _, bad := range [][]string{{"8.8.8.8:80"}, {"studio.example:8791"}, {"127.0.0.1:0"}, {"nonsense"}} {
		if kept := lanAddresses(bad); len(kept) != 0 {
			t.Fatalf("kept %v as a LAN address", kept)
		}
	}
}

// The server repository's vectors, copied as they are.
func TestTheServersTicketsAndPlanTokens3ct(t *testing.T) {
	raw, err := os.ReadFile("testdata/pairing-ticket-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Agent  string `json:"agent_key_id"`
		Device string `json:"device_key_id"`
		Key    string `json:"signing_public"`
		Ticket string `json:"ticket"`
		Free   string `json:"plan_free"`
		Paid   string `json:"plan_paid"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	agent, _ := hex.DecodeString(v.Agent)
	device, _ := hex.DecodeString(v.Device)
	at := time.Date(2026, 12, 23, 4, 5, 0, 0, time.UTC)
	if err := CheckPairTicket(v.Ticket, agent, device, v.Key, at); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"late":        CheckPairTicket(v.Ticket, agent, device, v.Key, at.Add(time.Hour)),
		"other pair":  CheckPairTicket(v.Ticket, device, agent, v.Key, at),
		"other key":   CheckPairTicket(v.Ticket, agent, device, ServerTicketKey, at),
		"other kind":  CheckPairTicket(v.Paid, agent, device, v.Key, at),
		"not a token": CheckPairTicket("x", agent, device, v.Key, at),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for want, token := range map[string]string{"free": v.Free, "paid": v.Paid} {
		plan, err := ReadPlanToken(token, device, v.Key)
		if err != nil || plan.Plan != want || plan.Expired(at) || !plan.Expired(at.Add(8*24*time.Hour)) {
			t.Errorf("%s: %+v %v", want, plan, err)
		}
	}
	if _, err := ReadPlanToken(v.Paid, agent, v.Key); err == nil {
		t.Error("another device's plan token was accepted")
	}
	kid := sha256.Sum256(ticketKey(ServerTicketKey))
	if hex.EncodeToString(kid[:4]) != "51438872" {
		t.Errorf("the built-in key's kid is %x", kid[:4])
	}
}

// The PC's ticket request verifies as the server's document says, and waits through a 202.
func TestAPairTicketIsAskedForUntilBothEndsHaveAsked3ct(t *testing.T) {
	pc, phone, asked := newIdentity(t), newIdentity(t), 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IssuedAt  string `json:"issued_at"`
			Signature string `json:"signature"`
			Completes bool   `json:"completes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.Completes {
			t.Error("a ticket was asked for without completes: Free would refuse it (item 3cy)")
		}
		digest := sha256.Sum256([]byte(strings.Join([]string{"agentb/pair-ticket-request/v1", "agent", hexID(pc.KeyID()), hexID(phone.KeyID()), body.IssuedAt}, "\x00")))
		signature, _ := base64.RawURLEncoding.DecodeString(body.Signature)
		if r.URL.Path != "/v1/pairing/ticket" || !ed25519.Verify(pc.SigningPublic(), digest[:], signature) {
			http.Error(w, `{"error":"invalid_signature"}`, http.StatusUnauthorized)
			return
		}
		if asked++; asked == 1 {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"waiting","expires_in_s":600}`))
			return
		}
		_, _ = w.Write([]byte(`{"ticket":"a.b"}`))
	}))
	defer server.Close()
	if ticket, err := FetchPairTicket(t.Context(), server.URL, pc, "agent", phone.KeyID()); err != nil || ticket != "a.b" || asked != 2 {
		t.Fatalf("ticket %q after %d requests: %v", ticket, asked, err)
	}
	_, err := FetchPairTicket(t.Context(), server.URL, phone, "agent", pc.KeyID())
	var problem *Problem
	if !errors.As(err, &problem) || problem.Code != "invalid_signature" {
		t.Fatalf("a refusal read as %v", err)
	}
}

// planService answers the plan question with the plan it is set to, and counts the asks.
func (p *lanPair) planService(t *testing.T, held string) (now *atomic.Value, asks *atomic.Int32) {
	t.Helper()
	public, key, _ := ed25519.GenerateKey(rand.Reader)
	token := func(plan string) string {
		return testToken(t, key, "agentb/plan-token/v1", map[string]any{"key_id": hexID(p.deviceID.KeyID()), "plan": plan,
			"issued_at": time.Now().UTC().Format(time.RFC3339), "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	}
	now, asks = &atomic.Value{}, &atomic.Int32{}
	now.Store(held)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asks.Add(1)
		if now.Load() == "down" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token(now.Load().(string))})
	}))
	t.Cleanup(service.Close)
	p.device.SetTicketService(TicketService{Base: service.URL, Key: base64.RawURLEncoding.EncodeToString(public)})
	if err := p.device.SetPlanToken(token(held)); err != nil {
		t.Fatal(err)
	}
	return now, asks
}

// A held Free token never refuses the relay by itself: the server is asked once more, and
// its answer decides. A server that cannot be asked refuses nothing.
func TestTheRelayIsRefusedOnlyByAFreshPlan3ct(t *testing.T) {
	for _, one := range []struct {
		server string
		stays  bool
	}{{"free", false}, {"paid", true}, {"down", true}} {
		t.Run(one.server, func(t *testing.T) {
			t.Parallel()
			b := newStandIn(t)
			b.deadline = time.Minute
			p := newLANPair(t, Dial(b.address))
			b.mu.Lock()
			b.inject = func(_ string, frame Frame) {
				if frame.Type == direct.FrameAnswer {
					time.Sleep(direct.SetupBudget + time.Second)
				}
			}
			b.mu.Unlock()
			now, asks := p.planService(t, "free")
			now.Store(one.server)
			routes, kept := make(chan string, 8), make(chan string, 8)
			p.device.OnRoute(func(route string) { routes <- route })
			p.device.OnPlanToken(func(token string) { kept <- token })
			p.connect(t, Dial(b.address))
			if !one.stays {
				select {
				case err := <-p.closed:
					if !errors.Is(err, ErrRelayNeedsPro) || asks.Load() != 1 || len(routes) != 0 || len(kept) != 1 {
						t.Fatalf("ended with %v after %d asks, routes %d, kept %d", err, asks.Load(), len(routes), len(kept))
					}
				case <-time.After(20 * time.Second):
					t.Fatal("a Free plan stayed on the relay")
				}
				return
			}
			select {
			case route := <-routes:
				if route != RouteRelay || asks.Load() != 1 {
					t.Fatalf("route %s after %d asks", route, asks.Load())
				}
			case err := <-p.closed:
				t.Fatalf("refused on a held token: %v", err)
			case <-time.After(20 * time.Second):
				t.Fatal("no route was settled")
			}
			p.say(t, "over the relay")
		})
	}
}

// The PC's local address answers after the broker does: a Free link waits for it instead of
// settling on the relay, and the plan is never asked about.
func TestAFreeLinkWaitsForTheSlowerLAN3ct(t *testing.T) {
	b := newStandIn(t)
	b.deadline = time.Minute
	p := newLANPair(t, Dial(b.address))
	slow, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	go func() {
		for {
			near, err := slow.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(1500 * time.Millisecond)
				far, err := net.Dial("tcp", p.address)
				if err != nil {
					_ = near.Close()
					return
				}
				go func() { _, _ = io.Copy(far, near); _ = far.Close() }()
				_, _ = io.Copy(near, far)
				_ = near.Close()
			}()
		}
	}()
	_, asks := p.planService(t, "free")
	p.device.SetLAN([]string{slow.Addr().String()}, nil)
	p.connect(t, Dial(b.address))
	waitRoute(t, p.agent, p.device, RouteLAN, 10*time.Second)
	p.say(t, "over the LAN")
	if asks.Load() != 0 {
		t.Fatalf("the plan was asked about %d times", asks.Load())
	}
}

// An expired token asks for a new one before it pauses the pairing.
func TestAnExpiredTokenIsRenewedByConnect3ct(t *testing.T) {
	p := newLANPair(t, unreachable)
	p.device.SetLAN([]string{p.address}, nil)
	_, asks := p.planService(t, "free")
	p.device.mu.Lock()
	p.device.lan.plan.Expires = time.Now().Add(-time.Hour)
	p.device.mu.Unlock()
	p.connect(t, unreachable)
	p.say(t, "renewed")
	if asks.Load() != 1 {
		t.Fatalf("asked %d times", asks.Load())
	}
}

func TestEightIdleOpeningsDoNotExcludePhone801(t *testing.T) {
	p := newLANPair(t, unreachable)
	for range lanOpening {
		conn, err := net.DialTimeout("tcp", p.address, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		if _, err = io.ReadFull(conn, make([]byte, len(lanMagic)+32)); err != nil {
			t.Fatal(err)
		}
	}
	started := time.Now()
	p.device.SetLAN([]string{p.address}, nil)
	p.connect(t, unreachable)
	waitRoute(t, p.agent, p.device, RouteLAN, 2*time.Second)
	if time.Since(started) >= lanHelloLimit {
		t.Fatal("phone waited for an idle proof to expire")
	}
	t.Logf("paired phone admitted with eight idle openings in %v", time.Since(started))
}

func TestUnreachableRequiresTheOfferedSession801(t *testing.T) {
	c := &Client{session: &Session{}}
	report := []byte(`{"v":1,"kind":"lan.unreachable"}`)
	if !c.lanReport(c.session, report) || c.lanFailed != nil {
		t.Fatal("report accepted without offer")
	}
	c.lanOffered = c.session
	c.lanReport(&Session{}, report)
	if c.lanFailed != nil {
		t.Fatal("wrong session")
	}
	c.lanReport(c.session, report)
	if c.lanFailed == nil {
		t.Fatal("missing report")
	}
	c.SetLANOffer(nil, "firewall")
	if c.lanFailed != nil || c.lanBlocked != "firewall" || len(c.lanAddresses()) != 0 {
		t.Fatal("blocked notice")
	}
	c.SetLANOffer([]string{"127.0.0.1:1234"}, "")
	if c.lanBlocked != "" || len(c.lanAddresses()) != 1 {
		t.Fatal("old word survived Allow")
	}
}

// A phone already on a pinned channel must get the next offer in its new
// authenticated session even if the original hello was sent over the relay.
func TestDirectPhoneGetsBlockThenAddress801(t *testing.T) {
	type observer interface{ OnLANBlocked(func(string)) }
	b := newStandIn(t)
	p := newLANPair(t, Dial(b.address))
	p.agent.SetLANOffer(nil, "public_network")
	client, ok := any(p.device).(observer)
	if !ok {
		t.Fatal("device cannot report a blocked LAN")
	}
	reasons := make(chan string, 16)
	client.OnLANBlocked(func(reason string) { reasons <- reason })
	awaitReason := func(want string) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case got := <-reasons:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("no LAN reason %q", want)
			}
		}
	}
	learned := make(chan []string, 8)
	p.device.SetLAN(nil, func(a []string) { learned <- a })
	p.connect(t, Dial(b.address))
	waitRoute(t, p.agent, p.device, RouteDirect, 10*time.Second)
	select {
	case list := <-learned:
		if len(list) != 0 {
			t.Fatal("blocked phone was given an address")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing block notice")
	}
	awaitReason("public_network")
	p.agent.SetLANOffer(nil, "firewall")
	awaitReason("firewall")
	p.agent.SetLANOffer([]string{p.address}, "")
	awaitReason("")
	timeout := time.After(3 * time.Second)
	for {
		select {
		case list := <-learned:
			if slices.Equal(list, []string{p.address}) {
				return
			}
		case <-timeout:
			t.Fatal("Allow did not update the pinned phone")
		}
	}
}
