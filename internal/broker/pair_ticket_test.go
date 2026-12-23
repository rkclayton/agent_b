package broker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// standInTickets is the server's ticket service: a ticket only once both ends have asked.
type standInTickets struct {
	PairTickets
	refuse   string // answer every request with this refusal
	forge    bool   // sign with a key that is not the server's
	replaces []map[string]string

	mu    sync.Mutex
	asked map[string]bool
}

func newStandInTickets(t *testing.T) *standInTickets {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	s := &standInTickets{asked: map[string]bool{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Role      string `json:"role"`
			Signing   string `json:"ed25519_public"`
			Agreement string `json:"x25519_public"`
			Peer      string `json:"peer_key_id"`
			Completes bool   `json:"completes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		signing, _ := base64.RawURLEncoding.DecodeString(body.Signing)
		agreement, _ := base64.RawURLEncoding.DecodeString(body.Agreement)
		own := hexID(KeyIDFor(signing, agreement))
		agent, device := own, body.Peer
		if body.Role == "device" {
			agent, device = device, agent
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked[body.Role] = true
		if s.refuse != "" || !body.Completes {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": s.refuse})
			return
		}
		if !s.asked["agent"] || !s.asked["device"] {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"waiting","expires_in_s":600}`))
			return
		}
		kid, now := sha256.Sum256(public), time.Now().UTC().Truncate(time.Second)
		payload := map[string]any{"v": 1, "kid": hex.EncodeToString(kid[:4]), "agent_key_id": agent, "device_key_id": device,
			"issued_at": now, "expires_at": now.Add(10 * time.Minute)}
		if s.replaces != nil {
			payload["replaces"] = s.replaces
		}
		raw, _ := json.Marshal(payload)
		key := private
		if s.forge {
			key = other
		}
		mark := ed25519.Sign(key, append([]byte("agentb/pair-ticket/v1\x00"), raw...))
		_ = json.NewEncoder(w).Encode(map[string]string{"ticket": base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mark)})
	}))
	t.Cleanup(server.Close)
	s.PairTickets = PairTickets{Base: server.URL, Key: base64.RawURLEncoding.EncodeToString(public)}
	return s
}

// pairOnce pairs a phone with a PC through the stand-in broker. The PC asks once just
// before its confirm, as the desktop does (item 3cy), unless it is silent.
func pairOnce(t *testing.T, service *standInTickets, given PairTickets, silentPC bool) (*DeviceClient, Identity, error) {
	t.Helper()
	b, pc, phone := newStandIn(t), newIdentity(t), newIdentity(t)
	code, _, err := NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	go func() {
		link, err := Dial(b.address)(ctx)
		if err != nil {
			return
		}
		_, _ = BeginPairing(link, pc, code, frames(ctx, link), func(offer PairingOffer) bool {
			if !silentPC {
				_, _ = AskPairTicket(ctx, service.Base, pc, "agent", offer.DeviceKeyID)
			}
			return true
		})
	}()
	for b.pairingStarted() == nil {
		if ctx.Err() != nil {
			t.Fatal("the PC never began pairing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	device := NewDeviceClient(phone, Pairing{})
	device.SetPairTickets(given)
	if _, err := device.BeginPair(ctx, Dial(b.address), code, nil); err != nil {
		t.Fatal(err)
	}
	return device, pc, device.ConfirmPair(ctx)
}

func frames(ctx context.Context, link Transport) func() (Frame, error) {
	return func() (Frame, error) {
		raw, err := link.Receive(ctx)
		if err != nil {
			return Frame{}, err
		}
		return Decode(raw)
	}
}

// Item 3da: a phone pairs with a checked ticket and with nothing else.
func TestAPhonePairsOnlyWithACheckedTicket3da(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		service := newStandInTickets(t)
		device, pc, err := pairOnce(t, service, service.PairTickets, false)
		if err != nil || hexID(device.Pairing().DeviceKeyID) != hexID(pc.KeyID()) {
			t.Fatalf("pairing %+v: %v", device.Pairing(), err)
		}
	})
	for name, test := range map[string]struct {
		change  func(*standInTickets)
		service func(*standInTickets) PairTickets
		want    string
	}{
		"no service":       {service: func(*standInTickets) PairTickets { return PairTickets{} }, want: TicketMissing},
		"unreachable":      {service: func(s *standInTickets) PairTickets { return PairTickets{Base: "http://127.0.0.1:1", Key: s.Key} }, want: TicketMissing},
		"bad signature":    {change: func(s *standInTickets) { s.forge = true }, want: TicketInvalid},
		"the built-in key": {service: func(s *standInTickets) PairTickets { return PairTickets{Base: s.Base} }, want: TicketInvalid},
		"refused":          {change: func(s *standInTickets) { s.refuse = "free_plan_limit" }, want: "free_plan_limit"},
		"an unknown word":  {change: func(s *standInTickets) { s.refuse = "something new" }, want: TicketMissing},
	} {
		t.Run(name, func(t *testing.T) {
			service := newStandInTickets(t)
			if test.change != nil {
				test.change(service)
			}
			given := service.PairTickets
			if test.service != nil {
				given = test.service(service)
			}
			device, _, err := pairOnce(t, service, given, false)
			var problem *Problem
			if !errors.As(err, &problem) || problem.Code != test.want {
				t.Fatalf("ended with %v, want %s", err, test.want)
			}
			if len(device.Pairing().PairingID) != 0 {
				t.Fatal("a refused pairing was kept")
			}
		})
	}
	t.Run("the PC never asks", func(t *testing.T) {
		service := newStandInTickets(t)
		device, _, err := pairOnce(t, service, service.PairTickets, true)
		if err == nil || len(device.Pairing().PairingID) != 0 {
			t.Fatalf("paired without a ticket: %v", err)
		}
	})
}

// Item 3da: the app is told which of its pairings the new one took the place of.
func TestThePhoneIsToldWhichPairingWasReplaced3da(t *testing.T) {
	service := newStandInTickets(t)
	service.replaces = []map[string]string{{"agent_key_id": "0123456789abcdef0123456789abcdef", "device_key_id": "ffff"}}
	b, pc, phone := newStandIn(t), newIdentity(t), newIdentity(t)
	code, _, _ := NewPairingCode()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// the agent's half is a phone here: both ends of this one use the shared client
	agentSide := make(chan error, 1)
	link, err := Dial(b.address)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, old, err := BeginTicketedPairing(ctx, link, pc, code, frames(ctx, link), nil, service.PairTickets)
		if err == nil && (len(old) != 1 || old[0].PeerKeyID != "ffff") {
			err = errors.New("the agent's half was not told")
		}
		agentSide <- err
	}()
	for b.pairingStarted() == nil && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	device, told := NewDeviceClient(phone, Pairing{}), []ReplacedPairing{}
	device.SetPairTickets(service.PairTickets)
	device.OnReplaced(func(old ReplacedPairing) { told = append(told, old) })
	if _, err := device.BeginPair(ctx, Dial(b.address), code, nil); err != nil {
		t.Fatal(err)
	}
	if err := device.ConfirmPair(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-agentSide; err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || told[0].PeerKeyID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("told %+v", told)
	}
}

