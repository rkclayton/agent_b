package broker

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/direct"
	"harness/internal/events"
	"harness/internal/failure"
)

// directState is the agent's direct route for one transport session
// (docs/direct-transport-v1.md, item 34d).
type directState struct {
	attempt       *direct.Attempt
	route         *routeTransport
	decided       chan struct{} // closed when the route is selected
	started       time.Time
	session       *Session // the relay session it was offered on
	relayFallback bool
	lan           bool // item 3ct: the phone's LAN connection, not a direct attempt
}

// EnableDirect lets the agent offer a direct route when the device says it can
// (§ 3); stun is the broker host's STUN address, "host:3478".
func (c *Client) EnableDirect(stun string) {
	c.mu.Lock()
	c.directSTUN, c.directOn = stun, true
	c.mu.Unlock()
}

// Route is the route this transport session pinned: "lan", "direct" or "relay".
func (c *Client) Route() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.directNow != nil && c.directNow.route != nil && c.directNow.route.Pinned() {
		return c.directNow.word()
	}
	return RouteRelay
}

func (s *directState) word() string {
	if s.lan {
		return RouteLAN
	}
	return RouteDirect
}

// routeShownLocked is the word Settings shows for the linked phone: "lan", "direct" or
// "relay" once this transport session's route is settled, else empty (§ 7.1). A session
// on the relay whose phone has not said direct.hello yet is still connecting; one that
// never says it is on the relay for good when the setup time is over. A phone shown on
// the relay stays so while a later attempt runs.
func (c *Client) routeShownLocked() string {
	word := RouteRelay
	if state := c.directNow; state != nil {
		if state.route != nil && state.route.Pinned() {
			word = state.word()
		} else if !state.fellBack() {
			word = c.shownRoute
		}
	} else if c.directOn && c.now().Sub(c.connectedAt) < direct.SetupBudget+handshakeLimit {
		word = c.shownRoute
	}
	c.shownRoute = word
	return word
}

// DeliverWhenDirect is Deliver for a unit that may wait (item 352). On a direct route it
// is Deliver. On the relay a unit of a waiting kind is held, in order and within the
// held bound, and nil is returned; it starts by itself when a direct route is pinned, in
// this transport session or a later one. A full held list keeps nothing and returns an
// error that errors.Is finds as ErrDirectRouteRequired. A unit of any other kind is Deliver.
func (c *Client) DeliverWhenDirect(plaintext []byte) error {
	if !WaitsForDirect(plaintext) {
		return c.Deliver(plaintext)
	}
	c.waitRoute()
	c.mu.Lock()
	if route := c.routeShownLocked(); c.held.busy() || route != RouteDirect && route != RouteLAN {
		added := c.held.add(heldUnit{plaintext: append([]byte(nil), plaintext...)})
		c.mu.Unlock()
		if !added {
			return errHeldFull
		}
		return nil
	}
	c.mu.Unlock()
	return c.deliverUnit(plaintext, true)
}

// flushHeld sends the held units, oldest first, once a direct route is pinned; it stops
// and keeps the rest when the route is no longer direct.
func (c *Client) flushHeld() {
	c.mu.Lock()
	if c.held.flushing {
		c.mu.Unlock()
		return
	}
	c.held.flushing = true
	c.mu.Unlock()
	sent := 0
	defer func() {
		c.mu.Lock()
		c.held.flushing = false
		c.mu.Unlock()
		if sent > 0 {
			c.recordEvent(fmt.Sprintf("%d units that waited for a direct route were sent", sent))
		}
	}()
	for {
		c.mu.Lock()
		unit, ok := c.held.front()
		c.mu.Unlock()
		if !ok {
			return
		}
		if err := c.deliverUnit(unit.plaintext, true); err != nil {
			c.mu.Lock()
			c.held.putBack(unit)
			c.mu.Unlock()
			return
		}
		sent++
	}
}

// Held is how many units wait for a direct route.
func (c *Client) Held() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.held.units)
}

// helloUnit is the device's direct.hello (§ 3).
type helloUnit struct {
	Kind    string   `json:"kind"`
	Version int      `json:"version"`
	Caps    []string `json:"caps"`
}

func isDirectHello(plaintext []byte) (helloUnit, bool) {
	if !strings.Contains(string(plaintext[:min(len(plaintext), 64)]), `"direct.hello"`) {
		return helloUnit{}, false
	}
	var unit helloUnit
	if json.Unmarshal(plaintext, &unit) != nil || unit.Kind != "direct.hello" {
		return helloUnit{}, false
	}
	return unit, true
}

