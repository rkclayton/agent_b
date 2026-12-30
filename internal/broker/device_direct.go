package broker

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"harness/internal/direct"
	"harness/internal/events"
)

// deviceDirect is the device's direct route for one transport session (item 34d).
type deviceDirect struct {
	attempt *direct.Attempt
	route   *routeTransport
	decided chan struct{}
	result  direct.Result
	pinned  bool
	started time.Time
	lan     bool // item 3ct: the LAN connection, not a direct attempt
}

// DirectHello is the app unit the device sends upstream on a new relay session
// to say it can take a direct route (§ 3).
const relayFallbackCap = "relay-fallback"

var DirectHello = []byte(`{"v":1,"kind":"direct.hello","version":1,"caps":["dc-v1","keepalive-15","` + relayFallbackCap + `","` + lanCap + `"]}`)

// EnableDirect lets the device answer the agent's offers (§ 3); stun is the
// broker host's STUN address, "host:3478". The device then sends DirectHello
// itself on each relay session.
func (d *DeviceClient) EnableDirect(stun string) {
	d.mu.Lock()
	d.directOn, d.directSTUN = true, stun
	d.mu.Unlock()
}

// Route is the route this transport session pinned: "lan", "direct" or "relay" — the
// label the app shows (§ 7.1: the client's own state, never the broker's).
func (d *DeviceClient) Route() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pinnedLocked() {
		return d.directNow.word()
	}
	return RouteRelay
}

func (s *deviceDirect) word() string {
	if s.lan {
		return RouteLAN
	}
	return RouteDirect
}

func (d *DeviceClient) pinnedLocked() bool { return d.directNow != nil && d.directNow.pinned }

// Held is how many units wait for a direct route (item 352).
func (d *DeviceClient) Held() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.held.units)
}

// flushHeld sends the held units, oldest first, once a direct route is pinned, each under
// its own handle; it stops and keeps the rest when the route is no longer direct.
func (d *DeviceClient) flushHeld() {
	d.mu.Lock()
	if d.held.flushing {
		d.mu.Unlock()
		return
	}
	d.held.flushing = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.held.flushing = false
		d.mu.Unlock()
	}()
	for {
		d.mu.Lock()
		unit, ok := d.held.front()
		d.mu.Unlock()
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), deliveryLifetime)
		_, err := d.sendHandle(ctx, unit.plaintext, unit.handle)
		cancel()
		if err != nil {
			// retained means sealed and kept for RESEND; anything else waits again
			d.mu.Lock()
			_, retained := d.pending[unit.handle.id]
			if !retained && unit.handle.Outcome() == "" {
				d.held.putBack(unit)
			}
			d.mu.Unlock()
			if !retained {
				return
			}
		}
	}
}

// OnRoute is told the route each time a transport session selects one.
func (d *DeviceClient) OnRoute(route func(string)) {
	d.mu.Lock()
	d.routeChanged = route
	d.mu.Unlock()
}

// sayHello sends direct.hello once per transport session, on its relay session.
func (d *DeviceClient) sayHello(ctx context.Context, t Transport) {
	route := asRoute(t)
	d.mu.Lock()
	if !d.directOn || route == nil || d.helloSent {
		d.mu.Unlock()
		return
	}
	d.helloSent = true
	session := d.session
	d.mu.Unlock()
	time.AfterFunc(direct.SetupBudget+handshakeLimit, func() {
		d.mu.Lock()
		same, offered, changed := d.session == session, d.directNow != nil, d.routeChanged
		d.mu.Unlock()
		if !same || offered || route.Pinned() {
			return // an offered attempt settles the route itself when it ends (directDone)
		}
		// the PC offered no direct route at all: the relay is what is left
		if _, known := d.planToken(); known {
			d.settleRelay(route, changed)
		}
	})
	go func() { _ = d.sendNow(ctx, DirectHello) }()
}

