package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"harness/internal/broker"
)

// pairingBroker is the broker as a pairing PC meets it. Like the real one it tells the PC
// nothing when the phone leaves after the fingerprints were shown.
type pairingBroker struct {
	mu       sync.Mutex
	incoming chan []byte
	closed   bool
	confirms int
	begun    func()               // once PAIR_WAITING was answered
	answer   func(*pairingBroker) // on PAIR_CONFIRM
}

func (b *pairingBroker) push(kind byte, body map[string]any) {
	frame, _ := broker.Encode(kind, body)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.incoming <- frame
	}
}

func (b *pairingBroker) Send(raw []byte) error {
	frame, err := broker.Decode(raw)
	if err != nil {
		return err
	}
	switch frame.Type {
	case broker.FramePairBegin:
		b.push(broker.FramePairWaiting, map[string]any{"expires_at": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)})
		b.begun()
	case broker.FramePairConfirm:
		b.mu.Lock()
		b.confirms++
		b.mu.Unlock()
		if b.answer != nil {
			b.answer(b)
		}
	}
	return nil
}

func (b *pairingBroker) Receive(ctx context.Context) ([]byte, error) {
	select {
	case frame, ok := <-b.incoming:
		if !ok {
			return nil, context.Canceled
		}
		return frame, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *pairingBroker) Close(int, string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		close(b.incoming)
	}
	return nil
}

func (b *pairingBroker) confirmed() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.confirms
}

const standInPairingID = "000102030405060708090a0b0c0d0e0f"

// offerPhone is a phone entering the code: the broker tells the PC of it.
func (b *pairingBroker) offerPhone(phone broker.Pairing) {
	b.push(broker.FramePairPeer, map[string]any{"pairing_id": standInPairingID, "peer_key_id": hex.EncodeToString(phone.DeviceKeyID),
		"peer_ed25519_public": base64.RawURLEncoding.EncodeToString(phone.DeviceSigning), "peer_x25519_public": base64.RawURLEncoding.EncodeToString(phone.DeviceAgreement)})
}

func phoneCompletes(b *pairingBroker) {
	b.push(broker.FramePairComplete, map[string]any{"pairing_id": standInPairingID})
}

func brokerSays(code string) func(*pairingBroker) {
	return func(b *pairingBroker) { b.push(broker.FrameError, map[string]any{"code": code, "detail": "stand-in"}) }
}

func pairingPC(t *testing.T, plan, refuse string, answer func(*pairingBroker)) (*BrokerClient, broker.Pairing, chan *pairingBroker) {
	t.Helper()
	server := newTicketServer(t)
	server.plan, server.refuse = plan, refuse
	client, phone := ticketedPC(t, server)
	client.pairingLog = t.TempDir() + "/pairing.log"
	dialed := make(chan *pairingBroker, 16)
	client.dial = func(context.Context) (broker.Transport, error) {
		b := &pairingBroker{incoming: make(chan []byte, 16), answer: answer}
		b.begun = func() { dialed <- b }
		return b, nil
	}
	return client, phone, dialed
}

// pairAs begins a pairing, lets the phone enter the code and waits for its fingerprints.
func pairAs(t *testing.T, client *BrokerClient, phone broker.Pairing, dialed chan *pairingBroker) (*pairingBroker, broker.PairingOffer) {
	t.Helper()
	t.Cleanup(func() {
		_ = client.CancelPairing()
		client.mu.Lock()
		client.stopSessionLocked()
		client.mu.Unlock()
	})
	if _, err := client.BeginPairing(); err != nil {
		t.Fatal(err)
	}
	b := <-dialed
	b.offerPhone(phone)
	return b, shownOffer(t, client)
}

func shownOffer(t *testing.T, client *BrokerClient) (offer broker.PairingOffer) {
	t.Helper()
	until(t, "no fingerprints were shown", func() bool { offer, _ = client.PairingOffer(); return offer.Fingerprint != "" })
	return offer
}

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for limit := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatal(what)
		}
	}
}

// The way that gave the user's words: the phone leaves after the fingerprints were shown and
// the broker says nothing. The card's button goes with the first press, and the attempt ends
// with its reason and a fresh code.
func TestAPhoneThatLeavesEndsWithItsReason3dg(t *testing.T) {
	for _, plan := range []string{"free", "paid"} {
		client, phone, dialed := pairingPC(t, plan, "", nil)
		client.phoneWait = 300 * time.Millisecond
		b, offer := pairAs(t, client, phone, dialed)
		if !client.ConfirmPairing(offer.PairingID) {
			t.Fatal("the shown offer was not confirmed")
		}
		if waiting, _ := client.PairingOffer(); !waiting.Confirmed {
			t.Fatal("the card still asks after the press")
		}
		if client.ConfirmPairing(offer.PairingID) || client.ConfirmPairing(offer.PairingID) {
			t.Fatal("a second press was taken")
		}
		until(t, "the pairing never said that the phone left", func() bool { return client.pairingEnded() == endedPhoneLeft })
		until(t, "no fresh code", func() bool {
			next, live := client.PairingOffer()
			return live && next.Code != "" && next.Code != offer.Code && next.Fingerprint == ""
		})
		if b.confirmed() != 1 {
			t.Fatalf("%d confirms were sent", b.confirmed())
		}
	}
}