// offerDirect starts this transport session's one attempt (§ 2 step 3, § 7: no
// second attempt in the same transport session). Application units wait until
// the route is selected.
func (c *Client) offerDirect(ctx context.Context, transport Transport, hello helloUnit) {
	route := asRoute(transport)
	c.mu.Lock()
	enabled, stun, session := c.directOn, c.directSTUN, c.session
	if previous := c.directNow; previous != nil && previous.session != session && previous.fellBack() {
		// item 352: the broker connection outlived a transport session whose setup fell
		// back to the relay (item 350); the phone's new session is a new transport
		// session and gets its own attempt (§ 7: one per transport session)
		c.directNow = nil
	}
	if !enabled || route == nil || session == nil || c.directNow != nil {
		c.mu.Unlock()
		return
	}
	state := &directState{route: route, decided: make(chan struct{}), started: c.now(), session: session, relayFallback: contains(hello.Caps, relayFallbackCap)}
	c.directNow = state
	c.mu.Unlock()
	sessionID, err := hex.DecodeString(session.SessionID())
	compatible := hello.Version == direct.Version && contains(hello.Caps, direct.CapDirect)
	if err != nil || !compatible {
		c.directDone(state, direct.Result{Stage: direct.StageEligible, Class: direct.ClassVersion})
		return
	}
	config := direct.Config{Role: direct.Agent, STUN: stun,
		Peer: direct.Peer{PairingID: c.pairing.PairingID, LocalKeyID: c.identity.KeyID(), PeerKeyID: c.pairing.DeviceKeyID,
			Identity: ed25519.NewKeyFromSeed(c.identity.SigningSeed), PeerKey: ed25519.PublicKey(c.pairing.DeviceSigning)},
		Relay: direct.Relay{ChannelBinding: session.HandshakeHash(), SessionID: sessionID},
		Send: func(kind byte, frame direct.Frame) error {
			encoded, err := Encode(kind, frame)
			if err != nil {
				return err
			}
			return route.currentBroker().Send(encoded)
		},
		Receive:  route.fromDirect,
		Loopback: c.directLoop,
		Ready: func(attempt *direct.Attempt) {
			c.mu.Lock()
			state.attempt = attempt
			c.mu.Unlock()
		},
	}
	attempt, err := direct.Offer(config)
	if err != nil {
		c.directDone(state, direct.Result{Stage: direct.StageEligible, Class: direct.SetupClass(err)})
		return
	}
	c.recordEvent("direct offered")
	endpoint, result := attempt.Wait(ctx)
	if endpoint == nil {
		c.directDone(state, result)
		return
	}
	// the reader runs the new Noise session on the channel (frameDirectOpen)
	route.attach(endpoint)
}

// fellBack is an attempt that ended on the relay: decided and not pinned.
func (s *directState) fellBack() bool {
	select {
	case <-s.decided:
		return s.route == nil || !s.route.Pinned()
	default:
		return false
	}
}

// directFrame takes a signaling frame the broker forwarded (§ 4).
func (c *Client) directFrame(frame Frame) error {
	c.mu.Lock()
	state := c.directNow
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	c.mu.Unlock()
	if frame.Type == direct.FrameRefused {
		var refused direct.Refused
		if err := DecodeInto(frame.Payload, &refused); err != nil {
			return err
		}
		if attempt != nil {
			attempt.Refused(refused)
		}
		return nil
	}
	var signal direct.Frame
	if err := DecodeInto(frame.Payload, &signal); err != nil {
		return err
	}
	if attempt != nil {
		attempt.Handle(frame.Type, signal)
	}
	return nil
}

// directOpened runs the protocol-v1 Noise session on the open channel (§ 6). It
// runs on the reader, in order with everything else it reads.
func (c *Client) directOpened(ctx context.Context, transport Transport) error {
	c.mu.Lock()
	state := c.directNow
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	c.mu.Unlock()
	if attempt == nil {
		return nil
	}
	if err := c.establish(ctx, transport); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		state.route.detach()
		c.directDone(state, attempt.Fail(direct.ClassRouteLost))
		return nil
	}
	state.route.pin()
	limit := state.route.peerMax()
	c.mu.Lock()
	if c.lanPeer != nil && c.lanPeer == state.session {
		c.lanPeer = c.session
		c.tellLAN()
	}
	c.directMax = limit
	c.routes.add(RouteDirect, c.now().Sub(state.started))
	c.mu.Unlock()
	c.recordEvent(fmt.Sprintf("direct route pinned; the phone takes messages up to %d bytes", limit))
	c.directDone(state, attempt.Pinned())
	if err := c.resendDropped(transport); err != nil {
		return err
	}
	c.sendRefused(transport)
	go c.flushHeld()
	return nil
}