// answerDirect records the offer on the broker reader before it can receive the
// following candidates. Opening the channel runs separately from the reader.
func (d *DeviceClient) answerDirect(ctx context.Context, t Transport, offer direct.Frame) {
	route := asRoute(t)
	agent := d.Pairing()
	d.mu.Lock()
	enabled, stun, session := d.directOn, d.directSTUN, d.session
	if !enabled || route == nil || session == nil || d.directNow != nil || d.seenAttempts[offer.AttemptID] {
		d.mu.Unlock()
		return
	}
	if d.seenAttempts == nil {
		d.seenAttempts = map[string]bool{}
	}
	d.seenAttempts[offer.AttemptID] = true
	state := &deviceDirect{route: route, decided: make(chan struct{}), started: d.now()}
	d.directNow = state
	d.mu.Unlock()
	sessionID, err := hex.DecodeString(session.SessionID())
	if err != nil {
		d.directDone(state, direct.Result{Stage: direct.StageOffered, Class: direct.ClassProof})
		return
	}
	config := direct.Config{Role: direct.Device, STUN: stun,
		Peer: direct.Peer{PairingID: agent.PairingID, LocalKeyID: d.identity.KeyID(), PeerKeyID: agent.DeviceKeyID,
			Identity: ed25519.NewKeyFromSeed(d.identity.SigningSeed), PeerKey: ed25519.PublicKey(agent.DeviceSigning)},
		Relay: direct.Relay{ChannelBinding: session.HandshakeHash(), SessionID: sessionID},
		Send: func(kind byte, frame direct.Frame) error {
			encoded, err := Encode(kind, frame)
			if err != nil {
				return err
			}
			return route.currentBroker().Send(encoded)
		},
		Receive:   route.fromDirect,
		Loopback:  d.directLoop,
		AcceptMax: d.directAccept, Unstated: d.directUnstated,
	}
	attempt, err := direct.Answer(config, offer)
	if err != nil {
		d.directDone(state, direct.Result{Stage: direct.StageOffered, Class: direct.SetupClass(err)})
		return
	}
	d.mu.Lock()
	state.attempt = attempt
	d.mu.Unlock()
	go d.openDirectAnswer(ctx, state, attempt)
}

func (d *DeviceClient) openDirectAnswer(ctx context.Context, state *deviceDirect, attempt *direct.Attempt) {
	route := state.route
	endpoint, result := attempt.Wait(ctx)
	if endpoint == nil {
		d.directDone(state, result)
		return
	}
	if result, ended := attempt.Ended(); ended {
		d.directDone(state, result)
		return
	}
	route.attach(endpoint)
	if result, ended := attempt.Ended(); ended && result.Stage != direct.StagePinned {
		route.detach()
		d.directDone(state, result)
		return
	}
	// the agent runs the Noise session; give up if it has not pinned in time
	select {
	case <-state.decided:
	case <-time.After(handshakeLimit):
		route.detach()
		d.directDone(state, attempt.Fail(direct.ClassPeerTimeout))
	case <-ctx.Done():
	}
}

// directFrame takes a signaling frame the broker forwarded to the device.
func (d *DeviceClient) directFrame(ctx context.Context, t Transport, frame Frame) error {
	d.mu.Lock()
	state := d.directNow
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	d.mu.Unlock()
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
	if frame.Type == direct.FrameOffer {
		d.answerDirect(ctx, t, signal)
		return nil
	}
	if attempt != nil {
		attempt.Handle(frame.Type, signal)
		if frame.Type == direct.FrameEnd {
			if result, ended := attempt.Ended(); ended && result.Stage != direct.StagePinned {
				go func() {
					state.route.detach()
					d.directDone(state, result)
				}()
			}
		}
	}
	return nil
}

