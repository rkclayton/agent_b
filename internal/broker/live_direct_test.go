package broker

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

// livePairDirect pairs a synthetic agent and device on the live broker, as the 2kq
// case does, and returns them with the teardown that revokes the pairing.
func livePairDirect(t *testing.T, ctx context.Context, address string) (Identity, Identity, []byte, *livePairingTeardown) {
	t.Helper()
	agent, device := newLiveIdentity(t), newLiveIdentity(t)
	pairAgent := dialLive(t, ctx, address, "agent", agent)
	pairDevice := dialLive(t, ctx, address, "device", device)
	code, raw, err := NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	pairAgent.send(t, FramePairBegin, pairBeginPayload{
		Role: "agent", CodeHash: hex.EncodeToString(CodeHash(raw)),
		Ed25519: base64.RawURLEncoding.EncodeToString(agent.SigningPublic()),
		X25519:  base64.RawURLEncoding.EncodeToString(agent.AgreementPublic()),
	})
	pairAgent.waitFor(t, FramePairWaiting, 20*time.Second)
	pairDevice.send(t, FramePairBegin, struct {
		Role    string `json:"role"`
		Ed25519 string `json:"ed25519_public"`
		X25519  string `json:"x25519_public"`
		Code    string `json:"code"`
	}{Role: "device", Code: code, Ed25519: base64.RawURLEncoding.EncodeToString(device.SigningPublic()), X25519: base64.RawURLEncoding.EncodeToString(device.AgreementPublic())})
	peerFrame := pairAgent.waitFor(t, FramePairPeer, 20*time.Second)
	pairDevice.waitFor(t, FramePairPeer, 20*time.Second)
	var peer PairPeerPayload
	if err := DecodeInto(peerFrame.Payload, &peer); err != nil {
		t.Fatal(err)
	}
	pairingID, err := hex.DecodeString(peer.PairingID)
	if err != nil {
		t.Fatal(err)
	}
	teardown := trackLivePairing(t, address, "agent", agent, pairingID)
	transcript := TranscriptHash(pairingID, agent.SigningPublic(), agent.AgreementPublic(), device.SigningPublic(), device.AgreementPublic())
	for _, side := range []struct {
		endpoint *liveEndpoint
		identity Identity
	}{{pairAgent, agent}, {pairDevice, device}} {
		side.endpoint.send(t, FramePairConfirm, pairConfirmPayload{
			PairingID: peer.PairingID, TranscriptHash: hex.EncodeToString(transcript),
			Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(side.identity.SigningSeed), transcript)),
		})
	}
	pairAgent.waitFor(t, FramePairComplete, 20*time.Second)
	pairDevice.waitFor(t, FramePairComplete, 20*time.Second)
	_ = pairAgent.transport.Close(1000, "paired")
	_ = pairDevice.transport.Close(1000, "paired")
	return agent, device, pairingID, teardown
}

// Item 34d checks 2-4 against the LIVE broker (v0.25.66 carries signaling on
// 0x50-0x54): a paired PC role and device role negotiate through the broker's
// real signaling, pin the direct route and carry the session on it; the
// pairing is revoked at the end. Candidates are loopback only, so nothing on
// this PC opens a LAN socket (no firewall question); the STUN half was proved
// from this PC by the server repository (O130: public_stun=answered).
//
//	$env:AGENTB_BROKER_LIVE = 'wss://<host>/v1/connect'; go test ./internal/broker -run LiveDirect
func TestLiveDirectRouteThroughTheBrokersSignaling34d(t *testing.T) {
	address := liveAddress(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	agentID, deviceID, pairingID, teardown := livePairDirect(t, ctx, address)
	_ = teardown // revokes the pairing in t.Cleanup

	replies := make(chan string, 8)
	agent := NewClient(agentID, Pairing{PairingID: pairingID, DeviceKeyID: deviceID.KeyID(), DeviceSigning: deviceID.SigningPublic(), DeviceAgreement: deviceID.AgreementPublic()},
		Dial(address), echoPrefix)
	agent.EnableDirect("")
	agent.directLoop = true
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = agent.Run(runCtx) }()
	for deadline := time.Now().Add(20 * time.Second); agent.Status().State != "holding"; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the agent did not reach holding: %+v", agent.Status())
		}
	}
	device := NewDeviceClient(deviceID, Pairing{PairingID: pairingID, DeviceKeyID: agentID.KeyID(), DeviceSigning: agentID.SigningPublic(), DeviceAgreement: agentID.AgreementPublic()})
	device.EnableDirect("")
	device.directLoop = true
	var routes []string
	device.OnRoute(func(route string) { routes = append(routes, route) })
	if err := device.Connect(runCtx, Dial(address), func(plaintext []byte) { replies <- string(plaintext) }, func(string) {}); err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	started := time.Now()
	for deadline := time.Now().Add(30 * time.Second); agent.Route() != "direct" || device.Route() != "direct"; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no direct route through the live broker: agent=%s device=%s status=%+v routes=%v", agent.Route(), device.Route(), agent.Status(), routes)
		}
	}
	t.Logf("LIVE DIRECT pinned %s after the device connected", time.Since(started).Round(time.Millisecond))
	for index := range 3 {
		text := fmt.Sprintf("over the live-signaled route %d", index)
		asked := time.Now()
		if err := device.Send(ctx, []byte(text)); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-replies:
			if !strings.HasSuffix(got, text) {
				t.Fatalf("reply %q", got)
			}
			t.Logf("LIVE DIRECT round trip %d: %s", index, time.Since(asked).Round(time.Millisecond))
		case <-time.After(20 * time.Second):
			t.Fatal("no reply on the direct route")
		}
	}
	// item 35k check 5: a unit over 1 MiB goes both ways on the live-signaled route and
	// arrives whole; the route refused anything over 64 KiB before
	large := make([]byte, 3<<20)
	for index := range large {
		large[index] = byte('a' + index%26)
	}
	asked := time.Now()
	if err := device.Send(ctx, large); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-replies:
		if got != "echo:"+string(large) {
			t.Fatalf("the 3 MiB unit came back as %d bytes and differs", len(got))
		}
		t.Logf("LIVE DIRECT 3 MiB both ways: %s, route %s", time.Since(asked).Round(time.Millisecond), device.Route())
	case <-time.After(60 * time.Second):
		t.Fatal("the 3 MiB unit did not come back on the direct route")
	}
}
