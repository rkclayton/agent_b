package broker

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
)

// ScanSecret belongs to exactly one live QR. It never enters a Pairing.
type ScanSecret struct{ key [32]byte }

func NewScanSecret() *ScanSecret {
	s := new(ScanSecret)
	rand.Read(s.key[:])
	return s
}

func (s *ScanSecret) scheme() string {
	if s == nil {
		return ""
	}
	return "hmac-sha256-v1"
}

func (s *ScanSecret) Link(code string, key []byte) string {
	return PairingLink(code, key) + "&s=" + base64.RawURLEncoding.EncodeToString(s.key[:])
}

func readScan(link string) (*ScanSecret, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return nil, errors.New("pairing link: invalid URL")
	}
	var s *ScanSecret
	for _, part := range strings.Split(u.Fragment, "&") {
		name, v, _ := strings.Cut(part, "=")
		if name != "s" {
			continue
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(v)
		if s != nil || err != nil || len(raw) != 32 || len(v) != 43 {
			return nil, errors.New("pairing link: invalid scan secret")
		}
		s = new(ScanSecret)
		copy(s.key[:], raw)
	}
	return s, nil
}

func BeginScanPairing(t Transport, id Identity, code string, s *ScanSecret, receive func() (Frame, error), confirm func(PairingOffer) bool) (Pairing, error) {
	raw, err := DecodePairingCode(code)
	if err != nil {
		return Pairing{}, err
	}
	return beginPairing(t, id, code, raw, nil, s, receive, confirm)
}

func (s *ScanSecret) proof(role string, transcript []byte) []byte {
	m := hmac.New(sha256.New, s.key[:])
	m.Write([]byte("agentb/scan-proof/v1\x00" + role + "\x00"))
	m.Write(transcript)
	return m.Sum(nil)
}

func IsLegacyScan(f Frame) bool {
	var p ErrorPayload
	return f.Type == FrameError && DecodeInto(f.Payload, &p) == nil && !p.Fatal && p.Code == "scan_proof" && p.Detail == "proof_unexpected"
}

var ErrScanProof = errors.New("pairing: scan proof failed")

func (s *ScanSecret) exchange(t Transport, role, peer, id string, transcript []byte, receive func() (Frame, error)) (bool, error) {
	if err := deviceSend(t, FramePairProof, map[string]string{"pairing_id": id, "proof": base64.RawURLEncoding.EncodeToString(s.proof(role, transcript))}); err != nil {
		return false, err
	}
	f, err := receive()
	if err != nil {
		return false, errors.Join(ErrScanProof, err)
	}
	if IsLegacyScan(f) {
		return false, nil
	}
	var p map[string]string
	if f.Type != FramePairProof || DecodeInto(f.Payload, &p) != nil || len(p) != 2 || p["pairing_id"] != id || len(p["proof"]) != 43 {
		return false, ErrScanProof
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(p["proof"])
	if err != nil || !hmac.Equal(raw, s.proof(peer, transcript)) {
		return false, errors.Join(ErrScanProof, deviceSend(t, FramePairProof, map[string]string{"pairing_id": id, "failed": "mismatch"}))
	}
	return true, nil
}
