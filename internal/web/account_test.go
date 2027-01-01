package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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

func TestAccountV1SigningVectorsAndEnvelope399(t *testing.T) {
	if got := hex.EncodeToString(accountDigest("agentb/account-verify/v1", "abcdef0123456789abcdef0123456789", "024680", "0123456789abcdef0123456789abcdef")); got != "ed2d8a592b8c5f5eb3626dc0fcc002a3c0e760de93c52787ce8b958b49bb414b" {
		t.Fatal(got)
	}
	if got := hex.EncodeToString(accountDigest("agentb/account-request/v1", strings.Repeat("A", 43), "7", "POST", "/v1/account/devices/0123456789abcdef0123456789abcdef/decision", "d80736cb968002b333b9dbd349375db423a42c381558798f8abba960c41a5862")); got != "8982fd959f6f0f0fbb6a0091fd25c9a385b1a22a4d53b2b8f3786331769ad4da" {
		t.Fatal(got)
	}
	sender, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{3}, 32))
	recipient, _ := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{9}, 32))
	offer, code := bytes.Repeat([]byte{16}, 16), bytes.Repeat([]byte{20}, 20)
	encoded, err := accountEnvelope(sender.Bytes(), recipient.PublicKey().Bytes(), offer, code, "sender", "recipient")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(encoded)
	shared, _ := recipient.ECDH(sender.PublicKey())
	key, _ := hkdf.Key(sha256.New, shared, offer, "agentb/account-offer/v1", 32)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	got, err := gcm.Open(nil, raw[:12], raw[12:], []byte("sender\x00recipient"))
	if err != nil || !bytes.Equal(got, code) {
		t.Fatal("phone could not open offer", err)
	}
	if _, err = gcm.Open(nil, raw[:12], raw[12:], []byte("sender\x00other")); err == nil {
		t.Fatal("offer accepted a different recipient")
	}
}

