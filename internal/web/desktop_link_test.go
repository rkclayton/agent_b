package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/broker"
)

// This relay can sign arbitrary link tickets and relay arbitrary frames. It
// has neither install's private keys and only sees ciphertext after Noise.
type desktopRelay struct {
	ctx     context.Context
	mu      sync.Mutex
	peers   [2]*desktopEnd
	queries [2]bool
	pair    string
	capture func([]byte)
}
type desktopEnd struct {
	r     *desktopRelay
	side  int
	inbox chan []byte
}

func (r *desktopRelay) dial(side int) broker.Dialer {
	return func(context.Context) (broker.Transport, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		e := &desktopEnd{r, side, make(chan []byte, 128)}
		r.peers[side] = e
		return e, nil
	}
}
func (e *desktopEnd) Close(int, string) error { return nil }
func (e *desktopEnd) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-e.r.ctx.Done():
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	case raw := <-e.inbox:
		return raw, nil
	}
}
func (e *desktopEnd) push(f byte, p any) {
	raw, _ := broker.Encode(f, p)
	select {
	case <-e.r.ctx.Done():
	case e.inbox <- raw:
	}
}
func (e *desktopEnd) Send(raw []byte) error {
	r := e.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.capture != nil {
		r.capture(raw)
	}
	f, err := broker.Decode(raw)
	if err != nil {
		return err
	}
	switch f.Type {
	case broker.FrameHello:
		var h struct {
			Connection string `json:"connection_id"`
		}
		_ = json.Unmarshal(f.Payload, &h)
		e.push(broker.FrameChallenge, map[string]string{"connection_id": h.Connection, "challenge": "AAAA"})
	case broker.FrameAuth:
		e.push(broker.FrameReady, map[string]string{"connection_id": "fixture"})
	case broker.FramePeerQuery:
		r.queries[e.side] = true
		if r.queries[0] && r.queries[1] {
			for _, end := range r.peers {
				end.push(broker.FramePeer, map[string]any{"pairing_id": r.pair, "connected": true})
			}
		}
	default:
		select {
		case <-r.ctx.Done():
			return io.EOF
		case r.peers[1-e.side].inbox <- raw:
		}
	}
	return nil
}

