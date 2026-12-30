package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"harness/internal/broker"
)

func TestRemovingPhoneClosesOfflineLAN774(t *testing.T) {
	root := t.TempDir()
	host, err := NewBrokerClient("ws://127.0.0.1:1", root)
	if err != nil {
		t.Fatal(err)
	}
	offline := func(context.Context) (broker.Transport, error) { return nil, errors.New("broker offline") }
	host.dial = offline
	server, _, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	host.server = server
	t.Cleanup(host.closePhoneRemovalWorker)
	phoneID := broker.Identity{SigningSeed: bytes.Repeat([]byte{3}, 32), Agreement: bytes.Repeat([]byte{4}, 32)}
	id := bytes.Repeat([]byte{1}, 16)
	pairing := broker.Pairing{PairingID: id, DeviceKeyID: phoneID.KeyID(), DeviceSigning: phoneID.SigningPublic(), DeviceAgreement: phoneID.AgreementPublic()}
	if err := host.savePairing(pairing); err != nil {
		t.Fatal(err)
	}
	host.pairing, host.device = &pairing, "phone"
	host.EnableLAN(func() (bool, error) { return true, nil }, nil, nil, nil)
	host.lan.listen = func(string, string) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
	host.startSession(pairing)
	t.Cleanup(func() {
		host.mu.Lock()
		host.stopSessionLocked()
		done := host.sessionDone
		host.mu.Unlock()
		<-done
	})
	address := host.lan.listener.Addr().String()
	newPhone := func() *broker.DeviceClient {
		phone := broker.NewDeviceClient(phoneID, broker.Pairing{PairingID: id, DeviceKeyID: host.identity.KeyID(), DeviceSigning: host.identity.SigningPublic(), DeviceAgreement: host.identity.AgreementPublic()})
		phone.EnableDirect("")
		phone.SetLAN([]string{address}, nil)
		t.Cleanup(phone.Close)
		return phone
	}
	phone := newPhone()
	closed := make(chan struct{}, 1)
	phone.OnClosed(func(error) { closed <- struct{}{} })
	routes := make(chan string, 4)
	phone.OnRoute(func(route string) { routes <- route })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := phone.Connect(ctx, offline, func([]byte) {}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	select {
	case route := <-routes:
		if route != broker.RouteLAN {
			t.Fatalf("fixture did not connect on LAN: %s", route)
		}
	case <-ctx.Done():
		t.Fatal("the LAN fixture did not become ready")
	}
	if err := host.RevokePairing(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("the revoked LAN session was not closed")
	}
	if err := newPhone().Connect(ctx, offline, func([]byte) {}, func(string) {}); err == nil {
		t.Fatal("the removed phone reconnected")
	}
	restarted, err := NewBrokerClient("ws://127.0.0.1:1", root)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.pairing != nil || restarted.Status().PairedDevice != "" || !bytes.Equal(restarted.IdentityKey(), host.IdentityKey()) {
		t.Fatal("the removed pairing or a different identity was restored")
	}
	if len(restarted.removals.pending) != 1 || restarted.removals.pending[0] != hex.EncodeToString(id) {
		t.Fatal("the pending removal did not survive restart")
	}
	restarted.server, restarted.dial = server, offline
	restarted.startSession(pairing)
	if restarted.client != nil || newPhone().Connect(ctx, offline, func([]byte) {}, func(string) {}) == nil {
		t.Fatal("the removed phone reconnected after restart")
	}

	next := pairing
	next.PairingID = bytes.Repeat([]byte{2}, 16)
	if err := restarted.savePairing(next); err != nil {
		t.Fatal(err)
	}
	restarted.pairing = &next
	var notified []string
	restarted.dial = func(context.Context) (broker.Transport, error) {
		transport := &pairingLogTransport{incoming: make(chan []byte, 1)}
		var hello struct {
			ConnectionID string `json:"connection_id"`
		}
		transport.onSend = func(frame broker.Frame) {
			switch frame.Type {
			case broker.FrameHello:
				if err := json.Unmarshal(frame.Payload, &hello); err != nil {
					t.Fatal(err)
				}
				transport.incoming <- encodedFrame(t, broker.FrameChallenge, map[string]string{"connection_id": hello.ConnectionID, "challenge": base64.RawURLEncoding.EncodeToString(make([]byte, 32))})
			case broker.FrameAuth:
				transport.incoming <- encodedFrame(t, broker.FrameReady, map[string]string{"connection_id": hello.ConnectionID})
			case broker.FramePCTombstone:
				var payload map[string]string
				if err := json.Unmarshal(frame.Payload, &payload); err != nil {
					t.Fatal(err)
				}
				if payload["source"] != "pc_settings" || payload["pairing_id"] != hex.EncodeToString(id) {
					t.Fatal("notification targeted a different pairing")
				}
				notified = append(notified, payload["pairing_id"])
				transport.incoming <- encodedFrame(t, broker.FramePCTombstoned, map[string]string{"key_id": hex.EncodeToString(host.identity.KeyID()), "pairing_id": payload["pairing_id"]})
			}
		}
		return transport, nil
	}
	for range 2 {
		transport, err := restarted.dialPairedPhone(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_ = transport.Close(1000, "fixture")
	}
	loaded, pending, err := readBrokerPairingState(restarted.pairingStore)
	if err != nil || loaded == nil || !bytes.Equal(loaded.PairingID, next.PairingID) || len(pending) != 0 || len(notified) != 1 {
		t.Fatalf("old removal was not confirmed once while retaining the new pairing: %v", err)
	}
}

func TestPhoneRemovalStoreAtBound774(t *testing.T) {
	host, err := NewBrokerClient("ws://127.0.0.1:1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxPendingPhoneRemovals {
		host.removals.pending = append(host.removals.pending, fmt.Sprintf("%032x", i+1))
	}
	started := time.Now()
	if err := host.writeBrokerPairingState(nil); err != nil {
		t.Fatal(err)
	}
	_, pending, err := readBrokerPairingState(host.pairingStore)
	elapsed := time.Since(started)
	if err != nil || len(pending) != maxPendingPhoneRemovals {
		t.Fatalf("read back %d pending removals: %v", len(pending), err)
	}
	raw, err := host.pairingStore.Read()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d pending IDs, %d record bytes, protected write and read in %s", len(pending), len(raw), elapsed)
}

func TestOfflineUninstallClearsPairingBeforeNotification774(t *testing.T) {
	root := t.TempDir()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := "ws://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	host, err := NewBrokerClient(address, root)
	if err != nil {
		t.Fatal(err)
	}
	id := bytes.Repeat([]byte{1}, 16)
	pairing := broker.Pairing{PairingID: id, DeviceKeyID: id, DeviceSigning: make([]byte, 32), DeviceAgreement: make([]byte, 32)}
	if err := host.savePairing(pairing); err != nil {
		t.Fatal(err)
	}
	if err := RetireBrokerInstallation(t.Context(), address, root); err == nil {
		t.Fatal("the offline broker confirmed retirement")
	}
	restored, pending, err := readBrokerPairingState(host.pairingStore)
	if err != nil || restored != nil || len(pending) != 1 || pending[0] != hex.EncodeToString(id) {
		t.Fatalf("the uninstall did not save the local removal: %v", err)
	}
}
