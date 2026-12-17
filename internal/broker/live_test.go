package broker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/quietproc"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Item 2kq's acceptance, against the LIVE broker: pair, authenticate, establish a peer
// session, round-trip a message, reconnect as a new session, revoke, and leave nothing
// paired.
//
// It is opt-in because it reaches a machine that is not this one:
//
//	$env:AGENTB_BROKER_LIVE = 'wss://<host>:<port>'; go test ./internal/broker -run Live
//
// Without it the case says what it would have done and why it did not, rather than
// passing silently and implying a proof nobody performed. The device side is a
// SYNTHETIC one played here with this package's own primitives — which is what the
// acceptance allows when the phone is not in the room — so what this proves is the WIRE
// against the real broker. The client's own behaviour is proved by the scripted cases.

func liveAddress(t *testing.T) string {
	t.Helper()
	address := strings.TrimSpace(os.Getenv("AGENTB_BROKER_LIVE"))
	if address == "" {
		t.Skip("SKIPPED live broker case: AGENTB_BROKER_LIVE is not set. It dials a broker on another machine and pairs a synthetic device with it; set the address to run it.")
	}
	return address
}

type liveEndpoint struct {
	role      string
	identity  Identity
	transport Transport
	frames    chan Frame
	errs      chan error
	// Item 2pv: what crossed the public broker to this endpoint as ciphertext.
	wireBytes, wireFrames atomic.Int64
}

// livePairingTeardown owns every pairing a non-local proof creates. The ID is written
// immediately, rather than only through testing's buffered log, so a killed proof leaves
// the operator something that can be revoked by hand. Cleanup uses the normal authenticated
// REVOKE and does not call the pairing complete until the broker acknowledges REVOKED.
type livePairingTeardown struct {
	t         *testing.T
	address   string
	role      string
	identity  Identity
	pairingID []byte
	revoked   bool
}

func announceLivePairing(writer io.Writer, pairingID string) {
	fmt.Fprintf(writer, "LIVE pairing %s pending teardown\n", pairingID)
}

func trackLivePairing(t *testing.T, address, role string, identity Identity, pairingID []byte) *livePairingTeardown {
	t.Helper()
	guard := &livePairingTeardown{t: t, address: address, role: role, identity: identity, pairingID: append([]byte(nil), pairingID...)}
	announceLivePairing(os.Stderr, hex.EncodeToString(pairingID))
	t.Cleanup(guard.cleanup)
	return guard
}

func (g *livePairingTeardown) cleanup() {
	if g.revoked {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	endpoint := dialLive(g.t, ctx, g.address, g.role, g.identity)
	defer func() { _ = endpoint.transport.Close(1000, "pairing teardown") }()
	endpoint.authenticate(g.t)
	g.revokeOn(endpoint)
}

func (g *livePairingTeardown) revokeOn(endpoint *liveEndpoint) {
	g.t.Helper()
	if g.revoked {
		return
	}
	if err := Revoke(endpoint.transport, g.identity, g.pairingID); err != nil {
		g.t.Fatalf("pairing %x could not be revoked: %v", g.pairingID, err)
	}
	endpoint.waitFor(g.t, FrameRevoked, 20*time.Second)
	g.acknowledged()
}

func (g *livePairingTeardown) acknowledged() {
	g.t.Helper()
	g.revoked = true
	fmt.Fprintf(os.Stderr, "LIVE pairing %x revoked\n", g.pairingID)
}

func dialLive(t *testing.T, ctx context.Context, address, role string, identity Identity) *liveEndpoint {
	t.Helper()
	transport, err := Dial(address)(ctx)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	endpoint := &liveEndpoint{role: role, identity: identity, transport: transport, frames: make(chan Frame, 32), errs: make(chan error, 1)}
	go func() {
		for {
			raw, err := transport.Receive(ctx)
			if err != nil {
				endpoint.errs <- err
				return
			}
			frame, err := Decode(raw)
			if err != nil {
				endpoint.errs <- err
				return
			}
			if frame.Type == FrameCiphertext {
				endpoint.wireBytes.Add(int64(len(raw)))
				endpoint.wireFrames.Add(1)
			}
			endpoint.frames <- frame
		}
	}()
	return endpoint
}

func (e *liveEndpoint) send(t *testing.T, frameType byte, payload any) {
	t.Helper()
	frame, err := Encode(frameType, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.transport.Send(frame); err != nil {
		t.Fatal(err)
	}
}

func (e *liveEndpoint) next(t *testing.T, timeout time.Duration) Frame {
	t.Helper()
	// A broker may write a final ERROR and immediately close. Prefer the decoded frame
	// already queued by the receiver over the EOF it observed on its following read.
	select {
	case frame := <-e.frames:
		return frame
	default:
	}
	select {
	case frame := <-e.frames:
		if frame.Type == FrameError {
			var problem ErrorPayload
			_ = DecodeInto(frame.Payload, &problem)
			t.Logf("%s got broker ERROR: %s %s (fatal=%t)", e.role, problem.Code, problem.Detail, problem.Fatal)
		}
		return frame
	case err := <-e.errs:
		select {
		case frame := <-e.frames:
			return frame
		case <-time.After(100 * time.Millisecond):
		}
		t.Fatalf("%s connection ended: %v", e.role, err)
		return Frame{}
	case <-time.After(timeout):
		t.Fatalf("%s: the broker sent nothing", e.role)
		return Frame{}
	}
}

// waitFor skips frames until the one the scenario is looking for, which is what an
// endpoint does: a PING or a QUEUED arriving mid-flow is not a failure.
func (e *liveEndpoint) waitFor(t *testing.T, frameType byte, timeout time.Duration) Frame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		frame := e.next(t, time.Until(deadline))
		if frame.Type == frameType {
			return frame
		}
		t.Logf("%s skipped frame 0x%02x while waiting for 0x%02x", e.role, frame.Type, frameType)
	}
	t.Fatalf("%s never received frame 0x%02x", e.role, frameType)
	return Frame{}
}

// authenticate is the normal connection handshake every endpoint uses after pairing.
func (e *liveEndpoint) authenticate(t *testing.T) string {
	t.Helper()
	connectionID := make([]byte, 16)
	if _, err := rand.Read(connectionID); err != nil {
		t.Fatal(err)
	}
	e.send(t, FrameHello, helloPayload{
		Role: e.role, ConnectionID: hex.EncodeToString(connectionID), KeyID: hex.EncodeToString(e.identity.KeyID()),
		Ed25519: base64.RawURLEncoding.EncodeToString(e.identity.SigningPublic()),
		X25519:  base64.RawURLEncoding.EncodeToString(e.identity.AgreementPublic()),
	})
	frame := e.waitFor(t, FrameChallenge, 20*time.Second)
	var challenge challengePayload
	if err := DecodeInto(frame.Payload, &challenge); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(challenge.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	e.send(t, FrameAuth, authPayload{
		ConnectionID: challenge.ConnectionID,
		Signature:    base64.RawURLEncoding.EncodeToString(SignAuth(e.identity, e.role, connectionID, raw)),
	})
	ready := e.waitFor(t, FrameReady, 20*time.Second)
	var readyFrame readyPayload
	if err := DecodeInto(ready.Payload, &readyFrame); err != nil {
		t.Fatal(err)
	}
	return readyFrame.Build
}

func newLiveIdentity(t *testing.T) Identity {
	t.Helper()
	seed := make([]byte, 32)
	agreement := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(agreement); err != nil {
		t.Fatal(err)
	}
	return Identity{SigningSeed: seed, Agreement: agreement}
}

func TestLivePairingIDIsPrintedBeforeAForcedAbort2od(t *testing.T) {
	const pairingID = "00112233445566778899aabbccddeeff"
	if os.Getenv("AGENTB_FORCED_PAIRING_ABORT") == "1" {
		announceLivePairing(os.Stderr, pairingID)
		os.Exit(23)
	}
	command := exec.Command(os.Args[0], "-test.run=^TestLivePairingIDIsPrintedBeforeAForcedAbort2od$")
	command.Env = append(os.Environ(), "AGENTB_FORCED_PAIRING_ABORT=1")
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatal("the forced-abort helper exited successfully")
	}
	if !bytes.Contains(output, []byte("pairing "+pairingID+" pending teardown")) {
		t.Fatalf("forced-abort output did not preserve the pairing id: %s", output)
	}
}

