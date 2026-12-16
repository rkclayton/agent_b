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
	peer := strings.Repeat("a", 32)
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
				phone := accountDevice{Identity: accountIdentity{ID: peer}, Name: "Fixture phone", Kind: "android"}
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
	client.revokeAccountPairing(t.Context(), strings.Repeat("a", 32))
	if client.pairing != &pairing || stopped.Err() != nil {
		t.Fatal("a different device removed the PC link")
	}
	client.revokeAccountPairing(t.Context(), hex.EncodeToString(pairing.DeviceKeyID))
	if client.pairing != nil || stopped.Err() == nil {
		t.Fatal("the account link stayed active after explicit removal")
	}
}