// directDone selects the route, releases the waiting units and sends one
// direct.attempt record (§ 9.1).
func (c *Client) directDone(state *directState, result direct.Result) {
	select {
	case <-state.decided:
		return
	default:
		close(state.decided)
		c.mu.Lock()
		c.signalLANLocked()
		c.mu.Unlock()
	}
	if state.lan {
		return // not a direct attempt
	}
	if result.Class == direct.ClassNone {
		c.mu.Lock()
		c.clockNotice = ""
		c.mu.Unlock()
	} else {
		record := fmt.Sprintf("direct fell back stage=%s class=%s elapsed_ms=%d", result.Stage, result.Class, max(0, result.Took.Milliseconds()))
		if result.RefusalReason != "" {
			record += " reason=" + result.RefusalReason
		}
		if notice := failure.Clock(result.ClockSkewS); notice != "" {
			c.mu.Lock()
			if !c.clockReported {
				c.clockReported = true
				c.clockNotice = notice
			}
			c.mu.Unlock()
			record += fmt.Sprintf(" clock=clock_off clock_side=agent clock_skew_s=%d", result.ClockSkewS)
		}
		c.recordEvent(record)
	}
	c.observe(events.DirectAttempt, attemptRecord(result, "windows-"+strings.TrimPrefix(buildinfo.Current().Tag, "v")))
}

// waitRoute holds an application unit while this transport session's route is
// being selected (§ 2 step 4), at most the setup budget and its handshake.
func (c *Client) waitRoute() {
	c.mu.Lock()
	state := c.directNow
	c.mu.Unlock()
	if state == nil {
		return
	}
	select {
	case <-state.decided:
	case <-time.After(direct.SetupBudget + handshakeLimit):
	}
}

// leaveDirect ends this transport session's direct route because why (fixed words) and
// forgets its attempt, so the phone's next session gets its own; the broker connection
// stays (item 35q). The pairing log's line gives the route's age and keepalive counts.
func (c *Client) leaveDirect(transport Transport, why string) {
	route := asRoute(transport)
	if route == nil {
		return
	}
	age, sent, heard, pinned := route.leave()
	c.endDirect()
	if pinned {
		c.recordEvent(fmt.Sprintf("direct route ended: %s; pinned %d s; keepalives sent %d heard %d; the broker connection stays", why, int(age/time.Second), sent, heard))
	}
}

func (c *Client) recoverDirect(route *routeTransport) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	enabled := c.directNow != nil && c.directNow.relayFallback
	word := RouteDirect
	if enabled {
		word = c.directNow.word()
	}
	c.mu.Unlock()
	if !enabled || route == nil {
		return false
	}
	silent, closedBy, ok := route.beginRecovery()
	if !ok {
		return false
	}
	c.mu.Lock()
	c.rateRefusals, c.rateTries, c.rateSince = 0, 0, time.Time{}
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.mu.Unlock()
	c.endDirect()
	c.recordEvent(routeLossMessage(word, silent, closedBy))
	if word == RouteLAN {
		return true
	}
	c.observe(events.DirectAttempt, routeLossRecord(silent, "windows-"+strings.TrimPrefix(buildinfo.Current().Tag, "v")))
	return true
}

func routeLossRecord(silent time.Duration, client string) map[string]any {
	return attemptRecord(direct.Result{Stage: direct.StagePinned, Class: direct.ClassRouteLost, Took: silent}, client)
}

// sendMu spans the relay handshake and replay so new sends cannot overtake the
// retained frames or consume the new session's counters first.
func (c *Client) replayOnRelay(route *routeTransport, transport Transport) error {
	route.finishRecovery()
	return c.replayPending(transport)
}

