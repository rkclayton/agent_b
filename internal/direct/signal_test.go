package direct

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type vectorFrame struct {
	Frame          string `json:"frame"`
	Header         Header `json:"header"`
	BodyPlaintext  string `json:"body_plaintext"`
	ProofInputHash string `json:"proof_input_sha256"`
	SignalKey      string `json:"signal_key"`
	Nonce          string `json:"nonce"`
	AAD            string `json:"aad"`
	Body           string `json:"body"`
}

type vectorFile struct {
	Identities map[string]struct {
		Seed   string `json:"ed25519_seed"`
		Public string `json:"ed25519_public"`
		KeyID  string `json:"key_id"`
	} `json:"identities"`
	RelaySession struct {
		PairingID      string `json:"pairing_id"`
		ChannelBinding string `json:"channel_binding_h"`
		SessionID      string `json:"session_id"`
	} `json:"relay_session"`
	AcceptedSetup struct {
		Frames []vectorFrame `json:"frames"`
	} `json:"accepted_setup"`
	Refusals []struct {
		Name  string      `json:"name"`
		Frame vectorFrame `json:"frame"`
	} `json:"refusals"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "direct-transport-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file vectorFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

func mustHex(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Item 34d: the signaling layer reproduces every published accepted frame from
// the identities and the relay session alone — key, nonce, header, sealed body,
// proof digest and signature.
func TestSignalingReproducesTheAcceptedSetupVectors(t *testing.T) {
	file := loadVectors(t)
	session := file.RelaySession
	binding, sessionID := mustHex(t, session.ChannelBinding), mustHex(t, session.SessionID)
	keyOwner := map[string]string{}
	for name, identity := range file.Identities {
		keyOwner[identity.KeyID] = name
	}
	for _, frame := range file.AcceptedSetup.Frames {
		key, err := SignalKey(binding, mustHex(t, frame.Header.PairingID), mustHex(t, frame.Header.AttemptID))
		if err != nil || hex.EncodeToString(key) != frame.SignalKey {
			t.Fatalf("%s signal key %x, want %s", frame.Frame, key, frame.SignalKey)
		}
		direction := AgentToDevice
		if keyOwner[frame.Header.SenderKeyID] != "agent" {
			direction = DeviceToAgent
		}
		if got := hex.EncodeToString(Nonce(direction, frame.Header.Seq)); got != frame.Nonce {
			t.Fatalf("%s nonce %s, want %s", frame.Frame, got, frame.Nonce)
		}
		if got := string(frame.Header.AAD()); got != frame.AAD {
			t.Fatalf("%s aad %s, want %s", frame.Frame, got, frame.AAD)
		}
		body, err := Seal(key, direction, frame.Header, []byte(frame.BodyPlaintext))
		if err != nil || body != frame.Body {
			t.Fatalf("%s sealed body differs", frame.Frame)
		}
		opened, err := Open(key, direction, Frame{Header: frame.Header, Body: frame.Body})
		if err != nil || string(opened) != frame.BodyPlaintext {
			t.Fatalf("%s did not open: %v", frame.Frame, err)
		}
		// the other direction's nonce does not open it
		other := DeviceToAgent
		if direction == DeviceToAgent {
			other = AgentToDevice
		}
		if _, err := Open(key, other, Frame{Header: frame.Header, Body: frame.Body}); err == nil {
			t.Fatalf("%s opened under the other direction", frame.Frame)
		}
		if frame.Frame != "DIRECT_OFFER" && frame.Frame != "DIRECT_ANSWER" {
			continue
		}
		var description Description
		if err := json.Unmarshal(opened, &description); err != nil {
			t.Fatal(err)
		}
		canonical, _ := Canonical(description)
		if string(canonical) != frame.BodyPlaintext {
			t.Fatalf("%s canonical body differs:\n%s\n%s", frame.Frame, canonical, frame.BodyPlaintext)
		}
		withoutSignature := description
		withoutSignature.Signature = ""
		bare, _ := Canonical(withoutSignature)
		digest, err := ProofInput(description.Type, frame.Header, sessionID, bare)
		if err != nil || hex.EncodeToString(digest[:]) != frame.ProofInputHash {
			t.Fatalf("%s proof digest %x, want %s", frame.Frame, digest, frame.ProofInputHash)
		}
		sender := file.Identities[keyOwner[frame.Header.SenderKeyID]]
		public := ed25519.PublicKey(mustHex(t, sender.Public))
		if err := Verify(public, frame.Header, sessionID, description); err != nil {
			t.Fatalf("%s signature: %v", frame.Frame, err)
		}
		// re-signing with the seed gives the published signature (Ed25519 is deterministic)
		resigned := withoutSignature
		if err := Sign(ed25519.NewKeyFromSeed(mustHex(t, sender.Seed)), frame.Header, sessionID, &resigned); err != nil || resigned.Signature != description.Signature {
			t.Fatalf("%s re-signed differently", frame.Frame)
		}
		// another session or attempt does not verify
		wrongSession := sha256.Sum256(sessionID)
		if Verify(public, frame.Header, wrongSession[:16], description) == nil {
			t.Fatalf("%s verified under another session", frame.Frame)
		}
	}
}

// Item 34d check 2: the refusal vectors that reach a recipient fail as their
// names say — a wrong-pairing body does not open, a wrong signer does not verify.
func TestRefusalVectorsFailAtTheRecipient(t *testing.T) {
	file := loadVectors(t)
	binding, sessionID := mustHex(t, file.RelaySession.ChannelBinding), mustHex(t, file.RelaySession.SessionID)
	agent := ed25519.PublicKey(mustHex(t, file.Identities["agent"].Public))
	checked := 0
	for _, refusal := range file.Refusals {
		frame := refusal.Frame
		// the recipient derives its key from ITS pairing, not the frame's claim
		key, _ := SignalKey(binding, mustHex(t, file.RelaySession.PairingID), mustHex(t, frame.Header.AttemptID))
		opened, err := Open(key, AgentToDevice, Frame{Header: frame.Header, Body: frame.Body})
		switch {
		case frame.Header.PairingID != file.RelaySession.PairingID:
			if err == nil {
				t.Fatalf("%s: a wrong-pairing body opened", refusal.Name)
			}
			checked++
		case err == nil && (frame.Frame == "DIRECT_OFFER" || frame.Frame == "DIRECT_ANSWER"):
			var description Description
			_ = json.Unmarshal(opened, &description)
			if frame.Header.SenderKeyID != file.Identities["agent"].KeyID || Verify(agent, frame.Header, sessionID, description) != nil {
				checked++
			}
		}
	}
	if checked < 2 {
		t.Fatalf("only %d refusals were exercised at the recipient", checked)
	}
}
