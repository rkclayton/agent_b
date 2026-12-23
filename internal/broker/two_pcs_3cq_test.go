package broker

import (
	"crypto/rand"
	"encoding/base64"
	"slices"
	"testing"
	"time"
)

// Item 3cq: one phone key paired with two PCs has one broker connection, so the second PC's
// handshake and presence arrive on the link that serves the first. They are not this link's.
func TestAnotherPCsFramesLeaveTheLinkAlone3cq(t *testing.T) {
	replies := make(chan string, 4)
	b, _, device := linkThroughStandIn(t, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) })
	other, pairing, handshake, ephemeral := newIdentity(t), make([]byte, 16), make([]byte, 16), make([]byte, 32)
	for _, raw := range [][]byte{pairing, handshake, ephemeral} {
		_, _ = rand.Read(raw)
	}
	me := device.identity
	session, err := NewInitiator(other, me.AgreementPublic(), SessionPrologue(pairing, handshake, other.KeyID(), me.KeyID()), ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	noise, err := session.WriteInit()
	if err != nil {
		t.Fatal(err)
	}
	from := SessionFrame{PairingID: hexID(pairing), HandshakeID: hexID(handshake), SenderKeyID: hexID(other.KeyID()), RecipientID: hexID(me.KeyID())}
	opening := from
	opening.Noise, opening.Signature = base64.RawURLEncoding.EncodeToString(noise), base64.RawURLEncoding.EncodeToString(session.InitSignature(noise))
	finish := from
	finish.Confirmation = "AAAA"
	b.sendTo("device", FramePeer, peerPayload{PairingID: hexID(pairing), Connected: true})
	b.sendTo("device", FrameSessionInit, opening)
	b.sendTo("device", FrameSessionFinish, finish)
	b.sendTo("device", FramePeer, peerPayload{PairingID: hexID(pairing), Connected: false})
	roundTrip(t, device, replies, "still here")
	time.Sleep(100 * time.Millisecond)
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.closes) != 0 || slices.Contains(b.events, "peer gone") {
		t.Fatalf("the other PC reached this link: closes %v events %v", b.closes, b.events)
	}
}
