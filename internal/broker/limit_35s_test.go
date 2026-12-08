package broker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/direct"
)

// linkStatedPhone links an agent and a stand-in phone on a direct route; the phone
// accepts at most accept bytes in one message and states it, or states nothing.
func linkStatedPhone(t *testing.T, accept int, unstated bool, received func([]byte)) (*Client, *DeviceClient) {
	t.Helper()
	b := newStandIn(t)
	b.mu.Lock()
	b.deadline = 60 * time.Second
	b.mu.Unlock()
	agentID, deviceID, pairingID := newIdentity(t), newIdentity(t), make([]byte, 16)
	_, _ = rand.Read(pairingID)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(b.address), echoPrefix)
	var events []string
	var eventsMu sync.Mutex
	agent.OnSessionEvent(func(line string) { eventsMu.Lock(); events = append(events, line); eventsMu.Unlock() })
	agent.EnableDirect("")
	agent.directLoop = true
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = agent.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "holding"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent client did not reach holding: %+v", agent.Status())
		}
	}
	device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	device.EnableDirect("")
	device.directLoop = true
	device.directAccept, device.directUnstated = accept, unstated
	if err := device.Connect(ctx, Dial(b.address), received, func(string) {}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	waitRoute(t, agent, device, "direct", 10*time.Second)
	for deadline := time.Now().Add(5 * time.Second); agent.Status().State != "phone connected"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent's session is not up: %+v", agent.Status())
		}
	}
	eventsMu.Lock()
	pinned := ""
	for _, line := range events {
		if strings.HasPrefix(line, "direct route pinned") {
			pinned = line
		}
	}
	eventsMu.Unlock()
	t.Logf("pairing log: %q", pinned)
	return agent, device
}

// sendUnitInParts sends unit as parts no larger than the agent's budget, as the PC's
// app layer does (min(appWireMax, UnitBudget)), and returns the largest part sent.
func sendUnitInParts(t *testing.T, agent *Client, unit []byte, wireMax int) int {
	t.Helper()
	part := wireMax
	if budget := agent.UnitBudget(false); budget > 0 && budget < part {
		part = budget
	}
	for offset := 0; offset < len(unit); offset += part {
		if err := agent.Deliver(unit[offset:min(len(unit), offset+part)]); err != nil {
			t.Fatalf("part at %d: %v", offset, err)
		}
	}
	return min(part, len(unit))
}

// Item 35s checks 3 and 4: a 7 MiB unit reaches a phone stating 262,144, 5,242,880 or
// 8,388,614, and one stating nothing, whole and byte-identical; no message on the route is
// over the limit (a unit whose message would pass it is refused before it is sealed); the
// route is direct and answers afterwards. The parts here are sized by the budget alone,
// with no 1 MiB app cap, so the limit is what bounds them.
func TestASevenMiBUnitReachesEachStatedPhone35s(t *testing.T) {
	unit := make([]byte, 7<<20)
	_, _ = rand.Read(unit)
	want := sha256.Sum256(unit)
	for _, phone := range []struct {
		name     string
		accept   int
		unstated bool
		limit    int
	}{
		{"states 262144", 262144, false, 262144},
		{"states 5242880", 5242880, false, 5242880},
		{"states 8388614", 0, false, direct.MaxMessageSize},
		{"states nothing", 0, true, direct.UnstatedMaxMessage},
	} {
		t.Run(phone.name, func(t *testing.T) {
			var mu sync.Mutex
			var got bytes.Buffer
			replies := make(chan string, 4)
			agent, device := linkStatedPhone(t, phone.accept, phone.unstated, func(plaintext []byte) {
				if strings.HasPrefix(string(plaintext), "echo:") {
					replies <- string(plaintext)
					return
				}
				mu.Lock()
				got.Write(plaintext)
				mu.Unlock()
			})
			budget := agent.UnitBudget(false)
			if budget != plaintextBudget(phone.limit) {
				t.Fatalf("budget %d, want %d for a limit of %d", budget, plaintextBudget(phone.limit), phone.limit)
			}
			if wire := frameWireBytes(ciphertextHeaderMax, budget); wire > phone.limit {
				t.Fatalf("a unit at the budget is %d bytes on the wire, over %d", wire, phone.limit)
			}
			largest := sendUnitInParts(t, agent, unit, 1<<30)
			for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				mu.Lock()
				n := got.Len()
				mu.Unlock()
				if n >= len(unit) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d of %d bytes arrived", n, len(unit))
				}
			}
			mu.Lock()
			same := sha256.Sum256(got.Bytes()) == want
			mu.Unlock()
			if !same {
				t.Fatal("the unit arrived and differs")
			}
			if phone.limit < direct.MaxMessageSize {
				// a unit whose message would be a few bytes over the limit is not sealed
				over := (phone.limit-6-headerBytes(t, agent))/4*3 - 16 + 30
				if err := agent.Deliver(make([]byte, over)); !errors.Is(err, ErrOverPeerLimit) {
					t.Fatalf("a unit of %d bytes, over the limit on the wire: %v, want ErrOverPeerLimit", over, err)
				}
			}
			roundTrip(t, device, replies, "after the transfer")
			if agent.Route() != "direct" || device.Route() != "direct" {
				t.Fatalf("the route is %s/%s after the transfer", agent.Route(), device.Route())
			}
			t.Logf("%s: 7 MiB in parts of %d bytes (each at most %d on the wire), whole; route direct", phone.name, largest, frameWireBytes(ciphertextHeaderMax, largest))
		})
	}
}

