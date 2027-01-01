package broker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestScanVectors(t *testing.T) {
	s := new(ScanSecret)
	copy(s.key[:], "agentb-scan-proof-stand-in-01234")
	hash, _ := hex.DecodeString("613e0cc7ceaa18de57bcd84fc51f1079a8117eb2c586f8e6341ba9c329c09e78")
	for role, want := range map[string]string{"agent": "fQ4_pHslskNg4VlotfmgPLkcdLzujGrT1SVrjJrqn4w", "device": "gND70w7T3KYD2jp2FA3xWfrUUb_tIzLCAz4KUmSO5zs"} {
		if base64.RawURLEncoding.EncodeToString(s.proof(role, hash)) != want {
			t.Error(role)
		}
	}
	for _, tail := range []string{"&s=", "&s", "&s=bad", "&s=bad&s=bad"} {
		if _, err := readScan(pairingLinkPrefix + "c=x" + tail); err == nil {
			t.Error("invalid secret accepted")
		}
	}
}

func TestScanPairAndSend(t *testing.T) {
	for _, swap := range []string{"", "agent", "device"} {
		t.Run("swap-"+swap, func(t *testing.T) {
			b := newStandIn(t)
			tickets := newStandInTickets(t)
			pc, mobile := newIdentity(t), newIdentity(t)
			code, _, err := NewPairingCode()
			if err != nil {
				t.Fatal(err)
			}
			scan := NewScanSecret()
			link := scan.Link(code, pc.SigningPublic())
			_, marker, _ := strings.Cut(link, "&s=")
			b.mu.Lock()
			b.swapRole = swap
			b.observePair = func(f Frame) {
				if bytes.Contains(f.Payload, []byte(marker)) {
					t.Error("secret on wire")
				}
				if swap != "" && f.Type == FramePairConfirm {
					t.Error("confirmed substituted keys")
				}
			}
			b.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			dial := Dial(b.address)
			tr, err := dial(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tr.Close(1000, "end")
			result := make(chan error, 1)
			var paired Pairing
			go func() {
				var err error
				paired, err = BeginScanPairing(tr, pc, code, scan, func() (Frame, error) {
					raw, e := tr.Receive(ctx)
					if e != nil {
						return Frame{}, e
					}
					return Decode(raw)
				}, func(o PairingOffer) bool {
					if !o.ScanVerified || o.Fingerprint != "" {
						t.Error("manual comparison requested")
						return false
					}
					_, e := AskPairTicket(ctx, tickets.Base, pc, "agent", o.DeviceKeyID)
					return e == nil
				})
				result <- err
			}()
			for b.pairingStarted() == nil {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(time.Millisecond * 10):
				}
			}
			d := NewDeviceClient(mobile, Pairing{})
			defer d.Close()
			d.SetPairTickets(tickets.PairTickets)
			if err := d.SetClient("android/1.2.3"); err != nil {
				t.Fatal(err)
			}
			fp, deviceErr := d.BeginPairLink(ctx, dial, link)
			agentErr := <-result
			if swap != "" {
				if agentErr == nil || deviceErr == nil || len(paired.PairingID) != 0 || len(d.Pairing().PairingID) != 0 {
					t.Fatal("swap paired")
				}
				return
			}
			if fp != "" || deviceErr != nil || agentErr != nil || len(paired.PairingID) != 16 || !bytes.Equal(paired.PairingID, d.Pairing().PairingID) {
				t.Fatalf("pair %v / %v", agentErr, deviceErr)
			}
			other := NewDeviceClient(newIdentity(t), Pairing{})
			defer other.Close()
			if err := other.SetClient("android/1.2.3"); err != nil {
				t.Fatal(err)
			}
			if _, err := other.BeginPairLink(ctx, dial, link); err == nil {
				t.Fatal("spent code accepted")
			}
			agent := NewClient(pc, paired, dial, echo)
			done := make(chan struct{})
			go func() { defer close(done); _ = agent.Run(ctx) }()
			defer func() { cancel(); <-done }()
			for agent.Status().State != "holding" {
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(time.Millisecond * 10):
				}
			}
			ready := make(chan struct{}, 1)
			reply := make(chan string, 1)
			if err := d.Connect(ctx, dial, func(p []byte) { reply <- string(p) }, func(line string) {
				if strings.HasPrefix(line, "session ") {
					select {
					case ready <- struct{}{}:
					default:
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-ready:
			}
			if err := d.Send(ctx, []byte("test")); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case got := <-reply:
				if got != "echo: test" {
					t.Error(got)
				}
			}
		})
	}
}