// directPinned is the device's SESSION_READY having gone out on the channel.
func (d *DeviceClient) directPinned(t Transport) {
	route := asRoute(t)
	d.mu.Lock()
	state := d.directNow
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	d.mu.Unlock()
	if route == nil || state == nil || attempt == nil && !state.lan {
		return
	}
	route.pin()
	d.mu.Lock()
	state.pinned = true
	if state.lan {
		d.routes.add(RouteLAN, d.connectTookLocked())
	} else {
		d.routes.add(RouteDirect, d.now().Sub(state.started))
	}
	d.mu.Unlock()
	if state.lan {
		d.directDone(state, direct.Result{})
	} else {
		d.directDone(state, attempt.Pinned())
	}
	go d.flushHeld() // item 352: what waited for a direct route starts by itself
}

// connectTookLocked is the time since Connect was called, for the session that call led to.
func (d *DeviceClient) connectTookLocked() time.Duration {
	if d.connecting.IsZero() {
		return 0
	}
	took := d.now().Sub(d.connecting)
	d.connecting = time.Time{}
	return took
}

func (d *DeviceClient) directDone(state *deviceDirect, result direct.Result) {
	d.mu.Lock()
	select {
	case <-state.decided:
		d.mu.Unlock()
		return
	default:
		close(state.decided)
	}
	state.result = result
	client, changed := d.client, d.routeChanged
	route := "relay"
	if state.pinned {
		route = state.word()
	}
	d.mu.Unlock()
	if !state.pinned && !state.lan {
		d.settleRelay(state.route, changed)
	} else if changed != nil {
		changed(route)
	}
	if state.lan {
		return
	}
	d.observe(events.DirectAttempt, attemptRecord(result, strings.ReplaceAll(client, "/", "-")))
}

// waitRoute holds an upstream unit while the route is being selected (§ 2 step 4).
func (d *DeviceClient) waitRoute(ctx context.Context) {
	d.mu.Lock()
	state := d.directNow
	d.mu.Unlock()
	if state == nil {
		return
	}
	select {
	case <-state.decided:
	case <-ctx.Done():
	case <-time.After(direct.SetupBudget + handshakeLimit):
	}
}

// endDirect forgets the transport session's route.
func (d *DeviceClient) endDirect() {
	d.mu.Lock()
	state := d.directNow
	d.directNow, d.helloSent = nil, false
	var attempt *direct.Attempt
	if state != nil {
		attempt = state.attempt
	}
	d.mu.Unlock()
	if state != nil {
		select {
		case <-state.decided:
		default:
			if attempt != nil {
				attempt.Lost()
			}
			d.directDone(state, direct.Result{Stage: direct.StageEligible, Class: direct.ClassSignalingLost})
		}
	}
}

func (d *DeviceClient) recoverDirect(route *routeTransport, event func(string)) bool {
	d.sendMu.Lock()
	silent, ok := route.beginRecovery()
	if !ok {
		d.sendMu.Unlock()
		return false
	}
	word := d.Route()
	d.endDirect()
	d.mu.Lock()
	changed, client := d.routeChanged, d.client
	d.mu.Unlock()
	d.sendMu.Unlock()
	if changed != nil {
		changed(RouteRelay)
	}
	event(fmt.Sprintf("%s route lost fell_back=relay silent_s=%.3f", word, silent.Seconds()))
	if word == RouteLAN {
		return true
	}
	d.observe(events.DirectAttempt, routeLossRecord(silent, strings.ReplaceAll(client, "/", "-")))
	return true
}

func (d *DeviceClient) replayOnRelay(route *routeTransport, transport Transport) error {
	route.finishRecovery()
	type retained struct {
		id string
		devicePending
	}
	d.mu.Lock()
	units := make([]retained, 0, len(d.pending))
	for id, pending := range d.pending {
		units = append(units, retained{id, pending})
	}
	d.mu.Unlock()
	slices.SortFunc(units, func(a, b retained) int { return cmp.Compare(a.order, b.order) })
	for _, unit := range units {
		messageID, _ := hex.DecodeString(unit.id)
		err := d.sealLocked(transport, messageID, unit.plaintext, true)
		if err == ErrDirectRouteRequired {
			d.holdAgain(unit.id)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}
