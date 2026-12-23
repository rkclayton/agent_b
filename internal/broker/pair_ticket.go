package broker

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"
)

// Item 3da: a phone pairs only with the server's ticket for the pair, checked after
// PAIR_PEER and before its PAIR_CONFIRM (the server's docs/pairing-ticket-v1.md).

// pairTicketWait is how long the server holds one end's request for the other's.
const pairTicketWait = 10 * time.Minute

// The reasons a pairing without a good ticket ends with, as Problem.Code. The server's own
// refusals keep its words: free_plan_limit, ticket_expired, tombstoned, clock_skew,
// rate_limited, unavailable.
const (
	TicketMissing = "ticket_missing" // no ticket service, no answer, or the other end never asked
	TicketInvalid = "ticket_invalid" // not signed by the server, expired, or for another pair
)

var ticketRefusals = []string{"free_plan_limit", "ticket_expired", "tombstoned", "clock_skew", "rate_limited", "unavailable"}

// TicketService is the service that signs pairing tickets and plan tokens: Base is its
// "https://host", and Key its public signing key, ServerTicketKey when empty. The zero value
// has no service and refuses every pairing, so a test can never reach the real one by
// leaving it out.
type TicketService struct{ Base, Key string }

// PairTickets is TicketService's first name (v1.88.1).
type PairTickets = TicketService

func (s TicketService) key() string {
	return cmp.Or(s.Key, ServerTicketKey)
}

// ReplacedPairing names a pairing that a new one took the place of on the Free plan. A
// ticket names the far end's key and a broker notice the pairing; one of them may be empty.
type ReplacedPairing struct{ PairingID, PeerKeyID string }

func (s TicketService) check(ctx context.Context, identity Identity, role string, peer []byte) ([]ReplacedPairing, error) {
	refuse := func(code, detail string) ([]ReplacedPairing, error) {
		return nil, &Problem{Code: code, Detail: detail, Fatal: true}
	}
	if s.Base == "" {
		return refuse(TicketMissing, "no ticket service")
	}
	ctx, cancel := context.WithTimeout(ctx, pairTicketWait)
	defer cancel()
	ticket, err := FetchPairTicket(ctx, s.Base, identity, role, peer)
	var problem *Problem
	switch {
	case errors.As(err, &problem) && slices.Contains(ticketRefusals, problem.Code):
		return refuse(problem.Code, problem.Detail)
	case errors.As(err, &problem):
		return refuse(TicketMissing, problem.Detail)
	case err != nil:
		return refuse(TicketMissing, "the pairing service gave no ticket")
	}
	agent, device := identity.KeyID(), peer
	if role == "device" {
		agent, device = device, agent
	}
	payload, err := readPairTicket(ticket, agent, device, s.key(), time.Now())
	if err != nil {
		return refuse(TicketInvalid, err.Error())
	}
	replaces := []ReplacedPairing{}
	for _, old := range payload.Replaces {
		far := old.Device
		if role == "device" {
			far = old.Agent
		}
		replaces = append(replaces, ReplacedPairing{PeerKeyID: far})
	}
	return replaces, nil
}

// SetTicketService gives the service ConfirmPair asks, and the key ConfirmPair's ticket and
// SetPlanToken's token are checked with; call it before either. Without it no pairing is
// made, and plan tokens are checked with ServerTicketKey.
func (d *DeviceClient) SetTicketService(service TicketService) {
	d.mu.Lock()
	d.tickets = service
	d.mu.Unlock()
}

// SetPairTickets is SetTicketService's first name (v1.88.1).
func (d *DeviceClient) SetPairTickets(service PairTickets) { d.SetTicketService(service) }

// OnReplaced is told of each pairing a new one took the place of: by ConfirmPair, for this
// phone's own that its new pairing ended, and on a link whose PC was paired to another
// phone. The app forgets that pairing. It runs outside the client's mutex and should
// return promptly.
func (d *DeviceClient) OnReplaced(replaced func(ReplacedPairing)) {
	d.mu.Lock()
	d.replaced = replaced
	d.mu.Unlock()
}

func (d *DeviceClient) tellReplaced(old ReplacedPairing) {
	d.mu.Lock()
	tell := d.replaced
	d.mu.Unlock()
	if tell != nil {
		tell(old)
	}
}

// BeginTicketedPairing is BeginPairing for a phone that takes the agent's half, as when it
// answers an invitation on its account: after confirm, and before PAIR_CONFIRM, it waits
// for the server's ticket and checks it. It also returns the pairings the new one ended.
func BeginTicketedPairing(ctx context.Context, transport Transport, identity Identity, code string, receive func() (Frame, error), confirm func(PairingOffer) bool, tickets PairTickets) (Pairing, []ReplacedPairing, error) {
	var replaces []ReplacedPairing
	var refused error
	pairing, err := BeginPairing(transport, identity, code, receive, func(offer PairingOffer) bool {
		if confirm != nil && !confirm(offer) {
			return false
		}
		replaces, refused = tickets.check(ctx, identity, "agent", offer.DeviceKeyID)
		return refused == nil
	})
	if refused != nil {
		err = refused
	}
	if err != nil {
		return Pairing{}, nil, err
	}
	return pairing, replaces, nil
}