// The whole acceptance, in order, against the live broker.
func TestLiveBrokerPairsRoundTripsAndRevokes2kq(t *testing.T) {
	address := liveAddress(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	agent := newLiveIdentity(t)
	device := newLiveIdentity(t)

	// 1. PAIR. The agent goes first with the hash of a code; the synthetic device
	// answers with the code itself. Neither side is authenticated yet: the document
	// says pairing IS the first frame on an unpaired connection.
	pairAgent := dialLive(t, ctx, address, "agent", agent)
	pairDevice := dialLive(t, ctx, address, "device", device)
	code, raw, err := NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	typedCode := code
	if os.Getenv("AGENTB_BROKER_CODE_FORM") == "link" {
		typedCode, _, err = ReadPairingLink(PairingLink(code, agent.SigningPublic()))
		if err != nil {
			t.Fatal(err)
		}
	} else if os.Getenv("AGENTB_BROKER_CODE_FORM") == "lower" {
		typedCode = strings.ToLower(strings.ReplaceAll(code, "-", ""))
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
	}{
		Role: "device", Code: typedCode,
		Ed25519: base64.RawURLEncoding.EncodeToString(device.SigningPublic()),
		X25519:  base64.RawURLEncoding.EncodeToString(device.AgreementPublic()),
	})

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
	// The key id the broker labels the peer with is DERIVED here, not believed.
	if got := hex.EncodeToString(KeyIDFor(mustDecode64(t, peer.Ed25519), mustDecode64(t, peer.X25519))); got != peer.PeerKeyID {
		t.Fatalf("the broker named key id %s for keys that derive %s", peer.PeerKeyID, got)
	}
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
	fingerprint := Fingerprint(agent.SigningPublic(), agent.AgreementPublic(), device.SigningPublic(), device.AgreementPublic())
	t.Logf("LIVE 1 paired: pairing %s, fingerprint %s", peer.PairingID, fingerprint)
	_ = pairAgent.transport.Close(1000, "paired")
	_ = pairDevice.transport.Close(1000, "paired")

	// 2. AUTHENTICATE on new connections, which is what the document says follows
	// PAIR_COMPLETE.
	liveAgent := dialLive(t, ctx, address, "agent", agent)
	liveDevice := dialLive(t, ctx, address, "device", device)
	build := liveAgent.authenticate(t)
	liveDevice.authenticate(t)
	t.Logf("LIVE 2 authenticated: broker build %q", build)

	// 3. ESTABLISH the peer session THROUGH the broker, both roles real.
	handshakeID := make([]byte, 16)
	if _, err := rand.Read(handshakeID); err != nil {
		t.Fatal(err)
	}
	ephemeral := make([]byte, 32)
	if _, err := rand.Read(ephemeral); err != nil {
		t.Fatal(err)
	}
	prologue := SessionPrologue(pairingID, handshakeID, agent.KeyID(), device.KeyID())
	initiator, err := NewInitiator(agent, device.AgreementPublic(), prologue, ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	messageOne, err := initiator.WriteInit()
	if err != nil {
		t.Fatal(err)
	}
	liveAgent.send(t, FrameSessionInit, SessionFrame{
		PairingID: peer.PairingID, HandshakeID: hex.EncodeToString(handshakeID),
		SenderKeyID: hex.EncodeToString(agent.KeyID()), RecipientID: hex.EncodeToString(device.KeyID()),
		Noise:     base64.RawURLEncoding.EncodeToString(messageOne),
		Signature: base64.RawURLEncoding.EncodeToString(initiator.InitSignature(messageOne)),
	})
	initFrame := liveDevice.waitFor(t, FrameSessionInit, 20*time.Second)
	var forwarded SessionFrame
	if err := DecodeInto(initFrame.Payload, &forwarded); err != nil {
		t.Fatal(err)
	}
	deviceEphemeral := make([]byte, 32)
	if _, err := rand.Read(deviceEphemeral); err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder(device, prologue, deviceEphemeral)
	if err != nil {
		t.Fatal(err)
	}
	if err := responder.ReadInit(mustDecode64(t, forwarded.Noise), agent.SigningPublic(), mustDecode64(t, forwarded.Signature)); err != nil {
		t.Fatalf("the device refused the agent's init over the live broker: %v", err)
	}
	messageTwo, err := responder.WriteResponse()
	if err != nil {
		t.Fatal(err)
	}
	liveDevice.send(t, FrameSessionResp, SessionFrame{
		PairingID: peer.PairingID, HandshakeID: forwarded.HandshakeID,
		SenderKeyID: hex.EncodeToString(device.KeyID()), RecipientID: hex.EncodeToString(agent.KeyID()),
		Noise:     base64.RawURLEncoding.EncodeToString(messageTwo),
		Signature: base64.RawURLEncoding.EncodeToString(responder.ConfirmSignature()),
	})
	responseFrame := liveAgent.waitFor(t, FrameSessionResp, 20*time.Second)
	var response SessionFrame
	if err := DecodeInto(responseFrame.Payload, &response); err != nil {
		t.Fatal(err)
	}
	if err := initiator.ReadResponse(mustDecode64(t, response.Noise), device.SigningPublic(), mustDecode64(t, response.Signature)); err != nil {
		t.Fatalf("the agent refused the device's response: %v", err)
	}
	finish, err := initiator.SealFinish()
	if err != nil {
		t.Fatal(err)
	}
	liveAgent.send(t, FrameSessionFinish, SessionFrame{
		PairingID: peer.PairingID, HandshakeID: hex.EncodeToString(handshakeID),
		SenderKeyID: hex.EncodeToString(agent.KeyID()), RecipientID: hex.EncodeToString(device.KeyID()),
		Confirmation: base64.RawURLEncoding.EncodeToString(finish),
	})
	finishFrame := liveDevice.waitFor(t, FrameSessionFinish, 20*time.Second)
	var sealedFinish SessionFrame
	if err := DecodeInto(finishFrame.Payload, &sealedFinish); err != nil {
		t.Fatal(err)
	}
	if err := responder.OpenFinish(mustDecode64(t, sealedFinish.Confirmation), agent.SigningPublic()); err != nil {
		t.Fatalf("the device refused the agent's finish: %v", err)
	}
	ready, err := responder.SealReady()
	if err != nil {
		t.Fatal(err)
	}
	liveDevice.send(t, FrameSessionReady, SessionFrame{
		PairingID: peer.PairingID, HandshakeID: forwarded.HandshakeID,
		SenderKeyID: hex.EncodeToString(device.KeyID()), RecipientID: hex.EncodeToString(agent.KeyID()),
		SessionID: responder.SessionID(), Confirmation: base64.RawURLEncoding.EncodeToString(ready),
	})
	readyFrame := liveAgent.waitFor(t, FrameSessionReady, 20*time.Second)
	var sessionReady SessionFrame
	if err := DecodeInto(readyFrame.Payload, &sessionReady); err != nil {
		t.Fatal(err)
	}
	if err := initiator.OpenReady(mustDecode64(t, sessionReady.Confirmation)); err != nil {
		t.Fatalf("the agent refused the device's ready: %v", err)
	}
	if sessionReady.SessionID != initiator.SessionID() {
		t.Fatalf("the two ends derived different session ids: %s and %s", sessionReady.SessionID, initiator.SessionID())
	}
	t.Logf("LIVE 3 session established through the broker: %s", initiator.SessionID())

	liveDevice.send(t, FramePushRegister, pushRegisterPayload{
		PairingID: peer.PairingID, DeviceToken: strings.Repeat("0", 64),
	})
	liveDevice.send(t, FramePing, map[string]string{"token": "push-register-barrier"})
	liveDevice.waitFor(t, FramePong, 20*time.Second)
	pushID := bytes.Repeat([]byte{0x2a}, 16)
	pushClient := NewClient(agent, Pairing{
		PairingID: pairingID, DeviceKeyID: device.KeyID(),
		DeviceAgreement: device.AgreementPublic(),
	}, nil, nil)
	if err := pushClient.Push(liveAgent.transport, pushID, "approval_required", "synthetic-chat", "Agent_b is waiting for your approval"); err != nil {
		t.Fatal(err)
	}
	pushAnswer := liveAgent.next(t, 20*time.Second)
	switch pushAnswer.Type {
	case FramePushAccepted:
		t.Log("LIVE PUSH accepted by the provider")
	case FrameError:
		var problem ErrorPayload
		if err := DecodeInto(pushAnswer.Payload, &problem); err != nil {
			t.Fatal(err)
		}
		if problem.Code == "malformed" {
			t.Fatalf("STOP: the broker rejected the conformant PUSH field %q as malformed", problem.Detail)
		}
		if problem.Code != "push_provider" || problem.Fatal {
			t.Fatalf("PUSH refusal = %s %q fatal=%t, want non-fatal push_provider", problem.Code, problem.Detail, problem.Fatal)
		}
		t.Logf("LIVE PUSH parsed; provider refused the synthetic token: %s (fatal=%t)", problem.Detail, problem.Fatal)
	default:
		t.Fatalf("PUSH answer frame 0x%02x, want PUSH_ACCEPTED or ERROR push_provider", pushAnswer.Type)
	}

	// 4. ROUND TRIP one message end to end, and the broker never sees the plaintext.
	messageID := make([]byte, 16)
	if _, err := rand.Read(messageID); err != nil {
		t.Fatal(err)
	}
	sessionID, err := hex.DecodeString(initiator.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	plaintext := "live round trip"
	aad := TransportAAD(pairingID, sessionID, 0, DirectionAgentToDevice, agent.KeyID(), device.KeyID(), messageID, 1)
	ciphertext, err := initiator.SealMessage(aad, []byte(plaintext))
	if err != nil {
		t.Fatal(err)
	}
	liveAgent.send(t, FrameCiphertext, CiphertextFrame{
		PairingID: peer.PairingID, SessionID: initiator.SessionID(), MessageID: hex.EncodeToString(messageID),
		SenderKeyID: hex.EncodeToString(agent.KeyID()), RecipientKeyID: hex.EncodeToString(device.KeyID()),
		Epoch: 0, Counter: 1, PlaintextBytes: len(plaintext),
		Ciphertext: base64.RawURLEncoding.EncodeToString(ciphertext),
	})
	delivered := liveDevice.waitFor(t, FrameCiphertext, 20*time.Second)
	if strings.Contains(string(delivered.Payload), plaintext) {
		t.Fatal("the plaintext crossed the broker in the clear")
	}
	var carried CiphertextFrame
	if err := DecodeInto(delivered.Payload, &carried); err != nil {
		t.Fatal(err)
	}
	openedAAD := TransportAAD(pairingID, sessionID, carried.Epoch, DirectionAgentToDevice, agent.KeyID(), device.KeyID(), messageID, carried.Counter)
	opened, err := responder.OpenMessage(openedAAD, mustDecode64(t, carried.Ciphertext))
	if err != nil {
		t.Fatalf("the device could not open the delivered message: %v", err)
	}
	if string(opened) != plaintext {
		t.Fatalf("the device read %q", opened)
	}
	liveDevice.send(t, FrameAck, IDOnlyFrame{PairingID: peer.PairingID, SessionID: carried.SessionID, MessageID: carried.MessageID})
	t.Logf("LIVE 4 round trip: %d bytes delivered and opened, plaintext absent from the wire", len(opened))

	// 5. REVOKE from the agent, and nothing is left paired: a new connection with the
	// same key is refused.
	teardown.revokeOn(liveAgent)
	t.Log("LIVE 5 revoked")
	_ = liveAgent.transport.Close(1000, "done")
	_ = liveDevice.transport.Close(1000, "done")

	after := dialLive(t, ctx, address, "agent", agent)
	connectionID := make([]byte, 16)
	if _, err := rand.Read(connectionID); err != nil {
		t.Fatal(err)
	}
	after.send(t, FrameHello, helloPayload{
		Role: "agent", ConnectionID: hex.EncodeToString(connectionID), KeyID: hex.EncodeToString(agent.KeyID()),
		Ed25519: base64.RawURLEncoding.EncodeToString(agent.SigningPublic()),
		X25519:  base64.RawURLEncoding.EncodeToString(agent.AgreementPublic()),
	})
	refusal := after.waitFor(t, FrameError, 20*time.Second)
	var problem ErrorPayload
	if err := DecodeInto(refusal.Payload, &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "revoked" && problem.Code != "not_paired" {
		t.Fatalf("a revoked key was answered %q", problem.Code)
	}
	t.Logf("LIVE 6 nothing left paired: a reconnect with the revoked key is refused %q", problem.Code)
	_ = after.transport.Close(1000, "done")
}

func mustDecode64(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		t.Fatalf("not base64url: %q", value)
	}
	return raw
}

// Item 2o7's acceptance, END TO END: a DISPOSABLE Agent_b (never the operator's) is
// paired through the live broker with a synthetic device played here, and every route
// is exercised the way the phone uses it. Opt-in, because it reaches the public broker
// and starts a process:
//
//	$env:AGENTB_BROKER_LIVE = 'wss://broker.agentb.app/v1/connect'
//	$env:AGENTB_E2E_APP = '<a folder holding a built Agent_b.exe, web\ and prompts\>'
//	go test ./internal/broker -run PairedDesktop -v
func TestLivePairedDesktopAnswersItsPhone2o7(t *testing.T) {
	address := liveAddress(t)
	app := strings.TrimSpace(os.Getenv("AGENTB_E2E_APP"))
	if app == "" {
		t.Skip("SKIPPED: AGENTB_E2E_APP names no built Agent_b to run disposably")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	model := newStubModel(t)
	base, _ := startDisposableAgent(t, ctx, app, address, model.server.URL)
	desktop := newDesktopClient(t, base)
	defer func() {
		if t.Failed() {
			if response, err := desktop.client.Get(base + "/api/broker/status"); err == nil {
				status, _ := io.ReadAll(response.Body)
				response.Body.Close()
				t.Logf("desktop broker status at failure: %s", status)
			}
		}
	}()

	// 1. PAIR: the desktop offers a code as its Settings page does; the synthetic
	// device joins with it, and both sides confirm the transcript.
	paired := pairDisposablePhone(t, ctx, address, desktop)
	device, peer, pairingID, teardown := paired.device, paired.peer, paired.pairingID, paired.teardown
	agentSigning, agentKeyID := paired.agentSigning, paired.agentKeyID
	t.Logf("E2E 1 paired %s", peer.PairingID)

	// Make one chat through the page's own handler before the phone connects. Its
	// presence is what makes the initial downstream snapshot observable; an empty
	// disposable instance can truthfully send zero per-chat snapshot units.
	var desktopChat struct {
		Session struct {
			ID    string
			Label string
		} `json:"session"`
	}
	desktop.post(t, "/api/sessions", `{}`, &desktopChat)

	// 2. The device connects and ANSWERS the desktop's session: the desktop dials on
	// its own, because a pairing now exists (2o7 (a)). The chat created above must
	// arrive without a request from the phone: this is the initial snapshot path.
	phoneStarted := time.Now()
	phone := connectPhone(t, ctx, address, device, peer.PeerKeyID, pairingID, agentSigning, agentKeyID)
	if elapsed := time.Since(phoneStarted); elapsed >= 2*time.Second {
		t.Fatalf("PC-first session took %s", elapsed)
	}
	phone.wait(t, "the desktop chat in the initial snapshot", func(unit map[string]any) bool {
		encoded, _ := json.Marshal(unit)
		return unit["kind"] == "snapshot" && unit["session_id"] == desktopChat.Session.ID && bytes.Contains(encoded, []byte(desktopChat.Session.ID))
	})
	t.Logf("E2E 2 session %s established by the desktop; initial snapshot contains chat %s", phone.sessionID, desktopChat.Session.ID)

	// 3. chat.create with no label makes a chat named as the desktop names one.
	created := phone.request(t, "chat.create", `{}`, 201)
	sessionID := created["body"].(map[string]any)["session"].(map[string]any)["id"].(string)
	phoneLabel := created["body"].(map[string]any)["session"].(map[string]any)["label"].(string)
	if strings.TrimRight(phoneLabel, "0123456789 ") != strings.TrimRight(desktopChat.Session.Label, "0123456789 ") {
		t.Fatalf("the phone's chat is named %q, the desktop names one %q", phoneLabel, desktopChat.Session.Label)
	}
	// state lists the instance's chats, the new one among them.
	state := phone.request(t, "state", `{}`, 200)
	if !strings.Contains(fmt.Sprint(state["body"]), sessionID) {
		t.Fatalf("state does not list chat %s", sessionID)
	}
	t.Logf("E2E 3 chat.create %s named %q (desktop names one %q); state lists it", sessionID, phoneLabel, desktopChat.Session.Label)

	// 4. "hi" starts a run, and the device sees the answer arrive as patches in cursor order.
	phone.request(t, "message", fmt.Sprintf(`{"session_id":%q,"text":"hi"}`, sessionID), 202)
	phone.waitText(t, sessionID, "hello from the stub")
	if !phone.patchesChain(sessionID) {
		t.Fatal("the patches did not arrive in cursor order")
	}
	t.Log("E2E 4 message answered on the phone, patches in cursor order")

	// 5. A card raised by the run is approved from the phone and the run continues.
	phone.request(t, "message", fmt.Sprintf(`{"session_id":%q,"text":"approve me"}`, sessionID), 202)
	callID := phone.pendingApproval(t, sessionID)
	phone.request(t, "approve", fmt.Sprintf(`{"session_id":%q,"call_id":%q,"decision":"approve"}`, sessionID, callID), 200)
	phone.waitText(t, sessionID, "done after approval")
	t.Logf("E2E 5 card %s approved on the phone; the run continued", callID)

	phone.request(t, "message", fmt.Sprintf(`{"session_id":%q,"text":"long"}`, sessionID), 202)
	time.Sleep(2 * time.Second)
	_ = phone.endpoint.transport.Close(1000, "test reconnects the phone")
	reconnectStarted := time.Now()
	phone = connectPhone(t, ctx, address, device, peer.PeerKeyID, pairingID, agentSigning, agentKeyID)
	if elapsed := time.Since(reconnectStarted); elapsed >= 2*time.Second {
		t.Fatalf("phone replacement session took %s", elapsed)
	}
	stateAfterReconnect := phone.request(t, "state", `{}`, 200)
	if !strings.Contains(fmt.Sprint(stateAfterReconnect["body"]), sessionID) {
		t.Fatalf("the next request after reconnect did not return chat %s", sessionID)
	}
	phone.request(t, "stop", fmt.Sprintf(`{"session_id":%q}`, sessionID), 200)
	phone.waitStopped(t, sessionID)
	t.Log("E2E 6 phone connection replaced; the same desktop connection made a fresh session and answered state/stop")

	// 7. A deliberately dropped patch is recovered by resync, which returns a fresh
	// state no older than the patch that was dropped.
	phone.dropNextPatch(sessionID)
	phone.request(t, "message", fmt.Sprintf(`{"session_id":%q,"text":"hi"}`, sessionID), 202)
	dropped := phone.waitDropped(t)
	fresh := phone.request(t, "resync", fmt.Sprintf(`{"session_id":%q}`, sessionID), 200)
	if !strings.Contains(fmt.Sprint(fresh["body"]), sessionID) {
		t.Fatalf("resync did not return chat %s", sessionID)
	}
	t.Logf("E2E 7 dropped patch at cursor %v; resync returned the chat's state", dropped)

	// 8. An unknown route and each refused route are answered 501, never proxied.
	for _, route := range []string{"no.such.route", "config", "update", "host-window", "plan.go", "/api/config"} {
		phone.request(t, route, `{}`, 501)
	}
	t.Log("E2E 8 unknown and refused routes answered 501")

	// 9. Revoke from the desktop: the session closes and stays closed.
	// The synthetic device first performs the shared teardown's acknowledged REVOKE.
	// The broker does not broadcast that acknowledgement to a peer when the desktop's
	// short revoke connection sends it, so this is the assertion that it accepted it;
	// the desktop action then clears the same pairing from its own durable state.
	teardown.revokeOn(phone.endpoint)
	desktop.post(t, "/api/broker", `{"action":"revoke"}`, nil)
	status := func() string {
		response, err := desktop.client.Get(base + "/api/broker/status")
		if err != nil {
			return err.Error()
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return string(body)
	}
	if first := status(); !strings.Contains(first, `"state":"not paired"`) {
		t.Fatalf("after revoke the desktop reports %s", first)
	}
	time.Sleep(5 * time.Second)
	if later := status(); !strings.Contains(later, `"state":"not paired"`) || strings.Contains(later, `"session_id"`) {
		t.Fatalf("the session did not stay closed: %s", later)
	}
	t.Log("E2E 9 revoked from the desktop; the session closed and stayed closed")
}

// Item 2pv (b) and (c), through the public broker: what a joining phone is sent, and
// what a phone that reconnects after ten new entries is sent again. The disposable
// instance starts from journals written here, so its store is the measured size.
func TestLivePhoneJoinBytes2pv(t *testing.T) {
	address := liveAddress(t)
	app := strings.TrimSpace(os.Getenv("AGENTB_E2E_APP"))
	if app == "" {
		t.Skip("SKIPPED: AGENTB_E2E_APP names no built Agent_b to run disposably")
	}
	for _, size := range []struct {
		name          string
		chats, events int
	}{{"small", 3, 300}, {"large", 30, 3000}} {
		t.Run(size.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			model := newStubModel(t)
			base, dataRoot := startDisposableAgent(t, ctx, app, address, model.server.URL, func(data string) {
				seedJournals(t, filepath.Join(data, "profiles", os.Getenv("USERNAME"), "chats"), size.chats, size.events)
			})
			paired := pairDisposablePhone(t, ctx, address, newDesktopClient(t, base))
			join := func(what string) *connectedPhone {
				started := time.Now()
				phone := connectPhone(t, ctx, address, paired.device, paired.peer.PeerKeyID, paired.pairingID, paired.agentSigning, paired.agentKeyID)
				for deadline := time.Now().Add(5 * time.Minute); phone.count("snapshot") < size.chats; time.Sleep(20 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%s: %d of %d chats arrived", what, phone.count("snapshot"), size.chats)
					}
				}
				t.Logf("2pv live %s %-5s chats=%d chat0_chat_entries=%d bytes=%d frames=%d wall=%s", what, size.name, size.chats, phone.chatLength("chat-0"),
					phone.endpoint.wireBytes.Load(), phone.endpoint.wireFrames.Load(), time.Since(started).Round(time.Millisecond))
				return phone
			}
			phone := join("phone-join")
			// Ten new entries or a few more: three messages, each about four chat entries.
			idle := phone.waitIdle(t, "chat-0", 0)
			for range 3 {
				phone.request(t, "message", `{"session_id":"chat-0","text":"hi"}`, 202)
				idle = phone.waitIdle(t, "chat-0", idle+1)
			}
			// Reconnect as 2o7 does: the phone goes, and the desktop's connection is replaced.
			_ = phone.endpoint.transport.Close(1000, "test reconnects the phone")
			replacement := dialLive(t, ctx, address, "agent", loadDisposableIdentity(t, dataRoot))
			replacement.authenticate(t)
			_ = replacement.transport.Close(1000, "release the desktop identity")
			join("phone-reconnect")
		})
	}
}

// chatLength is how many chat entries the phone's newest snapshot of a chat holds.
func (p *connectedPhone) chatLength(sessionID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	length := 0
	for _, unit := range p.units {
		if unit["kind"] == "snapshot" && unit["session_id"] == sessionID {
			chat, _ := unit["data"].(map[string]any)["chat"].([]any)
			length = len(chat)
		}
	}
	return length
}

func seedJournals(t *testing.T, dir string, chats, entries int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	seq := int64(0)
	for chat := 0; chat < chats; chat++ {
		// One journal per chat, named by its id, as the instance writes them.
		id := fmt.Sprintf("chat-%d", chat)
		journal := new(bytes.Buffer)
		encoder := json.NewEncoder(journal)
		record := func(event events.Event) {
			seq++
			event.Seq = seq
			if err := encoder.Encode(event); err != nil {
				t.Fatal(err)
			}
		}
		workspace := filepath.Join(dir, id)
		record(events.New(events.SessionCreated, id, "", map[string]any{"session": map[string]any{"id": id, "label": id, "agent_id": "phone", "agent_name": "Phone",
			"connection_id": "stub", "b_connection": "stub", "role": "b", "created_at": time.Now().UTC().Format(time.RFC3339Nano), "workspace": workspace, "workspace_dir": workspace,
			"scratch": true, "run": map[string]any{"status": "idle"}, "tools": []any{}, "messages": []any{}}}))
		for index := 0; index < entries; index++ {
			record(events.New(events.MessageAppended, id, "run", map[string]any{"message": map[string]any{
				"id": fmt.Sprintf("m%d", index), "role": []string{"user", "assistant"}[index%2], "content": "fixture"}}))
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), journal.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type disposablePairing struct {
	device                   Identity
	peer                     PairPeerPayload
	pairingID                []byte
	agentSigning, agentKeyID []byte
	teardown                 *livePairingTeardown
}

// pairDisposablePhone: the desktop offers a code as its Settings page does; the
// synthetic device joins with it, and both sides confirm the transcript.
func pairDisposablePhone(t *testing.T, ctx context.Context, address string, desktop *desktopClient) disposablePairing {
	t.Helper()
	var offer PairingOffer
	desktop.post(t, "/api/broker", `{"action":"pair"}`, &offer)
	device := newLiveIdentity(t)
	join := dialLive(t, ctx, address, "device", device)
	join.send(t, FramePairBegin, struct {
		Role    string `json:"role"`
		Ed25519 string `json:"ed25519_public"`
		X25519  string `json:"x25519_public"`
		Code    string `json:"code"`
	}{Role: "device", Code: strings.ReplaceAll(offer.Code, "-", ""),
		Ed25519: base64.RawURLEncoding.EncodeToString(device.SigningPublic()),
		X25519:  base64.RawURLEncoding.EncodeToString(device.AgreementPublic())})
	var peer PairPeerPayload
	if err := DecodeInto(join.waitFor(t, FramePairPeer, 30*time.Second).Payload, &peer); err != nil {
		t.Fatal(err)
	}
	pairingID := mustDecodeHex(t, peer.PairingID)
	teardown := trackLivePairing(t, address, "device", device, pairingID)
	agentSigning, agentAgreement := mustDecode64(t, peer.Ed25519), mustDecode64(t, peer.X25519)
	transcript := TranscriptHash(pairingID, agentSigning, agentAgreement, device.SigningPublic(), device.AgreementPublic())
	join.send(t, FramePairConfirm, pairConfirmPayload{PairingID: peer.PairingID, TranscriptHash: hex.EncodeToString(transcript),
		Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(device.SigningSeed), transcript))})
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if desktop.tryPost("/api/broker", `{"action":"confirm"}`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the desktop never reached the fingerprint step")
		}
	}
	join.waitFor(t, FramePairComplete, 30*time.Second)
	_ = join.transport.Close(1000, "paired")
	return disposablePairing{device: device, peer: peer, pairingID: pairingID, agentSigning: agentSigning,
		agentKeyID: KeyIDFor(agentSigning, agentAgreement), teardown: teardown}
}

// connectedPhone is the synthetic device after its session is up.
type connectedPhone struct {
	endpoint  *liveEndpoint
	device    Identity
	pairing   []byte
	agentKey  []byte
	responder *Session
	sessionID string
	counter   uint64

	mu        sync.Mutex
	units     []map[string]any
	parts     [][]byte
	dropFor   string
	droppedAt any
}

func connectPhone(t *testing.T, ctx context.Context, address string, device Identity, pairingHex string, pairingID, agentSigning, agentKeyID []byte) *connectedPhone {
	t.Helper()
	endpoint := dialLive(t, ctx, address, "device", device)
	endpoint.authenticate(t)
	init := endpoint.waitFor(t, FrameSessionInit, 60*time.Second)
	var forwarded SessionFrame
	if err := DecodeInto(init.Payload, &forwarded); err != nil {
		t.Fatal(err)
	}
	ephemeral := make([]byte, 32)
	if _, err := rand.Read(ephemeral); err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder(device, SessionPrologue(pairingID, mustDecodeHex(t, forwarded.HandshakeID), agentKeyID, device.KeyID()), ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	if err := responder.ReadInit(mustDecode64(t, forwarded.Noise), agentSigning, mustDecode64(t, forwarded.Signature)); err != nil {
		t.Fatalf("the device refused the desktop's init: %v", err)
	}
	messageTwo, err := responder.WriteResponse()
	if err != nil {
		t.Fatal(err)
	}
	endpoint.send(t, FrameSessionResp, SessionFrame{PairingID: forwarded.PairingID, HandshakeID: forwarded.HandshakeID,
		SenderKeyID: hex.EncodeToString(device.KeyID()), RecipientID: hex.EncodeToString(agentKeyID),
		Noise: base64.RawURLEncoding.EncodeToString(messageTwo), Signature: base64.RawURLEncoding.EncodeToString(responder.ConfirmSignature())})
	var finish SessionFrame
	if err := DecodeInto(endpoint.waitFor(t, FrameSessionFinish, 30*time.Second).Payload, &finish); err != nil {
		t.Fatal(err)
	}
	if err := responder.OpenFinish(mustDecode64(t, finish.Confirmation), agentSigning); err != nil {
		t.Fatal(err)
	}
	ready, err := responder.SealReady()
	if err != nil {
		t.Fatal(err)
	}
	endpoint.send(t, FrameSessionReady, SessionFrame{PairingID: forwarded.PairingID, HandshakeID: forwarded.HandshakeID,
		SenderKeyID: hex.EncodeToString(device.KeyID()), RecipientID: hex.EncodeToString(agentKeyID),
		SessionID: responder.SessionID(), Confirmation: base64.RawURLEncoding.EncodeToString(ready)})
	endpoint.send(t, FramePushRegister, pushRegisterPayload{PairingID: forwarded.PairingID, DeviceToken: strings.Repeat("0", 64)})
	phone := &connectedPhone{endpoint: endpoint, device: device, pairing: pairingID, agentKey: agentKeyID, responder: responder, sessionID: responder.SessionID(), counter: 1}
	go phone.receive(t)
	return phone
}

// receive opens every unit in arrival order, ACKs it, reassembles parts, and keeps it.
func (p *connectedPhone) receive(t *testing.T) {
	for {
		var frame Frame
		select {
		case frame = <-p.endpoint.frames:
		case err := <-p.endpoint.errs:
			t.Logf("the phone's connection ended: %v", err)
			return
		}
		if frame.Type == FrameRevoked {
			p.endpoint.frames <- frame
			return
		}
		// A real phone answers the broker's keepalive; one that does not is dropped.
		if frame.Type == FramePing {
			var ping struct {
				Token string `json:"token"`
			}
			if DecodeInto(frame.Payload, &ping) == nil {
				pong, _ := Encode(FramePong, ping)
				_ = p.endpoint.transport.Send(pong)
			}
			continue
		}
		if frame.Type == FrameError {
			var problem ErrorPayload
			_ = DecodeInto(frame.Payload, &problem)
			t.Logf("the phone got broker ERROR %s (%s)", problem.Code, problem.Detail)
		}
		if frame.Type != FrameCiphertext {
			continue
		}
		var carried CiphertextFrame
		if DecodeInto(frame.Payload, &carried) != nil {
			continue
		}
		sessionID, _ := hex.DecodeString(carried.SessionID)
		messageID, _ := hex.DecodeString(carried.MessageID)
		ciphertext, _ := base64.RawURLEncoding.DecodeString(carried.Ciphertext)
		aad := TransportAAD(p.pairing, sessionID, carried.Epoch, DirectionAgentToDevice, p.agentKey, p.device.KeyID(), messageID, carried.Counter)
		plaintext, err := p.responder.OpenMessage(aad, ciphertext)
		if err != nil {
			t.Errorf("the phone could not open a unit: %v", err)
			return
		}
		ack, _ := Encode(FrameAck, IDOnlyFrame{PairingID: carried.PairingID, SessionID: carried.SessionID, MessageID: carried.MessageID})
		_ = p.endpoint.transport.Send(ack)
		var unit map[string]any
		if json.Unmarshal(plaintext, &unit) != nil {
			continue
		}
		p.mu.Lock()
		if unit["kind"] == "part" {
			p.parts = append(p.parts, plaintext)
			if index, count := unit["index"].(float64), unit["count"].(float64); index+1 == count {
				whole := []byte{}
				for _, raw := range p.parts {
					var part struct{ Chunk string }
					_ = json.Unmarshal(raw, &part)
					chunk, _ := base64.RawURLEncoding.DecodeString(part.Chunk)
					whole = append(whole, chunk...)
				}
				p.parts = nil
				unit = nil
				_ = json.Unmarshal(whole, &unit)
			} else {
				p.mu.Unlock()
				continue
			}
		}
		data, _ := unit["data"].(map[string]any)
		if unit["kind"] == "patch" && p.dropFor != "" && data["session_id"] == p.dropFor {
			p.droppedAt, p.dropFor = data["cursor"], ""
			p.mu.Unlock()
			continue
		}
		p.units = append(p.units, unit)
		p.mu.Unlock()
	}
}

// request sends one request unit and returns the response naming its id.
func (p *connectedPhone) request(t *testing.T, route, body string, wantStatus int) map[string]any {
	t.Helper()
	id := p.send(t, route, body)
	response := p.wait(t, "the response to "+route, func(unit map[string]any) bool {
		return unit["kind"] == "response" && unit["id"] == id
	})
	if status, _ := response["status"].(float64); int(status) != wantStatus {
		t.Fatalf("route %s answered %v, want %d: %v", route, response["status"], wantStatus, response["body"])
	}
	return response
}

// send seals one request to the desktop and returns its id without waiting.
func (p *connectedPhone) send(t *testing.T, route, body string) string {
	t.Helper()
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	unit := fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":%q,"body":%s}`, hex.EncodeToString(id), route, body)
	messageID := make([]byte, 16)
	if _, err := rand.Read(messageID); err != nil {
		t.Fatal(err)
	}
	sessionID := mustDecodeHex(t, p.sessionID)
	aad := TransportAAD(p.pairing, sessionID, 0, DirectionDeviceToAgent, p.device.KeyID(), p.agentKey, messageID, p.counter)
	ciphertext, err := p.responder.SealMessage(aad, []byte(unit))
	if err != nil {
		t.Fatal(err)
	}
	p.endpoint.send(t, FrameCiphertext, CiphertextFrame{PairingID: hex.EncodeToString(p.pairing), SessionID: p.sessionID, MessageID: hex.EncodeToString(messageID),
		SenderKeyID: hex.EncodeToString(p.device.KeyID()), RecipientKeyID: hex.EncodeToString(p.agentKey), Epoch: 0, Counter: p.counter,
		PlaintextBytes: len(unit), Ciphertext: base64.RawURLEncoding.EncodeToString(ciphertext)})
	p.counter++
	return hex.EncodeToString(id)
}

func (p *connectedPhone) wait(t *testing.T, what string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		p.mu.Lock()
		for _, unit := range p.units {
			if match(unit) {
				p.mu.Unlock()
				return unit
			}
		}
		p.mu.Unlock()
	}
	t.Fatalf("the phone never received %s", what)
	return nil
}

func (p *connectedPhone) count(kind string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, unit := range p.units {
		if unit["kind"] == kind {
			n++
		}
	}
	return n
}

func (p *connectedPhone) waitText(t *testing.T, sessionID, text string) {
	t.Helper()
	p.wait(t, fmt.Sprintf("%q in chat %s", text, sessionID), func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		encoded, _ := json.Marshal(unit)
		return unit["kind"] == "patch" && data["session_id"] == sessionID && strings.Contains(string(encoded), text)
	})
}

