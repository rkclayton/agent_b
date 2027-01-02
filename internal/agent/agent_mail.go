package agent

import (
	"context"
	"errors"
	"time"

	"harness/internal/events"
	"harness/internal/session"
)

// ErrChatBusy refuses another agent's message while its chat runs; the sender waits its turn.
var ErrChatBusy = errors.New("this chat is running")

type agentMailKey struct{}

// WithAgentMail marks a submission as another agent's message (item 3cj).
func WithAgentMail(ctx context.Context, mail events.AgentMail) context.Context {
	return context.WithValue(ctx, agentMailKey{}, &mail)
}

func agentMailFrom(ctx context.Context) *events.AgentMail {
	mail, _ := ctx.Value(agentMailKey{}).(*events.AgentMail)
	return mail
}

// SetRunEnded is told of every run once it is over and its chat is free.
func (s *Scheduler) SetRunEnded(ended func(chat *session.Session, runID, reason, detail string)) {
	s.runEnded = ended
}

// AddRunEnded registers cleanup alongside the existing run observer.
func (s *Scheduler) AddRunEnded(ended func()) {
	previous := s.runEnded
	s.runEnded = func(chat *session.Session, runID, reason, detail string) {
		if previous != nil {
			previous(chat, runID, reason, detail)
		}
		ended()
	}
}

// SetCommandDenied observes only a person's decision, after the card is answered.
func (r *Runner) SetCommandDenied(report func(runID, tool, command string)) {
	r.gate.onCommandDenied = report
}

// SetAgentMail decides, before the model is called, whether a run another agent's message
// started goes on. A sentence ends the run with it.
func (r *Runner) SetAgentMail(admit func(context.Context, *session.Session, string, events.Message) string) {
	r.admitMail = admit
}

func (x *runState) admitAgentMail(messages []events.Message) runOutcome {
	if x.r.admitMail == nil {
		return runGoOnOutcome
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		if messages[i].AgentMail != nil {
			if refused := x.r.admitMail(x.ctx, x.s, x.runID, messages[i]); refused != "" {
				return x.stop("aborted_mid_run", refused, 0)
			}
		}
		break
	}
	return runGoOnOutcome
}

// WaitAgentJob shows the card for another agent's job. With after above zero an unanswered
// card decides "timeout" when it has passed. always is the sender's standing grant to offer.
func (g *Gate) WaitAgentJob(ctx context.Context, s *session.Session, runID, callID string, args map[string]any, after time.Duration, always StandingGrant) (string, error) {
	g.sequenceMu.Lock()
	wait, cleanup := g.beginWait(s, runID, callID, approvalAgentJob, always)
	wait.name = "agent job"
	wait.allowed = map[string]bool{"once": true, "deny": true, "approve": always.ID != ""}
	choices := [][]string{{"once", "Allow"}}
	if always.ID != "" {
		choices = append(choices, []string{"always", "Always allow from " + always.Subject})
	}
	data := map[string]any{"call_id": callID, "name": "agent job", "kind": "agent_job", "args": args, "boundary_escape": false, "approval_choices": append(choices, []string{"deny", "Deny"})}
	g.prepareExplanation(ctx, s, wait, data)
	if after > 0 {
		data["runs_at"] = time.Now().Add(after).UTC().Format(time.RFC3339)
		timer := time.AfterFunc(after, func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if !wait.decided && !wait.explanation.pressed {
				wait.decided = true
				wait.decision <- approvalSignal{decision: "timeout"}
			}
		})
		defer timer.Stop()
	}
	g.bus.Publish(events.New(events.ApprovalRequired, s.ID, runID, events.WithHuman(events.ApprovalRequired, data)))
	g.sequenceMu.Unlock()
	defer cleanup()
	return g.awaitDecision(ctx, s, runID, callID, wait)
}

// AgentJobGrant is "Always allow from" one agent to another.
func AgentJobGrant(fromID, from, toID, to string) StandingGrant {
	return StandingGrant{ID: "agent|" + fromID + "|" + toID, Kind: "agent", Subject: from, Tool: "agent job to " + to, Card: "agent"}
}

func (g *Gate) HasStandingGrant(id string) bool {
	return g.standingPath != "" && g.hasStandingGrant(id)
}
