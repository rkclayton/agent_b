package agent

import (
	"context"
	"fmt"
	"time"

	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

const NetworkRequested = "network.request"
const NetworkClosed = "network.closed"

type placeLabelKey struct{}

// WithPlaceLabel adds display metadata to a normal user submission.
func WithPlaceLabel(ctx context.Context, label string) context.Context {
	return context.WithValue(ctx, placeLabelKey{}, label)
}

type NetworkRequest struct {
	SessionID string    `json:"session_id"`
	CallID    string    `json:"call_id"`
	ChatName  string    `json:"chat_name"`
	Question  string    `json:"question"`
	Expires   time.Time `json:"expires_at"`
	Pairing   string    `json:"-"`
}

type networkWait struct {
	request NetworkRequest
	text    string
	closed  bool
}

func (g *Gate) PendingNetworks(pairing string) []NetworkRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	var requests []NetworkRequest
	for _, wait := range g.waiting {
		if wait.network != nil && !wait.decided && wait.network.request.Pairing == pairing && time.Now().Before(wait.network.request.Expires) {
			requests = append(requests, wait.network.request)
		}
	}
	return requests
}

func (g *Gate) AnswerNetwork(pairing, chat, call, decision, text string) error {
	g.mu.Lock()
	wait := g.waiting[approvalKey(chat, call)]
	if wait == nil || wait.decided || wait.network == nil || wait.network.request.Pairing != pairing || (decision != "expired" && !time.Now().Before(wait.network.request.Expires)) {
		g.mu.Unlock()
		return fmt.Errorf("network request unavailable")
	}
	wait.network.text = text
	wait.network.closed = true
	request := wait.network.request
	wait.decided = true
	wait.decision <- approvalSignal{decision: decision}
	g.mu.Unlock()
	g.bus.PublishTransient(events.New(NetworkClosed, "", "", request))
	return nil
}

func (r *Runner) askNetwork(ctx context.Context, chat *session.Session, runID, callID string, args map[string]any) tools.CallOutcome {
	if r.gate.unattended(chat) {
		return tools.CallOutcome{Content: "No one is here to approve the phone network reading.", OK: true}
	}
	question, _, err := r.tools.Question(chat, "ask_network", args)
	if err != nil {
		return tools.CallOutcome{Content: "error: " + err.Error()}
	}
	var pairing string
	if r.photoPairing != nil {
		pairing = r.photoPairing()
	}
	if pairing == "" {
		return tools.CallOutcome{Content: "No phone is connected.", OK: true}
	}
	g := r.gate
	request := NetworkRequest{SessionID: chat.ID, CallID: callID, ChatName: chat.Snapshot().Label, Question: question, Expires: time.Now().UTC().Add(2 * time.Minute), Pairing: pairing}
	g.sequenceMu.Lock()
	wait, cleanup := g.beginWait(chat, runID, callID, approvalNetwork, StandingGrant{})
	g.mu.Lock()
	wait.network = &networkWait{request: request}
	g.mu.Unlock()
	g.bus.Publish(events.New(events.ApprovalRequired, chat.ID, runID, map[string]any{"call_id": callID, "kind": "network", "name": "ask_network", "question": question}))
	g.bus.PublishTransient(events.New(NetworkRequested, "", "", request))
	g.sequenceMu.Unlock()
	timer := time.AfterFunc(time.Until(request.Expires), func() { _ = g.AnswerNetwork(pairing, chat.ID, callID, "expired", "") })
	defer func() {
		timer.Stop()
		cleanup()
		g.mu.Lock()
		closed := wait.network.closed
		g.mu.Unlock()
		if !closed {
			g.bus.PublishTransient(events.New(NetworkClosed, "", "", request))
		}
	}()
	decision, err := g.awaitDecision(ctx, chat, runID, callID, wait)
	if err != nil {
		return tools.CallOutcome{Content: "Network request canceled."}
	}
	result := "The phone declined the network reading."
	switch decision {
	case "sent":
		g.mu.Lock()
		result = wait.network.text
		g.mu.Unlock()
		chat.MarkOutsideContent("phone network reading")
	case "expired":
		result = "The phone network request expired."
	}
	return tools.CallOutcome{Content: result, OK: true}
}