func TestAccountSignInApprovalRemovalAndDeleteKeepQR399(t *testing.T) {
	identity := broker.Identity{SigningSeed: bytes.Repeat([]byte{11}, 32), Agreement: bytes.Repeat([]byte{12}, 32)}
	pc := hex.EncodeToString(identity.KeyID())
	mobile := broker.Identity{SigningSeed: bytes.Repeat([]byte{13}, 32), Agreement: bytes.Repeat([]byte{14}, 32)}
	peer := hex.EncodeToString(mobile.KeyID())
	const email = "someone@example.org"
	const fixtureToken = "synthetic-account-session"
	var signed int
	var requests []string
	var fixtureMu sync.Mutex
	approved, removed, deleted := false, false, false
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixtureMu.Lock()
		defer fixtureMu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		signature := func(value string, parts ...string) bool {
			sig, err := base64.RawURLEncoding.DecodeString(value)
			return err == nil && ed25519.Verify(identity.SigningPublic(), accountDigest(parts...), sig)
		}
		switch r.URL.Path {
		case "/v1/account/sign-in":
			if !bytes.Contains(raw, []byte(pc)) || !bytes.Contains(raw, []byte(email)) {
				t.Error("sign-in lost its device identity or email")
			}
			fmt.Fprint(w, `{"challenge_id":"fixture-code","expires_in_s":600}`)
			return
		case "/v1/account/verify":
			var check map[string]string
			_ = json.Unmarshal(raw, &check)
			if !signature(check["signature"], "agentb/account-verify/v1", "fixture-code", "024680", pc) {
				t.Error("verification signature failed")
			}
			fmt.Fprint(w, `{"token":"`+fixtureToken+`","expires_at":"2099-01-01T00:00:00Z"}`)
			return
		}
		signed++
		hash := sha256.Sum256(raw)
		sequence := r.Header.Get("X-Agentb-Sequence")
		if r.Header.Get("Authorization") != "Bearer "+fixtureToken || sequence != fmt.Sprint(signed) || !signature(r.Header.Get("X-Agentb-Signature"), "agentb/account-request/v1", fixtureToken, sequence, r.Method, r.URL.Path, hex.EncodeToString(hash[:])) {
			t.Error("signed request mismatch")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/account":
			fmt.Fprint(w, `{"device_state":"approved","email":"`+email+`","relay":{"month_bytes":123,"day_bytes":23,"day_limit":100,"reset_at":"2099-01-02T00:00:00Z"}}`)
		case "GET /v1/account/devices":
			devices := []accountDevice{{Identity: accountIdentity{ID: pc}, Name: "Fixture PC", Kind: "windows", Approved: "now"}}
			if !removed {
				phone := accountDevice{Identity: accountIdentity{ID: peer, Signing: base64.RawURLEncoding.EncodeToString(mobile.SigningPublic()), Agreement: base64.RawURLEncoding.EncodeToString(mobile.AgreementPublic())}, Name: "Fixture phone", Kind: "android"}
				if approved {
					phone.Approved = "now"
				}
				devices = append(devices, phone)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": devices})
		case "POST /v1/account/devices/" + peer + "/decision":
			approved = string(raw) == `{"approve":true}`
			fmt.Fprint(w, `{"accepted":true}`)
		case "DELETE /v1/account/devices/" + peer:
			removed = true
			fmt.Fprint(w, `{"accepted":true}`)
		case "DELETE /v1/account":
			deleted = true
			fmt.Fprint(w, `{"accepted":true}`)
		default:
			t.Errorf("unexpected account request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer fixture.Close()
	qr := broker.Pairing{PairingID: bytes.Repeat([]byte{7}, 16), DeviceKeyID: bytes.Repeat([]byte{8}, 16)}
	server := &Server{}
	client := &BrokerClient{identity: identity, pairing: &qr, account: accountClient{base: fixture.URL}}
	server.broker = client
	invoke := func(body string) accountView {
		t.Helper()
		recorder := httptest.NewRecorder()
		server.accountEndpoint(recorder, httptest.NewRequest(http.MethodPost, "/api/broker/account", strings.NewReader(body)))
		if recorder.Code != 200 {
			t.Fatalf("account response %d: %s", recorder.Code, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), fixtureToken) {
			t.Fatal("account session leaked to browser")
		}
		var view accountView
		_ = json.Unmarshal(recorder.Body.Bytes(), &view)
		return view
	}
	if view := invoke(`{"action":"sign-in","email":"` + email + `"}`); !view.Challenge {
		t.Fatal("missing challenge form")
	}
	view := invoke(`{"action":"verify","code":"024680"}`)
	if view.Email != email || view.Relay.MonthBytes != 123 || len(view.Devices) != 2 || !view.Paired {
		t.Fatalf("account view: %+v", view)
	}
	scan := broker.Pairing{DeviceKeyID: mobile.KeyID(), DeviceSigning: mobile.SigningPublic(), DeviceAgreement: identity.AgreementPublic()}
	if err := client.approveScannedPhone(t.Context(), scan); err == nil {
		t.Fatal("account accepted different phone keys")
	}
	scan.DeviceAgreement = mobile.AgreementPublic()
	if err := client.approveScannedPhone(t.Context(), scan); err != nil {
		t.Fatal(err)
	}
	fixtureMu.Lock()
	if !approved {
		t.Error("scanned phone was not approved")
	}
	approved = false
	fixtureMu.Unlock()
	client.accountRelayUntil = time.Date(2099, 1, 2, 0, 0, 0, 0, time.UTC)
	if got := client.relayAllowance(); !strings.Contains(got, "Jan 2, 00:00 UTC") {
		t.Fatal(got)
	}
	invoke(`{"action":"decision","device":"` + peer + `","approve":true}`)
	invoke(`{"action":"remove","device":"` + peer + `"}`)
	view = invoke(`{"action":"delete"}`)
	fixtureMu.Lock()
	defer fixtureMu.Unlock()
	if !approved || !removed || !deleted || view.DeviceState != "" || client.pairing != &qr || client.account.session.Token != "" {
		t.Fatal("account removal changed an independent pairing or left the session")
	}
	if len(requests) < 8 {
		t.Fatal("account scenario was incomplete")
	}
}

func TestAccountRelayStatusUsesDailyReset399(t *testing.T) {
	client := &BrokerClient{accountRelayUntil: time.Date(2099, 1, 8, 0, 0, 0, 0, time.UTC)}
	if text := client.relayAllowance(); !strings.Contains(text, "Jan 8") || !strings.Contains(text, "Direct link available") {
		t.Fatal(text)
	}
}

func TestAccountRemovalStopsItsPairingWithBrokerOffline399(t *testing.T) {
	pairing := broker.Pairing{AccountLinked: true, PairingID: bytes.Repeat([]byte{3}, 16), DeviceKeyID: bytes.Repeat([]byte{5}, 16)}
	stopped, stop := context.WithCancel(t.Context())
	client := &BrokerClient{pairing: &pairing, stopSession: stop, dial: func(context.Context) (broker.Transport, error) { return nil, errors.New("fixture broker offline") }}
	client.revokeAccountPairing(strings.Repeat("a", 32))
	if client.pairing != &pairing || stopped.Err() != nil {
		t.Fatal("a different device removed the PC link")
	}
	client.revokeAccountPairing(hex.EncodeToString(pairing.DeviceKeyID))
	if client.pairing != nil || stopped.Err() == nil {
		t.Fatal("the account link stayed active after explicit removal")
	}
}

type accountOfferTransport struct {
	outbound chan broker.Frame
	inbound  chan []byte
}

func (t accountOfferTransport) Send(raw []byte) error {
	frame, err := broker.Decode(raw)
	if err == nil {
		t.outbound <- frame
	}
	return err
}

func (t accountOfferTransport) Receive(ctx context.Context) ([]byte, error) {
	select {
	case raw := <-t.inbound:
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t accountOfferTransport) Close(int, string) error { return nil }

// Item 3bs: reading the account neither ends a pairing nor offers one.
func TestReadingTheAccountChangesNoPairing3bs(t *testing.T) {
	phone := broker.Identity{SigningSeed: bytes.Repeat([]byte{23}, 32), Agreement: bytes.Repeat([]byte{24}, 32)}
	peer := accountDevice{Identity: accountIdentity{hex.EncodeToString(phone.KeyID()), base64.RawURLEncoding.EncodeToString(phone.SigningPublic()), base64.RawURLEncoding.EncodeToString(phone.AgreementPublic())}, Kind: "android", Approved: "now"}
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/account":
			fmt.Fprint(w, `{"device_state":"approved"}`)
		case "GET /v1/account/devices":
			_ = json.NewEncoder(w).Encode(map[string]any{"devices": []accountDevice{peer}})
		default:
			t.Errorf("a read sent %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer fixture.Close()
	gone := &broker.Pairing{PairingID: bytes.Repeat([]byte{7}, 16), DeviceKeyID: bytes.Repeat([]byte{8}, 16), AccountLinked: true}
	for _, pairing := range []*broker.Pairing{nil, gone} {
		client := &BrokerClient{identity: broker.Identity{SigningSeed: bytes.Repeat([]byte{21}, 32), Agreement: bytes.Repeat([]byte{22}, 32)}, pairing: pairing, account: accountClient{base: fixture.URL, session: accountSession{Token: "synthetic-read-session"}}}
		recorder := httptest.NewRecorder()
		(&Server{broker: client}).accountEndpoint(recorder, httptest.NewRequest(http.MethodGet, "/api/broker/account", nil))
		if recorder.Code != 200 || client.pairing != pairing || client.cancel != nil {
			t.Fatalf("read: status=%d pairing kept=%t offer started=%t", recorder.Code, client.pairing == pairing, client.cancel != nil)
		}
	}
}

func TestAccountOfferConnectsApprovedPhoneWithoutQR399(t *testing.T) {
	pc := broker.Identity{SigningSeed: bytes.Repeat([]byte{1}, 32), Agreement: bytes.Repeat([]byte{2}, 32)}
	phone := broker.Identity{SigningSeed: bytes.Repeat([]byte{3}, 32), Agreement: bytes.Repeat([]byte{4}, 32)}
	sender, recipient := hex.EncodeToString(pc.KeyID()), hex.EncodeToString(phone.KeyID())
	posted := make(chan map[string]string, 1)
	dismissed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			dismissed <- struct{}{}
			w.WriteHeader(200)
			return
		}
		var offer map[string]string
		if r.Method != http.MethodPost || r.URL.Path != "/v1/account/offers" || json.NewDecoder(r.Body).Decode(&offer) != nil {
			t.Error("invalid fixture offer")
			w.WriteHeader(400)
			return
		}
		posted <- offer
		w.WriteHeader(201)
	}))
	defer server.Close()
	transport := accountOfferTransport{outbound: make(chan broker.Frame, 4), inbound: make(chan []byte, 4)}
	client := &BrokerClient{identity: pc, account: accountClient{base: server.URL, session: accountSession{Token: "synthetic-offer-session"}}, dial: func(context.Context) (broker.Transport, error) { return transport, nil }}
	device := accountDevice{Identity: accountIdentity{recipient, base64.RawURLEncoding.EncodeToString(phone.SigningPublic()), base64.RawURLEncoding.EncodeToString(phone.AgreementPublic())}, Kind: "android", Approved: "now"}
	client.account.Lock()
	err := client.offerAccountPairing(t.Context(), device)
	client.account.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	offer := <-posted
	if offer["recipient"] != recipient {
		t.Fatal("offer did not target the approved phone")
	}
	if _, show := client.PairingOffer(); show {
		t.Fatal("account pairing exposed a QR offer")
	}
	id, _ := hex.DecodeString(offer["id"])
	raw, _ := base64.RawURLEncoding.DecodeString(offer["envelope"])
	pair := ecdh.X25519()
	receiver, _ := pair.NewPrivateKey(phone.Agreement)
	peer, _ := pair.NewPublicKey(pc.AgreementPublic())
	secret, _ := receiver.ECDH(peer)
	key, _ := hkdf.Key(sha256.New, secret, id, "agentb/account-offer/v1", 32)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	code, err := aead.Open(nil, raw[:12], raw[12:], []byte(sender+"\x00"+recipient))
	if err != nil || len(code) != 20 {
		t.Fatal("phone could not use the account offer", err)
	}
	next := func(want byte) broker.Frame {
		t.Helper()
		select {
		case frame := <-transport.outbound:
			if frame.Type != want {
				t.Fatalf("pairing frame %d, want %d", frame.Type, want)
			}
			return frame
		case <-time.After(3 * time.Second):
			t.Fatal("pairing frame did not arrive")
		}
		return broker.Frame{}
	}
	begin := next(broker.FramePairBegin)
	if !bytes.Contains(begin.Payload, []byte(hex.EncodeToString(broker.CodeHash(code)))) {
		t.Fatal("account envelope and pairing code hash differ")
	}
	pairingID := strings.Repeat("a", 32)
	inbox := func(kind byte, value any) {
		t.Helper()
		frame, err := broker.Encode(kind, value)
		if err != nil {
			t.Fatal(err)
		}
		transport.inbound <- frame
	}
	inbox(broker.FramePairPeer, broker.PairPeerPayload{PairingID: pairingID, PeerKeyID: recipient, Ed25519: device.Identity.Signing, X25519: device.Identity.Agreement})
	next(broker.FramePairConfirm)
	inbox(broker.FramePairComplete, map[string]string{"pairing_id": pairingID})
	select {
	case <-dismissed:
	case <-time.After(3 * time.Second):
		t.Fatal("completed offer remained on the account")
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.pairing == nil || !client.pairing.AccountLinked || !bytes.Equal(client.pairing.DeviceKeyID, phone.KeyID()) {
		t.Fatal("the account phone did not become the ordinary paired phone")
	}
}