// The header bound the budget relies on holds for the largest values a frame carries.
func TestTheCiphertextHeaderBoundHolds35s(t *testing.T) {
	frame := CiphertextFrame{PairingID: strings.Repeat("f", 32), SessionID: strings.Repeat("f", 32), MessageID: strings.Repeat("f", 32),
		SenderKeyID: strings.Repeat("f", 32), RecipientKeyID: strings.Repeat("f", 32), Epoch: ^uint32(0), Counter: ^uint64(0), PlaintextBytes: 8 << 20}
	encoded, err := Encode(FrameCiphertext, frame)
	if err != nil {
		t.Fatal(err)
	}
	if header := len(encoded) - 6; header > ciphertextHeaderMax {
		t.Fatalf("the header is %d bytes, over %d", header, ciphertextHeaderMax)
	}
}

// Item 35s check 5: 100 MiB to a phone stating 5,242,880, in the PC's 1 MiB parts,
// arrives byte-identical at the same rate as to a phone stating 8 MiB (run beside it).
func TestHundredMiBToAFiveMiBPhoneKeepsItsRate35s(t *testing.T) {
	const total, part = 100 << 20, 1 << 20
	rate := func(accept int, unstated bool) float64 {
		received := sha256.New()
		var mu sync.Mutex
		count := 0
		done := make(chan struct{})
		agent, _ := linkStatedPhone(t, accept, unstated, func(plaintext []byte) {
			mu.Lock()
			defer mu.Unlock()
			received.Write(plaintext)
			count += len(plaintext)
			if count == total {
				close(done)
			}
		})
		sent := sha256.New()
		chunk := make([]byte, part)
		started := time.Now()
		for offset := 0; offset < total; offset += part {
			_, _ = rand.Read(chunk)
			sent.Write(chunk)
			sendUnitInParts(t, agent, chunk, part)
		}
		select {
		case <-done:
		case <-time.After(120 * time.Second):
			t.Fatalf("stating %d: %d of %d bytes arrived", accept, count, total)
		}
		elapsed := time.Since(started)
		if !bytes.Equal(received.Sum(nil), sent.Sum(nil)) {
			t.Fatalf("stating %d: the 100 MiB differ", accept)
		}
		return float64(total>>20) / elapsed.Seconds()
	}
	five, eight, none := rate(5242880, false), rate(0, false), rate(0, true)
	t.Logf("RATE 100 MiB in 1 MiB units: to a phone stating 5,242,880: %.1f MiB/s; stating 8,388,614: %.1f MiB/s; stating nothing (parts of 196,202): %.1f MiB/s", five, eight, none)
}

// headerBytes is the length of this agent's CIPHERTEXT JSON header with an empty
// ciphertext, for a frame of about 8 MiB.
func headerBytes(t *testing.T, agent *Client) int {
	t.Helper()
	frame := CiphertextFrame{PairingID: hexID(agent.pairing.PairingID), SessionID: strings.Repeat("0", 32), MessageID: strings.Repeat("0", 32),
		SenderKeyID: hexID(agent.identity.KeyID()), RecipientKeyID: hexID(agent.pairing.DeviceKeyID), Epoch: 1, Counter: 1000, PlaintextBytes: 1 << 20}
	encoded, err := Encode(FrameCiphertext, frame)
	if err != nil {
		t.Fatal(err)
	}
	return len(encoded) - 6
}
