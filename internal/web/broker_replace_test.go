package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/credential"
)

// Item 3cy: on the Free plan a new pairing takes the old one's place.

// The PC asks with completes before its PAIR_CONFIRM, a phone that never asks does not hold
// the pairing up, and the old pairing's end, however late, leaves the new one alone.
func TestANewPhoneReplacesTheOldOnFree3cy(t *testing.T) {
	server := newTicketServer(t)
	server.plan = "free"
	client, old := ticketedPC(t, server)
	store, err := credential.NewNamed(t.TempDir(), "broker-pairing")
	if err != nil {
		t.Fatal(err)
	}
	client.pairingStore = store
	old.PairingID = bytes.Repeat([]byte{1}, 16)
	client.pairing, client.device = &old, "phone"
	if client.replacesPhone() {
		t.Fatal("the page said Free before the plan was known")
	}
	if err := client.renewPlan(t.Context()); err != nil || !client.replacesPhone() {
		t.Fatalf("a Free PC with a phone does not say what a new pairing does: %v", err)
	}

	var mu sync.Mutex
	var order []string
	note := func(what string) { mu.Lock(); order = append(order, what); mu.Unlock() }
	server.asked = func(completes bool) {
		if completes {
			note("ask")
		} else {
			note("ask without completes")
		}
	}
	phone := broker.Identity{SigningSeed: make([]byte, 32), Agreement: make([]byte, 32)}
	_, _ = rand.Read(phone.SigningSeed)
	_, _ = rand.Read(phone.Agreement)
	newID := bytes.Repeat([]byte{2}, 16)
	link := &pairingLogTransport{incoming: make(chan []byte, 4)}
	link.onSend = func(frame broker.Frame) {
		switch frame.Type {
		case broker.FramePairBegin:
			link.incoming <- encodedFrame(t, broker.FramePairPeer, broker.PairPeerPayload{PairingID: hex.EncodeToString(newID), PeerKeyID: hex.EncodeToString(phone.KeyID()),
				Ed25519: base64.RawURLEncoding.EncodeToString(phone.SigningPublic()), X25519: base64.RawURLEncoding.EncodeToString(phone.AgreementPublic())})
		case broker.FramePairProof:
			link.incoming <- encodedFrame(t, broker.FrameError, map[string]any{"code": "scan_proof", "detail": "proof_unexpected", "fatal": false})
		case broker.FramePairConfirm:
			note("confirm")
			link.incoming <- encodedFrame(t, broker.FramePairComplete, map[string]any{"pairing_id": hex.EncodeToString(newID)})
		}
	}
	client.dial = func(context.Context) (broker.Transport, error) { return link, nil }
	if _, err := client.BeginPairing(); err != nil {
		t.Fatal(err)
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		for limit := time.Now().Add(5 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(limit) {
				t.Fatal(what)
			}
		}
	}
	wait("no fingerprint was shown", func() bool { offer, _ := client.PairingOffer(); return offer.Fingerprint != "" })
	mu.Lock()
	early := len(order)
	mu.Unlock()
	if early != 0 {
		t.Fatalf("before anyone confirmed: %v", order)
	}
	if offer, _ := client.PairingOffer(); !client.ConfirmPairing(offer.PairingID) {
		t.Fatal("the shown offer was not confirmed")
	}
	paired := func() []byte { client.mu.Lock(); defer client.mu.Unlock(); return client.pairing.PairingID }
	wait("the new phone was not kept", func() bool { return bytes.Equal(paired(), newID) })
	mu.Lock()
	if !slices.Equal(order, []string{"ask", "confirm", "ask"}) {
		t.Fatalf("order %v", order)
	}
	mu.Unlock()

	client.pairingReplaced(old)
	if saved, err := store.Read(); !bytes.Equal(paired(), newID) || err != nil || !strings.Contains(string(saved), base64.StdEncoding.EncodeToString(newID)) {
		t.Fatalf("the old pairing's end took the new one: %v", err)
	}
}

// A PC whose phone went to another PC forgets it, says why, and never takes it back by
// itself, a restart included; its owner's Pair button still does.
func TestAReplacedPCForgetsItsPhoneAndDoesNotTakeItBack3cy(t *testing.T) {
	client, pairing := ticketedPC(t, newTicketServer(t))
	store, err := credential.NewNamed(t.TempDir(), "broker-pairing")
	if err != nil {
		t.Fatal(err)
	}
	client.pairingStore = store
	if err := client.savePairing(pairing); err != nil {
		t.Fatal(err)
	}
	client.pairing, client.device = &pairing, "phone"
	client.account.store, err = credential.NewNamed(t.TempDir(), "broker-account")
	if err != nil {
		t.Fatal(err)
	}
	client.account.session = accountSession{Token: "synthetic-replaced-session"}

	client.keepUnlinked(pairing.DeviceKeyID)
	client.pairingReplaced(pairing)
	status := client.Status()
	if status.PairedDevice != "" || status.State != "not paired" || !strings.Contains(status.LastError, "Replaced by a newer pairing") {
		t.Fatalf("status %+v", status)
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("the replaced pairing is still saved")
	}
	if saved, err := client.account.store.Read(); err != nil || !strings.Contains(string(saved), hex.EncodeToString(pairing.DeviceKeyID)) {
		t.Fatalf("a restart would forget it: %v", err)
	}

	offers := 0
	client.account.base = newOfferCounter(t, &offers)
	peer := accountDevice{Kind: "android", Approved: "now", Identity: accountIdentity{hex.EncodeToString(pairing.DeviceKeyID),
		base64.RawURLEncoding.EncodeToString(pairing.DeviceSigning), base64.RawURLEncoding.EncodeToString(pairing.DeviceAgreement)}}
	view := accountView{DeviceState: "approved", Devices: []accountDevice{peer}}
	client.account.Lock()
	client.reconcileAccountPairing(t.Context(), &view, true)
	client.account.Unlock()
	if offers != 0 || view.Paired {
		t.Fatal("the PC took the phone back by itself")
	}
	client.account.session.Replaced = ""
	client.account.Lock()
	client.reconcileAccountPairing(t.Context(), &view, true)
	client.account.Unlock()
	if offers != 1 {
		t.Fatalf("control: %d offers without the mark", offers)
	}
}

func newOfferCounter(t *testing.T, offers *int) string {
	server := newTicketServer(t)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			*offers++
		}
		w.WriteHeader(http.StatusForbidden) // counted and refused, so no join outlives the test
	})
	return server.URL
}
