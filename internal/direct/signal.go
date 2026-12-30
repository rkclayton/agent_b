// Package direct is the direct paired route of `agentb-direct-v1`
// (docs/direct-transport-v1.md): signaling sealed under the relay
// session and carried by the broker, a WebRTC data channel between the PC and
// the phone, and a fresh protocol-v1 Noise session on it. Both roles live here
// — the agent (the PC) and the device (the phone, through pkg/brokerclient).
package direct

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

// Version is the contract's version; the caps words are § 3's.
const (
	Version      = 1
	CapDirect    = "dc-v1"
	CapKeepalive = "keepalive-15"
	// CapMaxMessage, followed by a decimal byte count, is the largest session-channel
	// message the end that sends it accepts (§ 3, item 35s). It travels in caps because a
	// peer that predates it keeps an unknown word as it is, so the signature still verifies.
	CapMaxMessage = "max-message-"
)

// The other end's message limit when it states none or states too little (§ 11, item 35s).
const (
	// UnstatedMaxMessage is the limit taken for a peer that states none: the smallest any
	// released phone is known to accept beyond SCTP's old default (its sending limit).
	UnstatedMaxMessage = 262144
	// FloorMaxMessage is SCTP's default, which every WebRTC stack accepts; a stated limit
	// below it is taken as it.
	FloorMaxMessage = 65536
)

// MaxMessageWord is the caps word stating limit.
func MaxMessageWord(limit int) string { return CapMaxMessage + strconv.Itoa(limit) }

// StatedMaxMessage is the limit a peer's caps state, within [FloorMaxMessage,
// MaxMessageSize]; ok is false when they state none (or nothing readable).
func StatedMaxMessage(caps []string) (int, bool) {
	for _, word := range caps {
		digits, found := strings.CutPrefix(word, CapMaxMessage)
		if !found {
			continue
		}
		limit, err := strconv.Atoi(digits)
		if err != nil || limit <= 0 {
			return 0, false
		}
		return min(max(limit, FloorMaxMessage), MaxMessageSize), true
	}
	return 0, false
}

// PeerMaxMessage is the limit to send under for a peer with these caps.
func PeerMaxMessage(caps []string) int {
	if limit, ok := StatedMaxMessage(caps); ok {
		return limit
	}
	return UnstatedMaxMessage
}

// Directions of a sealed body (§ 4.3).
const (
	AgentToDevice byte = 0x01
	DeviceToAgent byte = 0x02
)

// Header is a signaling frame's clear header (§ 4.1). The broker reads only it.
type Header struct {
	PairingID      string `json:"pairing_id"`
	AttemptID      string `json:"attempt_id"`
	SenderKeyID    string `json:"sender_key_id"`
	RecipientKeyID string `json:"recipient_key_id"`
	Seq            uint64 `json:"seq"`
	ExpiresAt      int64  `json:"expires_at"`
}

// Frame is a whole endpoint frame: the header and its sealed body.
type Frame struct {
	Header
	Body string `json:"body"`
}

// Refused is the broker's DIRECT_REFUSED payload (§ 4.2).
type Refused struct {
	PairingID  string `json:"pairing_id"`
	AttemptID  string `json:"attempt_id"`
	Reason     string `json:"reason"`
	Clock      string `json:"clock,omitempty"`
	ClockSkewS int64  `json:"clock_skew_s,omitempty"`
}

// Description is an offer or an answer body (§ 4.3), keys in the contract's order.
type Description struct {
	Type            string   `json:"type"`
	Version         int      `json:"version"`
	Caps            []string `json:"caps"`
	ICEUfrag        string   `json:"ice_ufrag"`
	ICEPwd          string   `json:"ice_pwd"`
	DTLSFingerprint string   `json:"dtls_fingerprint"`
	Signature       string   `json:"signature,omitempty"`
}

// Candidate is one trickled ICE candidate body.
type Candidate struct {
	Type      string `json:"type"`
	Candidate string `json:"candidate"`
}

// End is why an end stopped its attempt (§ 9 words).
type End struct {
	Type  string `json:"type"`
	Stage string `json:"stage"`
	Class string `json:"class"`
	NAT   string `json:"nat,omitempty"`
}