func (p *connectedPhone) waitStopped(t *testing.T, sessionID string) {
	t.Helper()
	// The run is over when resync no longer shows it active.
	active := regexp.MustCompile(`"status":"(running|queued|stopping)"`)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		state := p.request(t, "resync", fmt.Sprintf(`{"session_id":%q}`, sessionID), 200)
		encoded, _ := json.Marshal(state["body"])
		if !active.Match(encoded) {
			return
		}
	}
	t.Fatalf("the run in chat %s never stopped", sessionID)
}

// patchesChain is the phone's gap rule: each patch's previous_cursor is the cursor
// before it for the same chat.
func (p *connectedPhone) patchesChain(sessionID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	var last any
	for _, unit := range p.units {
		data, _ := unit["data"].(map[string]any)
		if unit["kind"] != "patch" || data["session_id"] != sessionID {
			continue
		}
		if last != nil && fmt.Sprint(data["previous_cursor"]) != fmt.Sprint(last) {
			return false
		}
		last = data["cursor"]
	}
	return last != nil
}

func (p *connectedPhone) pendingApproval(t *testing.T, sessionID string) string {
	t.Helper()
	last := ""
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		state := p.request(t, "resync", fmt.Sprintf(`{"session_id":%q}`, sessionID), 200)
		// The card's call id is the model's own tool-call id, which the stub fixes.
		encoded, _ := json.Marshal(state["body"])
		if bytes.Contains(encoded, []byte(`"pending_approval"`)) && bytes.Contains(encoded, []byte(`"phone-card"`)) {
			return "phone-card"
		}
		last = string(encoded)
	}
	t.Fatalf("no approval card was raised; the last state was %.600s", last)
	return ""
}

