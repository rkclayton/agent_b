package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
)

func TestLinuxPairingQRAndKeySurviveRestart361(t *testing.T) {
	server, _, writers, _, cfg, _ := consoleServer(t)
	t.Cleanup(func() { _ = writers.Close() })
	cfg.Broker.URL = broker.DefaultURL
	server.SetHeadless()
	root := t.TempDir()
	client, err := NewBrokerClient(broker.DefaultURL, root)
	if err != nil {
		t.Fatal(err)
	}
	phone := broker.Identity{SigningSeed: bytes.Repeat([]byte{0x51}, 32), Agreement: bytes.Repeat([]byte{0x52}, 32)}
	id := hex.EncodeToString(bytes.Repeat([]byte{0x53}, 16))
	transport := &pairingLogTransport{incoming: make(chan []byte, 8)}
	transport.onSend = func(frame broker.Frame) {
		switch frame.Type {
		case broker.FramePairBegin:
			transport.incoming <- encodedFrame(t, broker.FramePairWaiting, map[string]string{"expires_at": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)})
			transport.incoming <- encodedFrame(t, broker.FramePairPeer, map[string]string{
				"pairing_id": id, "peer_key_id": hex.EncodeToString(phone.KeyID()),
				"peer_ed25519_public": base64.RawURLEncoding.EncodeToString(phone.SigningPublic()),
				"peer_x25519_public":  base64.RawURLEncoding.EncodeToString(phone.AgreementPublic()),
			})
		case broker.FramePairConfirm:
			transport.incoming <- encodedFrame(t, broker.FramePairComplete, map[string]string{"pairing_id": id})
		}
	}
	client.dial = func(context.Context) (broker.Transport, error) { return transport, nil }
	server.broker = client
	if _, err := client.BeginPairing(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		offer, _ := client.PairingOffer()
		if offer.Fingerprint != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("phone fingerprint never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	page := httptest.NewRecorder()
	server.brokerStatus(page, httptest.NewRequest(http.MethodGet, "/api/broker", nil))
	var view brokerStatusResponse
	if err := json.Unmarshal(page.Body.Bytes(), &view); err != nil || view.Offer == nil || view.Offer.QR == "" {
		t.Fatalf("missing pairing QR: %v", err)
	}
	code, public, err := broker.ReadPairingLink(decodeQRPNG(t, view.Offer.QR))
	if err != nil || code != view.Offer.Code || !bytes.Equal(public, client.IdentityKey()) {
		t.Fatal("QR did not contain the active pairing link")
	}
	if offer, _ := client.PairingOffer(); !client.ConfirmPairing(offer.PairingID) {
		t.Fatal("the shown offer was not confirmed")
	}
	for client.Status().PairedDevice == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	identity := filepath.Join(root, "pairing", "broker-identity.key")
	if err := os.Chmod(identity, 0644); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewBrokerClient(broker.DefaultURL, root)
	if err != nil || reloaded.Status().PairedDevice == "" || !bytes.Equal(reloaded.IdentityKey(), client.IdentityKey()) {
		t.Fatalf("pairing did not survive restart: %v", err)
	}
	info, err := os.Stat(identity)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("pairing identity did not tighten its permissions: %v", err)
	}
	reloaded.dial = func(context.Context) (broker.Transport, error) {
		return nil, errors.New("fixture has no remote broker")
	}
	answer := server.DispatchAppMessage("broker:"+id+":"+hex.EncodeToString(phone.KeyID()), []byte(`{"v":1,"kind":"request","id":"00112233445566778899aabbccddeeff","route":"chat.create","body":{}}`))
	if !strings.Contains(string(answer), `"status":201`) {
		t.Fatal("paired phone request did not create a chat")
	}
}