func TestDesktopServerAloneCannotOpenAndTrustedPeerChats(t *testing.T) {
	testSignedDesktopLink(t, nil)
}
func testSignedDesktopLink(t *testing.T, jobs func(context.Context, *Server, *Server, *BrokerClient, *BrokerClient, *desktopRelay, broker.DesktopMember, broker.DesktopMember)) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	local, _, _ := twoAgents(t)
	host, chat, _ := twoAgents(t)
	// Local agent jobs and opening a machine are independent features.
	local.cfg.AgentNetwork.Enabled = false
	host.cfg.AgentNetwork.Enabled = false
	host.cfg.AgentNetwork.DesktopEnabled = true
	host.bus.SetSink(nil)
	host.bus.SetDurableSink(host.writers.WriteRecord, host.projector.Apply, host.projector.MarkStale)
	host.bus.SetTransientSink(host.projector.ApplyTransient)
	_, _, _ = host.openProjectedChat(chat.ID)
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := sha256.Sum256(pub)
	relay := &desktopRelay{ctx: ctx, pair: randomDesktopID()}
	var roster broker.DesktopRoster
	var ticket string
	account := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case desktopRosterPath:
			// Accept a removal but hide it from the other install.
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(desktopDirectory{Member: true, Roster: roster.ID(), Head: roster.Head(), Seq: roster.Sequence()})
		case desktopLinksPath:
			link := map[string]string{"ticket": ticket}
			_ = json.NewEncoder(w).Encode(map[string]any{"links": []any{link}, "link": link})
		default:
			http.NotFound(w, r)
		}
	}))
	defer account.Close()
	newPeer := func(s *Server, side int, kind string) (*BrokerClient, broker.DesktopMember) {
		c, err := NewBrokerClient("ws"+strings.TrimPrefix(account.URL, "http")+"/v1/connect", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		c.server = s
		c.dial = relay.dial(side)
		c.lan.ticketKey = base64.RawURLEncoding.EncodeToString(pub)
		c.stun = "127.0.0.1:1"
		c.account.session = accountSession{Token: kind, Origin: c.account.base}
		c.account.plan.Store(&accountPlan{Plan: "paid"})
		c.account.links.lifetime = ctx
		trust, err := c.desktopTrustLocked()
		if err != nil {
			t.Fatal(err)
		}
		return c, broker.NewDesktopMember(c.identity, trust.control, kind, kind)
	}
	pc, a := newPeer(local, 1, "windows")
	rack, b := newPeer(host, 0, "linux")
	appendEntry := func(entry broker.DesktopEntry) {
		sealed, err := roster.Sign(pc.identity, entry, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		roster, err = roster.Accept([]string{sealed})
		if err != nil {
			t.Fatal(err)
		}
	}
	appendEntry(broker.DesktopEntry{Type: "create", Member: &a})
	now := time.Now().UTC().Truncate(time.Second)
	payload := broker.DesktopLinkTicket{Version: 1, KID: hex.EncodeToString(kid[:4]), Pairing: relay.pair, Roster: roster.ID(), Host: b.Install.KeyID, Opener: a.Install.KeyID, Control: a.Control.KeyID, Issued: now, Expires: now.Add(7 * 24 * time.Hour)}
	body, _ := json.Marshal(payload)
	b64 := base64.RawURLEncoding
	ticket = b64.EncodeToString(body) + "." + b64.EncodeToString(ed25519.Sign(private, append([]byte("agentb/desktop-link/v1\x00"), body...)))
	pc.account.desktop.roster = roster
	if _, _, err = pc.verifyLinkLocked(ticket); err == nil {
		t.Fatal("server alone admitted an unlisted machine")
	}
	if _, err = local.openDesktopLocked(ctx, pc, b.Install.KeyID); err == nil {
		t.Fatal("opened unlisted machine")
	}
	appendEntry(broker.DesktopEntry{Type: "admit", Member: &b})
	_, other := newPeer(local, 1, "macos")
	appendEntry(broker.DesktopEntry{Type: "admit", Member: &other})
	pc.account.desktop.roster = roster
	rack.account.desktop.roster = roster
	if jobs != nil {
		jobs(ctx, local, host, pc, rack, relay, a, b)
		return
	}
	local.cfg.AgentNetwork.Enabled = true
	if !local.AgentNetworkOn() {
		t.Fatal("local jobs should work with opening machines off")
	}
	if _, err = local.openDesktopLocked(ctx, pc, b.Install.KeyID); err == nil {
		t.Fatal("agent jobs switch enabled opening machines")
	}
	local.cfg.AgentNetwork.Enabled = false
	local.cfg.AgentNetwork.DesktopEnabled = true
	if local.AgentNetworkOn() || host.AgentNetworkOn() {
		t.Fatal("opening machines enabled agent jobs")
	}
	key := pc.lan.ticketKey
	pc.lan.ticketKey = ""
	if _, _, err = pc.verifyLinkLocked(ticket); err == nil {
		t.Fatal("ticket accepted without server key")
	}
	pc.lan.ticketKey = key
	pc.account.plan.Store(&accountPlan{Plan: "free"})
	if _, err = local.openDesktopLocked(ctx, pc, b.Install.KeyID); err == nil {
		t.Fatal("Free opened a machine")
	}
	pc.account.plan.Store(&accountPlan{Plan: "paid"})
	rack.account.Lock()
	rack.refreshDesktopLinksLocked(ctx)
	rack.account.Unlock()
	pc.account.Lock()
	d, err := local.openDesktopLocked(ctx, pc, b.Install.KeyID)
	pc.account.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = d.connect(ctx); err != nil {
		t.Fatal(err)
	}
	remote := func(method, path, body string) string {
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		d.forward(rec, req, path)
		if rec.Code/100 != 2 {
			t.Fatalf("%s: HTTP %d %s", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	remote("POST", "/api/message", fmt.Sprintf(`{"session_id":%q,"text":"Remote chat"}`, chat.ID))
	eventually(t, "host run ended", func() bool { return !chat.IsRunning() && len(chat.MessagesCopy()) > 0 })
	if !strings.Contains(remote("GET", "/api/state?session="+chat.ID, ""), "The summary is done.") {
		t.Fatal("remote reply missing")
	}
	local.brokerMu.Lock()
	local.broker = pc
	local.brokerMu.Unlock()
	for _, enabled := range []bool{true, false} {
		patch := fmt.Sprintf(`{"agent_network":{"enabled":%t}}`, enabled)
		if response := postConsole(t, local, "/api/config", patch); response.Code != http.StatusOK {
			t.Fatalf("saving the agent switch: HTTP %d %s", response.Code, response.Body)
		}
		if local.AgentNetworkOn() != enabled || !local.ConfigSnapshot().AgentNetwork.DesktopEnabled || d.ctx.Err() != nil {
			t.Fatal("saving the agent switch changed a live desktop link")
		}
	}
	pc.account.Lock()
	err = pc.removeDesktopMemberLocked(ctx, &pc.account.desktop, other.Install.KeyID, false)
	pc.account.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "host learned the signed removal from its open link", func() bool {
		rack.account.Lock()
		defer rack.account.Unlock()
		_, listed := rack.account.desktop.roster.Members()[other.Install.KeyID]
		return !listed && !rack.account.desktop.forked
	})
	pc.account.Lock()
	roster = pc.account.desktop.roster
	appendEntry(broker.DesktopEntry{Type: "remove", KeyID: b.Install.KeyID})
	err = pc.saveDesktopTrustLocked(&pc.account.desktop, roster, false)
	pc.account.Unlock()
	if err != nil || d.ctx.Err() == nil {
		t.Fatal("removal did not end the link", err)
	}
	cancel()
	<-rack.installSocketDoneForTest()
}

func (c *BrokerClient) installSocketDoneForTest() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.install != nil {
		return c.install.Done()
	}
	done := make(chan struct{})
	close(done)
	return done
}

func TestDesktopWindowBoundary(t *testing.T) {
	for _, path := range []string{"/api/browser-session", "/api/broker/desktop", "/api/credentials", "/api/host-window", "/api/files/../credentials", "/api/files/%2e%2e/credentials", "https://example.org/api/state", "/api/broker/desktop/window/stale/api/events"} {
		if _, ok := desktopRoute("GET", path); ok {
			t.Errorf("unexpected desktop route %s", path)
		}
	}
	if _, ok := desktopRoute("POST", "/api/config/permissions"); ok {
		t.Fatal("remote change to local permission policy")
	}
	if direct, ok := desktopRoute("GET", "/api/files/test"); !direct || !ok {
		t.Fatal("file transfer escaped direct-only route")
	}
	if direct, ok := desktopRoute("POST", "/api/approve"); direct || !ok {
		t.Fatal("approval action missing")
	}
}