// A press before a phone's offer, or for another offer, confirms nothing, then or later.
func TestAnEarlyConfirmIsNotKept3dg(t *testing.T) {
	client, phone, dialed := pairingPC(t, "paid", "", phoneCompletes)
	if client.ConfirmPairing(standInPairingID) {
		t.Fatal("confirmed with no pairing under way")
	}
	if _, err := client.BeginPairing(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.CancelPairing() })
	if client.ConfirmPairing("") || client.ConfirmPairing(standInPairingID) {
		t.Fatal("confirmed before a phone's offer")
	}
	b := <-dialed
	b.offerPhone(phone)
	offer := shownOffer(t, client)
	if client.ConfirmPairing("ff0102030405060708090a0b0c0d0e0f") {
		t.Fatal("confirmed for another offer")
	}
	time.Sleep(200 * time.Millisecond)
	if now, _ := client.PairingOffer(); b.confirmed() != 0 || now.Confirmed || now.PairingID != offer.PairingID {
		t.Fatal("an early press confirmed the phone")
	}
}

// A second phone on this PC: it pairs on either plan (on Free the server's ticket lets it
// take the first one's place), and a full plan that cannot replace says so and leaves the
// first phone as it was. The second PC of one phone is the same exchange seen from that PC.
func TestASecondPhoneOrPCPairsOrSaysWhy3dg(t *testing.T) {
	first := broker.Pairing{PairingID: bytes.Repeat([]byte{1}, 16), DeviceKeyID: bytes.Repeat([]byte{2}, 16), DeviceSigning: bytes.Repeat([]byte{3}, 32), DeviceAgreement: bytes.Repeat([]byte{4}, 32)}
	for _, plan := range []string{"free", "paid"} {
		for name, held := range map[string]*broker.Pairing{"second phone": &first, "second PC": nil} {
			t.Run(plan+" "+name, func(t *testing.T) {
				client, phone, dialed := pairingPC(t, plan, "", phoneCompletes)
				client.pairing, client.device = held, "phone"
				_, offer := pairAs(t, client, phone, dialed)
				client.ConfirmPairing(offer.PairingID)
				until(t, "the pairing did not complete", func() bool {
					client.mu.Lock()
					defer client.mu.Unlock()
					return client.pairing != nil && string(client.pairing.DeviceKeyID) == string(phone.DeviceKeyID)
				})
				if client.pairingEnded() != "" {
					t.Fatalf("a completed pairing says %q", client.pairingEnded())
				}
			})
		}
	}
	for name, setup := range map[string]struct {
		refuse string
		answer func(*pairingBroker)
	}{"the server refuses the ticket": {refuse: "free_plan_limit"}, "the broker refuses the pair": {answer: brokerSays("free_plan_limit")}} {
		t.Run(name, func(t *testing.T) {
			client, phone, dialed := pairingPC(t, "free", setup.refuse, setup.answer)
			client.pairing, client.device = &first, "phone"
			client.status = broker.Status{State: "holding"}
			_, offer := pairAs(t, client, phone, dialed)
			client.ConfirmPairing(offer.PairingID)
			until(t, "the card never named the plan", func() bool { return client.pairingEnded() == endedPlanLimit })
			client.mu.Lock()
			defer client.mu.Unlock()
			if client.pairing != &first || client.status.State != "holding" {
				t.Fatalf("the first phone was disturbed: %+v", client.status)
			}
		})
	}
}

// The card does not go on asking about a pairing the broker has ended, and says which end it was.
func TestFingerprintsGoWithTheirPairing3dg(t *testing.T) {
	for want, end := range map[string]func(*pairingBroker){
		endedConnection: func(b *pairingBroker) { _ = b.Close(1000, "") },
		endedOther:      brokerSays("rate_limited"),
	} {
		client, phone, dialed := pairingPC(t, "paid", "", nil)
		b, offer := pairAs(t, client, phone, dialed)
		end(b)
		until(t, "the card kept the fingerprints or gave no reason, not: "+want, func() bool {
			now, _ := client.PairingOffer()
			return now.Fingerprint == "" && client.pairingEnded() == want
		})
		if client.ConfirmPairing(offer.PairingID) {
			t.Fatal("an ended pairing was confirmed")
		}
	}
	if _, text := pairingEnd(errPairingEnded, broker.PairingOffer{PairingID: standInPairingID, ExpiresAt: "2020-01-01T00:00:00Z"}); text != endedExpired {
		t.Fatalf("an expired code says %q", text)
	}
}

// Cancel after his press keeps nothing, even when the phone finishes in the same moment.
func TestCancelAfterTheConfirmKeepsNoPairing3dg(t *testing.T) {
	client, phone, dialed := pairingPC(t, "paid", "", nil)
	b, offer := pairAs(t, client, phone, dialed)
	client.ConfirmPairing(offer.PairingID)
	until(t, "nothing was confirmed", func() bool { return b.confirmed() == 1 })
	if err := client.CancelPairing(); err != nil {
		t.Fatal(err)
	}
	phoneCompletes(b)
	time.Sleep(300 * time.Millisecond)
	if status := client.Status(); status.PairedDevice != "" {
		t.Fatal("a cancelled pairing was kept")
	}
}