// replayPending seals every unit the phone has not acknowledged for the session now open;
// the caller holds sendMu.
func (c *Client) replayPending(transport Transport) error {
	c.mu.Lock()
	ids := append([]string(nil), c.pendingOrder...)
	c.dropped = nil
	c.mu.Unlock()
	for _, id := range ids {
		c.mu.Lock()
		delivery := c.pending[id]
		c.mu.Unlock()
		if delivery == nil {
			continue
		}
		err := c.sendLocked(delivery.MessageID, delivery.Plaintext, transport, deliverySend{hold: delivery.hold, reply: delivery.reply, replay: delivery})
		if err := c.relayRefusedResend(id, delivery, err); err != nil {
			return err
		}
	}
	return nil
}

// endDirect forgets the transport session's attempt; the next transport
// session may try again.
func (c *Client) endDirect() {
	c.mu.Lock()
	state := c.directNow
	c.directNow, c.shownRoute, c.connectedAt = nil, "", c.now()
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	c.mu.Unlock()
	if state != nil {
		select {
		case <-state.decided:
		default:
			if attempt != nil {
				attempt.Lost()
			}
			c.directDone(state, direct.Result{Stage: direct.StageEligible, Class: direct.ClassSignalingLost})
		}
	}
}

// attemptRecord is the direct.attempt fields: fixed words and numbers only.
func attemptRecord(result direct.Result, client string) map[string]any {
	fellBack := result.Class != direct.ClassNone
	nat := direct.NATUnknown
	switch result.NAT {
	case direct.NATNone, direct.NATEndpointIndependent, direct.NATAddressDependent:
		nat = result.NAT
	}
	return map[string]any{"stage": result.Stage, "class": result.Class, "nat": nat,
		"cand_host": min(result.Counts["host"], direct.MaxCandidates), "cand_srflx": min(result.Counts["srflx"], direct.MaxCandidates),
		"family": "unknown", "net": "unknown", "ms": min(result.Took.Milliseconds(), 600000), "fell_back": fellBack, "client": client}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// errSignalingLost ends a direct route whose broker connection did not come back
// within direct.BrokerLostHold (§ 8, § 10).
var errSignalingLost = errors.New("direct: the broker connection did not re-authenticate within the hold")

// holdDirect keeps a pinned, healthy direct route while the broker connection is
// lost (§ 8): application traffic stays on the route, the broker is dialled again
// with the reconnect backoff, and a connection that re-authenticates is put under
// the route. When the hold passes first, or the broker refuses this pairing, the
// route ends and so does the transport session (item 350).
func (c *Client) holdDirect(ctx context.Context, route *routeTransport, lost error) {
	c.recordEvent("no broker; the " + c.Route() + " route holds the session")
	hold := time.Duration(routeBrokerHold.Load())
	if route.onLAN() {
		hold = 10 * 365 * 24 * time.Hour // item 3ct: the LAN route does not need the broker
	}
	deadline := time.Now().Add(hold)
	go func() {
		backoff := time.Second
		for {
			wait := min(backoff, time.Until(deadline))
			select {
			case <-ctx.Done():
				return
			case <-route.stopped:
				return
			case <-time.After(max(wait, 0)):
			}
			if !time.Now().Before(deadline) {
				c.recordEvent("broker not back within " + hold.String() + "; the direct route closed")
				route.fail(errSignalingLost)
				return
			}
			attempt, cancel := context.WithDeadline(ctx, deadline)
			socket, err := c.dial(attempt)
			if err == nil {
				if err = c.authenticate(attempt, socket); err == nil {
					var query []byte
					if query, err = Encode(FramePeerQuery, peerQueryPayload{PairingID: hexID(c.pairing.PairingID)}); err == nil {
						err = socket.Send(query)
					}
				}
				if err != nil {
					_ = socket.Close(1000, "done")
				}
			}
			cancel()
			if err == nil {
				if tracked, ok := socket.(*socketTransport); ok && c.silence != nil {
					tracked.mu.Lock()
					tracked.silence, tracked.lastWrite = c.silence, time.Now()
					tracked.mu.Unlock()
				}
				c.brokerRegained.Store(true)
				route.replaceBroker(socket)
				c.mu.Lock()
				c.status.Reconnects++
				c.mu.Unlock()
				c.recordEvent("broker again; the route kept")
				return
			}
			var problem *Problem
			if errors.As(err, &problem) && problem.Fatal {
				c.recordEvent("broker refused while the direct route held: " + problem.Code)
				route.fail(problem)
				return
			}
			backoff = nextReconnectBackoff(backoff, false)
		}
	}()
}