func (p *connectedPhone) dropNextPatch(sessionID string) {
	p.mu.Lock()
	p.dropFor = sessionID
	p.mu.Unlock()
}

func (p *connectedPhone) waitDropped(t *testing.T) any {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		p.mu.Lock()
		dropped := p.droppedAt
		p.mu.Unlock()
		if dropped != nil {
			return dropped
		}
	}
	t.Fatal("no patch arrived to drop")
	return nil
}

// stubModel answers the disposable Agent_b: "hi" is answered, "approve me" asks to write a
// file (the mutating approval mode puts it to a card), "long" runs a slow shell command, and a
// tool result is answered with the text that shows the run continued.
type stubModel struct{ server *httptest.Server }

func newStubModel(t *testing.T) *stubModel {
	t.Helper()
	stream := func(w http.ResponseWriter, delta map[string]any, finish string) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"agentb-fake"}]}`)
			return
		case "/props":
			fmt.Fprint(w, `{"n_ctx":32768}`)
			return
		}
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		last := body.Messages[len(body.Messages)-1]
		text := fmt.Sprint(last.Content)
		switch {
		case last.Role == "tool":
			stream(w, map[string]any{"content": "done after approval"}, "stop")
		case strings.Contains(text, "approve me"):
			stream(w, map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "phone-card", "type": "function", "function": map[string]any{"name": "write_file", "arguments": `{"path":"phone-note.txt","content":"written after the phone approved"}`}}}}, "tool_calls")
		case strings.Contains(text, "long"):
			stream(w, map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "phone-long", "type": "function", "function": map[string]any{"name": "shell", "arguments": `{"command":"Start-Sleep -Seconds 60","timeout_s":120}`}}}}, "tool_calls")
		default:
			stream(w, map[string]any{"content": "hello from the stub"}, "stop")
		}
	}))
	t.Cleanup(server.Close)
	return &stubModel{server: server}
}

// startDisposableAgent runs the built Agent_b on a free port with its own data root.
// seed, when given, writes into the data root before the instance starts.
func startDisposableAgent(t *testing.T, ctx context.Context, app, broker, model string, seed ...func(data string)) (string, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	data := t.TempDir()
	workspace := filepath.Join(data, "workspace")
	config := map[string]any{
		"config_version": 10, "listen": fmt.Sprintf("127.0.0.1:%d", port), "workspace": workspace, "log_dir": filepath.Join(data, "logs"),
		"connections": []any{map[string]any{"id": "stub", "label": "Stub", "base_url": model, "model": "agentb-fake", "credential": "", "request_timeout_s": 10, "probe_mode": "off",
			"context":      map[string]any{"n_ctx": 32768, "reserve_output": 4096},
			"capabilities": map[string]any{"connection": "agentb-fake", "n_ctx": 32768, "streaming": true, "tool_calls": true, "overflow_behavior": "error", "probed_at": time.Now().UTC().Format(time.RFC3339)}}},
		"agents":   []any{map[string]any{"name": "Phone", "b": "stub", "toolset": []string{"read_file", "list_dir", "write_file", "shell"}}},
		"approval": map[string]any{"mode": "mutating"}, "broker": map[string]any{"url": broker},
		"memory": map[string]any{"enabled": false, "dir": filepath.Join(data, "memory"), "max_tokens": 1500},
		"shell":  map[string]any{"command": []string{"powershell", "-NoProfile", "-NonInteractive", "-Command"}, "timeout_s": 120, "max_timeout_s": 600, "service_account": map[string]any{"enabled": false}},
	}
	encoded, _ := json.MarshalIndent(config, "", "  ")
	configPath := filepath.Join(data, "harness.json")
	if err := os.WriteFile(configPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, write := range seed {
		write(data)
	}
	var output bytes.Buffer
	command := exec.CommandContext(ctx, filepath.Join(app, "Agent_b.exe"), "-config", configPath, "-app-root", app, "-data-root", data)
	quietproc.Quiet(command)
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
		if t.Failed() {
			t.Logf("disposable Agent_b output:\n%s", output.String())
		}
	})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if response, err := http.Get(base + "/chat"); err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return base, data
			}
		}
	}
	t.Fatalf("the disposable Agent_b never answered:\n%s", output.String())
	return "", ""
}

func loadDisposableIdentity(t *testing.T, dataRoot string) Identity {
	t.Helper()
	store, err := credential.NewNamed(dataRoot, "broker-identity")
	if err != nil {
		t.Fatal(err)
	}
	raw, readErr := store.Read()
	var record struct {
		Version     int    `json:"version"`
		SigningSeed []byte `json:"signing_seed"`
		Agreement   []byte `json:"agreement"`
	}
	decodeErr := json.Unmarshal(raw, &record)
	if readErr != nil || decodeErr != nil || record.Version != 1 || len(record.SigningSeed) != 32 || len(record.Agreement) != 32 {
		t.Fatalf("invalid disposable broker identity: read=%v decode=%v", readErr, decodeErr)
	}
	return Identity{SigningSeed: record.SigningSeed, Agreement: record.Agreement}
}

// desktopClient is the operator's own page: a browser session and its mutation token.
type desktopClient struct {
	base   string
	client *http.Client
	token  string
}

func newDesktopClient(t *testing.T, base string) *desktopClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 30 * time.Second}
	response, err := client.Get(base + "/chat")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	response.Body.Close()
	match := regexp.MustCompile(`<meta name="agentb-mutation-token" content="([^"]+)">`).FindSubmatch(page)
	if match == nil {
		t.Fatal("no mutation token in the page")
	}
	return &desktopClient{base: base, client: client, token: string(match[1])}
}

