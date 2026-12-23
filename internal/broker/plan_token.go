package broker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Pairing tickets and plan tokens as the server signs them (the server repository's
// docs/pairing-ticket-v1.md, item 3ct): a new pairing is kept only with a ticket for this
// pair, and a device whose plan token has expired pauses its pairings until it has a new one.

// ServerTicketKey is the server's public signing key; its kid is 51438872.
const ServerTicketKey = "ErvGNoRNUUwFEvO7tlx0POOb2pIT0qIaWQ0yhhkJr5k"

const ticketClockSlack = 10 * time.Minute

var (
	// ErrPlanExpired pauses every pairing of this device until its plan token is renewed.
	ErrPlanExpired = errors.New("Offline too long — connect once to refresh")
	// ErrRelayNeedsPro ends a link that found neither the LAN nor a direct route.
	ErrRelayNeedsPro = errors.New("The PC can't be reached from this network, and the relay needs Pro")
)

// PlanToken is the server's word on this device's plan.
type PlanToken struct {
	Plan     string    `json:"plan"` // free or paid
	IssuedAt time.Time `json:"issued_at"`
	Expires  time.Time `json:"expires_at"`
}

func (p PlanToken) Expired(now time.Time) bool { return now.After(p.Expires.Add(ticketClockSlack)) }

type signedPayload struct {
	Version int    `json:"v"`
	KID     string `json:"kid"`
	KeyID   string `json:"key_id"`
	Agent   string `json:"agent_key_id"`
	Device  string `json:"device_key_id"`
	// the asker's own pairings this ticket's pairing takes the place of on the Free plan
	Replaces []struct {
		Agent  string `json:"agent_key_id"`
		Device string `json:"device_key_id"`
	} `json:"replaces"`
	PlanToken
}

func openSigned(domain, token string, server ed25519.PublicKey) (signedPayload, error) {
	var payload signedPayload
	body, mark, ok := strings.Cut(token, ".")
	raw, err := base64.RawURLEncoding.DecodeString(body)
	signature, markErr := base64.RawURLEncoding.DecodeString(mark)
	if !ok || err != nil || markErr != nil || len(server) != ed25519.PublicKeySize ||
		!ed25519.Verify(server, bytes.Join([][]byte{[]byte(domain), raw}, []byte{0}), signature) {
		return payload, errors.New("the server's signature is not valid")
	}
	kid := sha256.Sum256(server)
	if json.Unmarshal(raw, &payload) != nil || payload.Version != 1 || payload.KID != hex.EncodeToString(kid[:4]) {
		return payload, errors.New("the server's answer is not one this version reads")
	}
	return payload, nil
}

func ticketKey(encoded string) ed25519.PublicKey {
	key, _ := base64.RawURLEncoding.DecodeString(encoded)
	return key
}

// ReadPlanToken checks a plan token made for keyID; an expired one still reads.
func ReadPlanToken(token string, keyID []byte, serverKey string) (PlanToken, error) {
	payload, err := openSigned("agentb/plan-token/v1", token, ticketKey(serverKey))
	if err != nil {
		return PlanToken{}, err
	}
	if payload.KeyID != hexID(keyID) || payload.Plan != "free" && payload.Plan != "paid" || payload.Expires.IsZero() {
		return PlanToken{}, errors.New("the plan token is for another device")
	}
	return payload.PlanToken, nil
}

// CheckPairTicket says whether the ticket allows this PC and this phone to pair now.
func CheckPairTicket(ticket string, agentKeyID, deviceKeyID []byte, serverKey string, now time.Time) error {
	_, err := readPairTicket(ticket, agentKeyID, deviceKeyID, serverKey, now)
	return err
}

func readPairTicket(ticket string, agentKeyID, deviceKeyID []byte, serverKey string, now time.Time) (signedPayload, error) {
	payload, err := openSigned("agentb/pair-ticket/v1", ticket, ticketKey(serverKey))
	if err != nil {
		return payload, err
	}
	if payload.Agent != hexID(agentKeyID) || payload.Device != hexID(deviceKeyID) {
		return payload, errors.New("the pairing ticket is for another pair")
	}
	if now.Before(payload.IssuedAt.Add(-ticketClockSlack)) || payload.Expired(now) {
		return payload, errors.New("the pairing ticket has expired")
	}
	return payload, nil
}

// PlanAnswer is what the server says of this device's plan. Released lists the key IDs of
// the far ends whose pairing with it has ended, and Replaced those of them that a new
// pairing took the place of: a device that was not told on its link learns it here.
type PlanAnswer struct {
	Token    string   `json:"token"`
	Released []string `json:"released"`
	Replaced []string `json:"replaced"`
}

// FetchPlanToken asks the server for this device's plan token; base is https://host.
func FetchPlanToken(ctx context.Context, base string, identity Identity) (string, error) {
	answer, err := FetchPlan(ctx, base, identity)
	return answer.Token, err
}

// FetchPlan is FetchPlanToken with the pairings that ended.
func FetchPlan(ctx context.Context, base string, identity Identity) (PlanAnswer, error) {
	var answer PlanAnswer
	issued := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	_, err := askTicketServer(ctx, base+"/v1/pairing/plan", identity, map[string]any{"issued_at": issued},
		&answer, "agentb/plan-token-request/v1", hexID(identity.KeyID()), issued)
	return answer, err
}

// AskPairTicket asks once for the ticket of a pair, as "agent" (the PC) or "device" (the
// phone); it is empty while the server waits for the other end. An end asks between
// PAIR_PEER and its PAIR_CONFIRM: only then may the new pairing replace the one that
// fills a Free plan (item 3cy). `completes` promises that PAIR_CONFIRM follows.
func AskPairTicket(ctx context.Context, base string, identity Identity, role string, peerKeyID []byte) (string, error) {
	agent, device := hexID(identity.KeyID()), hexID(peerKeyID)
	if role == "device" {
		agent, device = device, agent
	}
	var answer struct {
		Ticket string `json:"ticket"`
	}
	issued := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	status, err := askTicketServer(ctx, base+"/v1/pairing/ticket", identity,
		map[string]any{"role": role, "peer_key_id": hexID(peerKeyID), "issued_at": issued, "completes": true},
		&answer, "agentb/pair-ticket-request/v1", role, agent, device, issued)
	if err == nil && status == http.StatusOK && answer.Ticket == "" {
		err = errors.New("the pairing service sent no ticket")
	}
	return answer.Ticket, err
}

// FetchPairTicket asks every two seconds until the server gives the ticket.
func FetchPairTicket(ctx context.Context, base string, identity Identity, role string, peerKeyID []byte) (string, error) {
	for {
		ticket, err := AskPairTicket(ctx, base, identity, role, peerKeyID)
		if err != nil || ticket != "" {
			return ticket, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func askTicketServer(ctx context.Context, address string, identity Identity, body map[string]any, into any, signed ...string) (int, error) {
	digest := sha256.Sum256([]byte(strings.Join(signed, "\x00")))
	body["ed25519_public"] = base64.RawURLEncoding.EncodeToString(identity.SigningPublic())
	body["x25519_public"] = base64.RawURLEncoding.EncodeToString(identity.AgreementPublic())
	body["signature"] = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(identity.SigningSeed), digest[:]))
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "Agent_b")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, errors.New("the pairing service could not be reached")
	}
	defer response.Body.Close()
	reader := json.NewDecoder(io.LimitReader(response.Body, 16<<10))
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusAccepted {
		return response.StatusCode, reader.Decode(into)
	}
	var problem struct {
		Error string `json:"error"`
	}
	_ = reader.Decode(&problem)
	if problem.Error == "" {
		problem.Error = "unavailable"
	}
	return response.StatusCode, &Problem{Code: problem.Error, Detail: fmt.Sprintf("pairing service answered %d", response.StatusCode)}
}