// Item 3da: a phone taking the agent's half is refused the same way.
func TestThePhonesAgentHalfNeedsATicket3da(t *testing.T) {
	service := newStandInTickets(t)
	service.refuse = "free_plan_limit"
	b, pc, phone := newStandIn(t), newIdentity(t), newIdentity(t)
	code, _, _ := NewPairingCode()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	link, err := Dial(b.address)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() {
		_, _, err := BeginTicketedPairing(ctx, link, pc, code, frames(ctx, link), nil, service.PairTickets)
		ended <- err
	}()
	for b.pairingStarted() == nil && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := NewDeviceClient(phone, Pairing{}).BeginPair(ctx, Dial(b.address), code, nil); err != nil {
		t.Fatal(err)
	}
	var problem *Problem
	if err := <-ended; !errors.As(err, &problem) || problem.Code != "free_plan_limit" {
		t.Fatalf("ended with %v", err)
	}
}

// Item 3da: the notice on a link drops that pairing, and one about the phone's other PC
// leaves this link up.
func TestAReplacedNoticeNamesItsPairing3da(t *testing.T) {
	b, _, device := linkThroughStandIn(t, echo, func([]byte) {})
	told, closed := make(chan ReplacedPairing, 2), make(chan error, 1)
	device.OnReplaced(func(old ReplacedPairing) { told <- old })
	device.OnClosed(func(err error) { closed <- err })
	own := device.Pairing()
	next := func() ReplacedPairing {
		t.Helper()
		select {
		case old := <-told:
			return old
		case <-time.After(5 * time.Second):
			t.Fatal("the phone was not told")
			return ReplacedPairing{}
		}
	}
	notice := ErrorPayload{Code: PairingReplaced}
	b.sendTo("device", FrameError, notice)
	b.sendTo("device", FrameRevoked, revokePayload{PairingID: "00112233445566778899aabbccddeeff"})
	if old := next(); old.PairingID != "00112233445566778899aabbccddeeff" || old.PeerKeyID != "" {
		t.Fatalf("told %+v", old)
	}
	select {
	case err := <-closed:
		t.Fatalf("another PC's notice ended this link: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	b.sendTo("device", FrameError, notice)
	b.sendTo("device", FrameRevoked, revokePayload{PairingID: hexID(own.PairingID)})
	if old := next(); old.PairingID != hexID(own.PairingID) || old.PeerKeyID != hexID(own.DeviceKeyID) {
		t.Fatalf("told %+v", old)
	}
	if len(device.Pairing().PairingID) != 0 {
		t.Fatal("the replaced pairing was kept")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the link stayed up")
	}
}

// Item 3da: one service setting checks tickets and plan tokens; the server's own key is
// what is used when it names none.
func TestThePlanTokenIsCheckedWithTheServicesKey3da(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	phone, kid := newIdentity(t), sha256.Sum256(public)
	raw, _ := json.Marshal(map[string]any{"v": 1, "kid": hex.EncodeToString(kid[:4]), "key_id": hexID(phone.KeyID()), "plan": "free",
		"issued_at": time.Now().UTC(), "expires_at": time.Now().UTC().Add(time.Hour)})
	mark := ed25519.Sign(private, append([]byte("agentb/plan-token/v1\x00"), raw...))
	token := base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mark)
	device := NewDeviceClient(phone, Pairing{})
	if device.SetPlanToken(token) == nil {
		t.Fatal("the server's own key accepted a stand-in's token")
	}
	device.SetTicketService(TicketService{Key: base64.RawURLEncoding.EncodeToString(public)})
	if err := device.SetPlanToken(token); err != nil {
		t.Fatal(err)
	}
	if plan, known := device.planToken(); !known || plan.Plan != "free" {
		t.Fatalf("plan %+v", plan)
	}
}