func (d *desktopClient) do(path, body string) (*http.Response, []byte, error) {
	request, _ := http.NewRequest(http.MethodPost, d.base+path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-AgentB-Mutation-Token", d.token)
	response, err := d.client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	return response, payload, nil
}

func (d *desktopClient) post(t *testing.T, path, body string, into any) {
	t.Helper()
	response, payload, err := d.do(path, body)
	if err != nil || response.StatusCode >= 300 {
		t.Fatalf("POST %s: %v %s", path, err, payload)
	}
	if into != nil {
		if err := json.Unmarshal(payload, into); err != nil {
			t.Fatalf("POST %s: %v %s", path, err, payload)
		}
	}
}

func (d *desktopClient) tryPost(path, body string) bool {
	response, _, err := d.do(path, body)
	return err == nil && response.StatusCode < 300
}

func mustDecodeHex(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(value)
	if err != nil {
		t.Fatalf("not hex: %q", value)
	}
	return raw
}

// waitIdle waits for the want-th patch that returns a chat's run to idle, and returns
// how many there are. Resync cannot be the wait at the full bound: its answer for a
// 3,000-message chat is not delivered.
func (p *connectedPhone) waitIdle(t *testing.T, sessionID string, want int) int {
	t.Helper()
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		p.mu.Lock()
		n := 0
		for _, unit := range p.units {
			data, _ := unit["data"].(map[string]any)
			if encoded, _ := json.Marshal(data["operations"]); unit["kind"] == "patch" && data["session_id"] == sessionID && bytes.Contains(encoded, []byte(`"idle"`)) {
				n++
			}
		}
		p.mu.Unlock()
		if n >= want {
			return n
		} else if time.Now().After(deadline) {
			t.Fatalf("chat %s's run never returned to idle", sessionID)
		}
	}
}