// Canonical is the contract's canonical JSON: the struct's key order, no
// whitespace, no HTML escaping.
func Canonical(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// AAD is the header as canonical JSON (§ 4.3).
func (h Header) AAD() []byte {
	data, _ := Canonical(h)
	return data
}

// SignalKey derives the attempt's sealing key from the relay session's Noise
// channel binding h (§ 4.3).
func SignalKey(channelBinding, pairingID, attemptID []byte) ([]byte, error) {
	salt := sha256.Sum256(append(append([]byte("agentb-direct-v1"), pairingID...), attemptID...))
	return hkdf.Key(sha256.New, channelBinding, salt[:], "agentb-direct-signal-v1", 32)
}

// Nonce is direction || 0x000000 || uint64be(seq).
func Nonce(direction byte, seq uint64) []byte {
	nonce := make([]byte, chacha20poly1305.NonceSize)
	nonce[0] = direction
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return nonce
}

// Seal seals a body plaintext under the header.
func Seal(key []byte, direction byte, header Header, plaintext []byte) (string, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nil, Nonce(direction, header.Seq), plaintext, header.AAD())), nil
}

// ErrUnopened is a body that does not open: the attempt ends proof_rejected.
var ErrUnopened = errors.New("direct: body does not open")

// Open opens a frame's body.
func Open(key []byte, direction byte, frame Frame) ([]byte, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(frame.Body)
	if err != nil || len(sealed) > 4096 {
		return nil, ErrUnopened
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, Nonce(direction, frame.Seq), sealed, frame.Header.AAD())
	if err != nil {
		return nil, ErrUnopened
	}
	return plain, nil
}

// ProofInput is § 4.4's signed digest for an offer or an answer.
func ProofInput(kind string, header Header, sessionID []byte, bodyWithoutSignature []byte) ([32]byte, error) {
	if kind != "offer" && kind != "answer" {
		return [32]byte{}, fmt.Errorf("direct: no proof for %q", kind)
	}
	if len(sessionID) != 16 {
		return [32]byte{}, errors.New("direct: the session id is not 16 bytes")
	}
	input := append([]byte("agentb-direct-"+kind+"-v1"), 0x01)
	pairing, err := id16(header.PairingID)
	if err != nil {
		return [32]byte{}, err
	}
	input = append(append(input, pairing...), sessionID...)
	for _, value := range []string{header.AttemptID, header.SenderKeyID, header.RecipientKeyID} {
		id, err := id16(value)
		if err != nil {
			return [32]byte{}, err
		}
		input = append(input, id...)
	}
	input = binary.BigEndian.AppendUint64(input, uint64(header.ExpiresAt))
	body := sha256.Sum256(bodyWithoutSignature)
	return sha256.Sum256(append(input, body[:]...)), nil
}

// id16 decodes a 32-hex id.
func id16(value string) ([]byte, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != 16 {
		return nil, fmt.Errorf("direct: %q is not a 16-byte id", value)
	}
	return raw, nil
}

// Sign fills the description's signature for this header and session.
func Sign(identity ed25519.PrivateKey, header Header, sessionID []byte, description *Description) error {
	description.Signature = ""
	body, err := Canonical(description)
	if err != nil {
		return err
	}
	digest, err := ProofInput(description.Type, header, sessionID, body)
	if err != nil {
		return err
	}
	description.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(identity, digest[:]))
	return nil
}

// ErrProof is a description whose signature does not verify (proof_rejected).
var ErrProof = errors.New("direct: the proof does not verify")

// Verify checks a description's signature against the paired identity key.
func Verify(peer ed25519.PublicKey, header Header, sessionID []byte, description Description) error {
	signature, err := base64.RawURLEncoding.DecodeString(description.Signature)
	if err != nil {
		return ErrProof
	}
	description.Signature = ""
	body, err := Canonical(description)
	if err != nil {
		return err
	}
	digest, err := ProofInput(description.Type, header, sessionID, body)
	if err != nil || !ed25519.Verify(peer, digest[:], signature) {
		return ErrProof
	}
	return nil
}