// livePair pairs two fresh identities through the broker and closes the pairing links.
func livePair(t *testing.T, ctx context.Context, address string) (agent, device Identity, pairingID []byte, pairingHex string) {
	t.Helper()
	return livePairWithTeardown(t, ctx, address, true)
}

func livePairWithTeardown(t *testing.T, ctx context.Context, address string, tracked bool) (agent, device Identity, pairingID []byte, pairingHex string) {
	t.Helper()
	agent, device = newLiveIdentity(t), newLiveIdentity(t)
	pairAgent, pairDevice := dialLive(t, ctx, address, "agent", agent), dialLive(t, ctx, address, "device", device)
	code, raw, err := NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	pairAgent.send(t, FramePairBegin, pairBeginPayload{Role: "agent", CodeHash: hex.EncodeToString(CodeHash(raw)),
		Ed25519: base64.RawURLEncoding.EncodeToString(agent.SigningPublic()), X25519: base64.RawURLEncoding.EncodeToString(agent.AgreementPublic())})
	pairAgent.waitFor(t, FramePairWaiting, 20*time.Second)
	pairDevice.send(t, FramePairBegin, map[string]string{"role": "device", "code": code,
		"ed25519_public": base64.RawURLEncoding.EncodeToString(device.SigningPublic()), "x25519_public": base64.RawURLEncoding.EncodeToString(device.AgreementPublic())})
	var peer PairPeerPayload
	if err := DecodeInto(pairAgent.waitFor(t, FramePairPeer, 20*time.Second).Payload, &peer); err != nil {
		t.Fatal(err)
	}
	pairDevice.waitFor(t, FramePairPeer, 20*time.Second)
	pairingID = mustDecodeHex(t, peer.PairingID)
	if tracked {
		teardown := trackLivePairing(t, address, "agent", agent, pairingID)
		t.Cleanup(teardown.cleanup)
	}
	transcript := TranscriptHash(pairingID, agent.SigningPublic(), agent.AgreementPublic(), device.SigningPublic(), device.AgreementPublic())
	for _, side := range []struct {
		endpoint *liveEndpoint
		identity Identity
	}{{pairAgent, agent}, {pairDevice, device}} {
		side.endpoint.send(t, FramePairConfirm, pairConfirmPayload{PairingID: peer.PairingID, TranscriptHash: hex.EncodeToString(transcript),
			Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(side.identity.SigningSeed), transcript))})
	}
	pairAgent.waitFor(t, FramePairComplete, 20*time.Second)
	pairDevice.waitFor(t, FramePairComplete, 20*time.Second)
	_ = pairAgent.transport.Close(1000, "paired")
	_ = pairDevice.transport.Close(1000, "paired")
	return agent, device, pairingID, peer.PairingID
}

func TestLoopbackPhonePCRemoval3ah(t *testing.T) {
	address, state := os.Getenv("AGENTB_PC_REMOVAL_LOOPBACK"), os.Getenv("AGENTB_PC_REMOVAL_STATE")
	if address == "" || state == "" {
		t.Skip("requires a disposable loopback broker and its state file")
	}
	endpoint, err := url.Parse(address)
	if err != nil || !net.ParseIP(endpoint.Hostname()).IsLoopback() {
		t.Fatal("PC removal test requires a loopback address")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, fromPhone := range []bool{false, true} {
		pc, phone, pairingID, pair := livePairWithTeardown(t, ctx, address, false)
		desktop := dialLive(t, ctx, address, "agent", pc)
		desktop.authenticate(t)
		_ = desktop.transport.Close(1000, "offline PC")
		device := NewDeviceClient(phone, Pairing{PairingID: pairingID, DeviceKeyID: pc.KeyID(), DeviceSigning: pc.SigningPublic(), DeviceAgreement: pc.AgreementPublic()})
		defer device.Close()
		readPending := func() (string, error) {
			var saved struct {
				RemovedLinks map[string]struct {
					Phone string `json:"notify_key_id"`
				} `json:"removed_links"`
			}
			persisted, err := os.ReadFile(state)
			if err != nil {
				return "", err
			}
			if err := json.Unmarshal(persisted, &saved); err != nil {
				return "", err
			}
			link, ok := saved.RemovedLinks[pair]
			if !ok {
				return "", fmt.Errorf("removed pairing is absent from broker state")
			}
			return link.Phone, nil
		}
		seen := make(chan string, 1)
		applied := make(chan string, 1)
		device.OnPCRemoval(func(keyID string) error {
			pending, err := readPending()
			if err != nil || pending != hexID(phone.KeyID()) {
				return fmt.Errorf("notice must still await acknowledgement while the app applies it: %v", err)
			}
			applied <- keyID
			return nil
		})
		if err := device.Connect(ctx, Dial(address), func([]byte) {}, func(event string) {
			if lastSeen := device.PeerLastSeen(); event == "peer gone" && lastSeen != "" {
				select {
				case seen <- lastSeen:
				default:
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case stamp := <-seen:
			if _, err := time.Parse(time.RFC3339, stamp); err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("offline PEER did not report last_seen")
		}
		if fromPhone {
			err = device.TombstonePC(ctx)
		} else {
			err = Tombstone(ctx, Dial(address), pc, pairingID)
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case key := <-applied:
			if key != hexID(pc.KeyID()) {
				t.Fatal("removal arrived for a different PC")
			}
		case <-ctx.Done():
			t.Fatal("device did not apply PC_REMOVED")
		}
		for {
			pending, err := readPending()
			if err == nil && pending == "" {
				break
			}
			if ctx.Err() != nil {
				t.Fatal("broker did not commit PC_REMOVED_ACK")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// Item 309: the phone goes and comes back five times while the PC streams a run. The
// broker refuses a PC frame bound to a session it replaced by closing the PC's link, so
// every refusal is an ERROR the PC client records and a reconnect it makes.
func TestLivePhoneReconnectMidRunRefusesNoPCFrame309(t *testing.T) {
	address := liveAddress(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	agent, device, pairingID, pairingHex := livePair(t, ctx, address)
	var mu sync.Mutex
	var recorded []string
	var sent atomic.Int64
	client := NewClient(agent, Pairing{PairingID: pairingID, DeviceKeyID: device.KeyID(), DeviceSigning: device.SigningPublic(), DeviceAgreement: device.AgreementPublic()},
		Dial(address), func(_, _ []byte) []byte { return nil })
	client.OnSessionEvent(func(message string) { mu.Lock(); recorded = append(recorded, message); mu.Unlock() })
	unit := []byte(`{"v":1,"kind":"event","data":{"type":"fixture","pad":"` + strings.Repeat("x", 2<<20) + `"}}`)
	client.OnConnected(func(session context.Context) {
		for session.Err() == nil && client.Deliver(unit) == nil {
			sent.Add(1)
		}
	})
	run, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = client.Run(run) }()
	for round := range 6 {
		phone := connectPhone(t, ctx, address, device, pairingHex, pairingID, agent.SigningPublic(), agent.KeyID())
		for deadline := time.Now().Add(30 * time.Second); phone.count("event") < 3; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: %d units arrived", round, phone.count("event"))
			}
		}
		_ = phone.endpoint.transport.Close(1000, "the phone goes mid-run")
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	// queue_full is the broker's bound on intents for an offline phone; it closes nothing
	// and sendRefused offers those again in the next session (item 2wr). It is counted.
	refused, queueFull, connects := []string{}, 0, 0
	for _, message := range recorded {
		if strings.HasPrefix(message, "ERROR code=queue_full") {
			queueFull++
		} else if strings.HasPrefix(message, "ERROR code=") {
			refused = append(refused, message)
		}
		if message == "connected" {
			connects++
		}
	}
	t.Logf("309 replay: sent=%d PC connects=%d queue_full=%d refusals=%v", sent.Load(), connects, queueFull, refused)
	if len(refused) != 0 || connects != 1 {
		t.Fatalf("the broker refused %d PC frames and the PC connected %d times: %v", len(refused), connects, refused)
	}
}

// Item 309: one request keeps the PC busy past the broker's 90-second read deadline
// and nothing else is sent; the link stays up and the answer arrives. AGENTB_LINK_SOAK
// sets how long the request holds (default 150s; the 30-minute run sets 30m).
func TestLiveLinkOutlivesALongRequest309(t *testing.T) {
	address := liveAddress(t)
	hold := 150 * time.Second
	if soak, err := time.ParseDuration(os.Getenv("AGENTB_LINK_SOAK")); err == nil {
		hold = soak
	}
	ctx, cancel := context.WithTimeout(context.Background(), hold+3*time.Minute)
	defer cancel()
	agent, device, pairingID, pairingHex := livePair(t, ctx, address)
	var mu sync.Mutex
	var recorded []string
	client := NewClient(agent, Pairing{PairingID: pairingID, DeviceKeyID: device.KeyID(), DeviceSigning: device.SigningPublic(), DeviceAgreement: device.AgreementPublic()},
		Dial(address), func(_, plaintext []byte) []byte {
			var request struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(plaintext, &request)
			time.Sleep(hold)
			return []byte(fmt.Sprintf(`{"v":1,"kind":"response","id":%q,"status":200,"body":{}}`, request.ID))
		})
	client.OnSessionEvent(func(message string) { mu.Lock(); recorded = append(recorded, message); mu.Unlock() })
	run, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = client.Run(run) }()
	phone := connectPhone(t, ctx, address, device, pairingHex, pairingID, agent.SigningPublic(), agent.KeyID())
	started, id := time.Now(), phone.send(t, "model.start", `{}`)
	for answered := false; !answered; time.Sleep(time.Second) {
		if time.Since(started) > hold+time.Minute {
			t.Fatalf("no answer after %v", time.Since(started).Round(time.Second))
		}
		phone.mu.Lock()
		for _, unit := range phone.units {
			answered = answered || unit["kind"] == "response" && unit["id"] == id
		}
		phone.mu.Unlock()
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	connects, closes := 0, []string{}
	for _, message := range recorded {
		if message == "connected" {
			connects++
		}
		if strings.HasPrefix(message, "disconnected") || strings.HasPrefix(message, "ERROR code=") || message == "PEER received connected=false" {
			closes = append(closes, message)
		}
	}
	t.Logf("309 long request: held %v, answered after %v, PC connects=%d closes=%v", hold, time.Since(started).Round(time.Second), connects, closes)
	if connects != 1 || len(closes) != 0 {
		t.Fatalf("the link closed during a %v request: connects=%d %v", hold, connects, closes)
	}
}

// Item 30e: a join of 32 MiB, handed to the client as fast as the caller can, in the 1 MiB
// units the PC sends (internal/web appWireMax). The PC's own client refuses none, the broker
// closes nothing for rate, and the phone receives every unit.
func TestLiveThirtyTwoMiBJoinIsNeverRefused30e(t *testing.T) {
	address := liveAddress(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	agent, device, pairingID, pairingHex := livePair(t, ctx, address)
	var mu sync.Mutex
	var recorded []string
	var refusedLocally atomic.Int64
	client := NewClient(agent, Pairing{PairingID: pairingID, DeviceKeyID: device.KeyID(), DeviceSigning: device.SigningPublic(), DeviceAgreement: device.AgreementPublic()},
		Dial(address), func(_, _ []byte) []byte { return nil })
	client.OnSessionEvent(func(message string) { mu.Lock(); recorded = append(recorded, message); mu.Unlock() })
	const units = 32
	unit := []byte(`{"v":1,"kind":"event","data":{"type":"fixture","pad":"` + strings.Repeat("x", 1<<20-64) + `"}}`)
	var once sync.Once
	// The listener holds for its session's life, as the PC's event listener does.
	client.OnConnected(func(session context.Context) {
		once.Do(func() {
			for range units {
				if err := client.Deliver(unit); err != nil {
					t.Logf("the PC's client refused a unit: %v", err)
					refusedLocally.Add(1)
				}
			}
		})
		<-session.Done()
	})
	run, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = client.Run(run) }()
	phone := connectPhone(t, ctx, address, device, pairingHex, pairingID, agent.SigningPublic(), agent.KeyID())
	started := time.Now()
	for phone.count("event") < units {
		if time.Since(started) > 90*time.Second {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	refusals, connects := []string{}, 0
	for _, message := range recorded {
		if strings.HasPrefix(message, "ERROR code=") {
			refusals = append(refusals, message)
		}
		if message == "connected" {
			connects++
		}
	}
	t.Logf("30e join: %d of %d MiB units drawn in %v; refused by the PC's client=%d; broker refusals=%v; PC connects=%d",
		phone.count("event"), units, time.Since(started).Round(10*time.Millisecond), refusedLocally.Load(), refusals, connects)
	if phone.count("event") != units || refusedLocally.Load() != 0 || len(refusals) != 0 || connects != 1 {
		t.Fatal("the 32 MiB join did not arrive whole on one unrefused link")
	}
}

// cuttableProxy stands between the PC and the broker so a test can cut the network: Cut
// drops every connection and refuses new ones until Restore.
type cuttableProxy struct {
	t        *testing.T
	target   string
	listener net.Listener
	address  string
	mu       sync.Mutex
	open     []net.Conn
}

func newCuttableProxy(t *testing.T, brokerAddress string) *cuttableProxy {
	parsed, err := connectURL(brokerAddress)
	if err != nil {
		t.Fatal(err)
	}
	host := hostOf(parsed)
	if !strings.Contains(host, ":") {
		t.Skipf("the broker address %q names no port to proxy", brokerAddress)
	}
	p := &cuttableProxy{t: t, target: host}
	p.Restore()
	p.address = "ws://" + p.listener.Addr().String() + "/v1/connect"
	t.Cleanup(p.Cut)
	return p
}

func (p *cuttableProxy) Restore() {
	listen := "127.0.0.1:0"
	if p.listener != nil {
		listen = p.listener.Addr().String()
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	p.listener = listener
	p.mu.Unlock()
	go func() {
		for {
			inbound, err := listener.Accept()
			if err != nil {
				return
			}
			outbound, err := net.Dial("tcp", p.target)
			if err != nil {
				_ = inbound.Close()
				continue
			}
			p.mu.Lock()
			p.open = append(p.open, inbound, outbound)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(outbound, inbound); _ = outbound.Close() }()
			go func() { _, _ = io.Copy(inbound, outbound); _ = inbound.Close() }()
		}
	}()
}

func (p *cuttableProxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = p.listener.Close()
	for _, connection := range p.open {
		_ = connection.Close()
	}
	p.open = nil
}

// Item 30e check 5: the network is cut for 40 s, once while the PC is idle and once while
// it runs a long request; each time the PC is connected again within 10 s of the network
// coming back.
func TestLiveCutLinkReconnectsWithinTenSeconds30e(t *testing.T) {
	address := liveAddress(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	agent, device, pairingID, pairingHex := livePair(t, ctx, address)
	proxy := newCuttableProxy(t, address)
	connected := make(chan time.Time, 16)
	client := NewClient(agent, Pairing{PairingID: pairingID, DeviceKeyID: device.KeyID(), DeviceSigning: device.SigningPublic(), DeviceAgreement: device.AgreementPublic()},
		Dial(proxy.address), func(_, plaintext []byte) []byte {
			var request struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(plaintext, &request)
			time.Sleep(70 * time.Second)
			return []byte(fmt.Sprintf(`{"v":1,"kind":"response","id":%q,"status":200,"body":{}}`, request.ID))
		})
	client.OnSessionEvent(func(message string) {
		if message == "connected" {
			connected <- time.Now()
		}
	})
	run, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = client.Run(run) }()
	select {
	case <-connected:
	case <-time.After(30 * time.Second):
		t.Fatal("the PC never connected")
	}
	for _, busy := range []bool{false, true} {
		if busy {
			phone := connectPhone(t, ctx, address, device, pairingHex, pairingID, agent.SigningPublic(), agent.KeyID())
			phone.send(t, "model.start", `{}`)
			time.Sleep(2 * time.Second)
		}
		proxy.Cut()
		time.Sleep(40 * time.Second)
		restored := time.Now()
		proxy.Restore()
		select {
		case at := <-connected:
			t.Logf("30e cut (busy=%t): connected again %v after the network came back", busy, at.Sub(restored).Round(10*time.Millisecond))
			if at.Sub(restored) > 10*time.Second {
				t.Fatalf("busy=%t: reconnected %v after the network came back", busy, at.Sub(restored))
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("busy=%t: not connected again within 10 s of the network coming back", busy)
		}
	}
}
