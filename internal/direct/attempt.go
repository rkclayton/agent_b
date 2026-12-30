package direct

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Frame types (§ 4.1). The broker forwards the first four and sends the fifth.
const (
	FrameOffer     byte = 0x50
	FrameAnswer    byte = 0x51
	FrameCandidate byte = 0x52
	FrameEnd       byte = 0x53
	FrameRefused   byte = 0x54
)

// Stages, in order (§ 9).
const (
	StageEligible  = "eligible"
	StageOffered   = "offered"
	StageAnswered  = "answered"
	StageGathering = "gathering"
	StageChecking  = "checking"
	StageConnect   = "connecting"
	StageSession   = "session"
	StagePinned    = "route_pinned"
)

// Failure classes (§ 9).
const (
	ClassNone          = "none"
	ClassNoCandidates  = "no_candidates"
	ClassUDPBlocked    = "udp_blocked"
	ClassNATBoth       = "nat_both_dependent"
	ClassPeerTimeout   = "peer_timeout"
	ClassSignalingLost = "signaling_lost"
	ClassProof         = "proof_rejected"
	ClassVersion       = "version_mismatch"
	ClassRevoked       = "pairing_revoked"
	ClassRouteLost     = "route_lost"
	ClassUnknown       = "unknown"
)

// Peer is one pairing as an attempt sees it.
type Peer struct {
	PairingID  []byte
	LocalKeyID []byte
	PeerKeyID  []byte
	Identity   ed25519.PrivateKey
	PeerKey    ed25519.PublicKey
}

// Relay is the relay session the signaling is sealed under.
type Relay struct {
	ChannelBinding []byte // the Noise handshake hash h
	SessionID      []byte // 16 bytes
}

// Send carries one signaling frame through the broker.
type Send func(frameType byte, frame Frame) error

// Config is one attempt's setting.
type Config struct {
	Role    Role
	Peer    Peer
	Relay   Relay
	Send    Send
	STUN    string
	Receive func([]byte) // session-channel messages once open
	// Ready registers the agent attempt before any offer or candidates leave.
	Ready func(*Attempt)
	Now   func() time.Time
	// Loopback is for tests: candidates from loopback addresses only.
	Loopback bool
	// AcceptMax is the largest session-channel message this end accepts and states;
	// zero is MaxMessageSize. Tests set it to stand in for a smaller peer (item 35s).
	AcceptMax int
	// Unstated sends no limit, as an end from before item 35s does (tests only).
	Unstated bool
}

// acceptMax is the limit this end states.
func (c Config) acceptMax() int {
	if c.AcceptMax > 0 {
		return c.AcceptMax
	}
	return MaxMessageSize
}

// caps are the words this end sends in its offer or answer.
func (c Config) caps() []string {
	if c.Unstated {
		return []string{CapDirect, CapKeepalive}
	}
	return []string{CapDirect, CapKeepalive, MaxMessageWord(c.acceptMax())}
}

// Result is how an attempt ended, for the route label and telemetry.
type Result struct {
	Stage         string
	Class         string
	NAT           string
	Counts        map[string]int
	Took          time.Duration
	RefusalReason string
	ClockSkewS    int64
}

// Attempt is one direct setup (§ 2 step 3).
type Attempt struct {
	config        Config
	header        Header
	key           []byte
	sendDir       byte
	openDir       byte
	endpoint      *Endpoint
	started       time.Time
	remote        chan Local
	done          chan struct{}
	mu            sync.Mutex
	seq           uint64
	stage         string
	class         string
	refusalReason string
	clockSkewS    int64
	pending       []string
	described     bool
	finished      bool
	localNAT      string
	peerNAT       string
	gathered      bool
	natSent       bool
}

// Offer starts an attempt as the agent: it gathers, sends DIRECT_OFFER and
// trickles its candidates.
func Offer(config Config) (*Attempt, error) {
	attemptID := make([]byte, 16)
	if _, err := rand.Read(attemptID); err != nil {
		return nil, &setupFailure{ClassProof, err}
	}
	now := config.now()
	header := Header{PairingID: hex.EncodeToString(config.Peer.PairingID), AttemptID: hex.EncodeToString(attemptID),
		SenderKeyID: hex.EncodeToString(config.Peer.LocalKeyID), RecipientKeyID: hex.EncodeToString(config.Peer.PeerKeyID),
		ExpiresAt: now.Add(30 * time.Second).UnixMilli()}
	attempt, err := newAttempt(config, header, now)
	if err != nil {
		return nil, err
	}
	local, err := attempt.endpoint.Local()
	if err != nil {
		return nil, &setupFailure{ClassNoCandidates, errors.Join(err, attempt.endpoint.Close())}
	}
	description := Description{Type: "offer", Version: Version, Caps: config.caps(), ICEUfrag: local.ICEUfrag, ICEPwd: local.ICEPwd, DTLSFingerprint: local.DTLSFingerprint}
	attempt.setStage(StageOffered)
	if config.Ready != nil {
		config.Ready(attempt)
	}
	if err := attempt.sendDescription(description); err != nil {
		return nil, &setupFailure{ClassSignalingLost, errors.Join(err, attempt.endpoint.Close())}
	}
	attempt.flushCandidates()
	return attempt, nil
}

// Answer starts an attempt as the device from a received DIRECT_OFFER.
func Answer(config Config, offer Frame) (*Attempt, error) {
	now := config.now()
	header := Header{PairingID: offer.PairingID, AttemptID: offer.AttemptID, SenderKeyID: hex.EncodeToString(config.Peer.LocalKeyID),
		RecipientKeyID: hex.EncodeToString(config.Peer.PeerKeyID), ExpiresAt: offer.ExpiresAt}
	if offer.SenderKeyID != header.RecipientKeyID || offer.RecipientKeyID != header.SenderKeyID || offer.PairingID != hex.EncodeToString(config.Peer.PairingID) {
		return nil, ErrProof
	}
	if offer.ExpiresAt <= now.UnixMilli() {
		return nil, &setupFailure{ClassPeerTimeout, fmt.Errorf("direct offer expired: %w", ErrProof)}
	}
	attempt, err := newAttempt(config, header, now)
	if err != nil {
		return nil, err
	}
	description, err := attempt.openDescription(offer, "offer")
	if err != nil {
		attempt.fail(StageOffered, ClassProof)
		return attempt, nil
	}
	if description.Version != Version || !slices.Contains(description.Caps, CapDirect) {
		attempt.fail(StageOffered, ClassVersion)
		return attempt, nil
	}
	local, err := attempt.endpoint.Local()
	if err != nil {
		attempt.fail(StageOffered, ClassNoCandidates)
		return attempt, nil
	}
	answer := Description{Type: "answer", Version: Version, Caps: config.caps(), ICEUfrag: local.ICEUfrag, ICEPwd: local.ICEPwd, DTLSFingerprint: local.DTLSFingerprint}
	if err := attempt.sendDescription(answer); err != nil {
		attempt.fail(StageOffered, ClassSignalingLost)
		return attempt, nil
	}
	attempt.setStage(StageAnswered)
	attempt.remote <- Local{ICEUfrag: description.ICEUfrag, ICEPwd: description.ICEPwd, DTLSFingerprint: description.DTLSFingerprint, MaxMessage: PeerMaxMessage(description.Caps)}
	attempt.flushCandidates()
	return attempt, nil
}

func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func newAttempt(config Config, header Header, now time.Time) (*Attempt, error) {
	pairingID, _ := hex.DecodeString(header.PairingID)
	attemptID, _ := hex.DecodeString(header.AttemptID)
	key, err := SignalKey(config.Relay.ChannelBinding, pairingID, attemptID)
	if err != nil {
		return nil, &setupFailure{ClassProof, err}
	}
	sendDir, openDir := AgentToDevice, DeviceToAgent
	if config.Role == Device {
		sendDir, openDir = DeviceToAgent, AgentToDevice
	}
	attempt := &Attempt{config: config, header: header, key: key, sendDir: sendDir, openDir: openDir, started: now,
		remote: make(chan Local, 1), done: make(chan struct{}), stage: StageEligible, class: ClassNone}
	endpoint, err := NewEndpoint(config.Role, Options{STUN: config.STUN, Loopback: config.Loopback, Receive: config.Receive, Candidate: attempt.localCandidate, ObserveNAT: attempt.observeNAT, AcceptMax: config.acceptMax()})
	if err != nil {
		return nil, &setupFailure{ClassNoCandidates, err}
	}
	attempt.endpoint = endpoint
	return attempt, nil
}

type setupFailure struct {
	class string
	err   error
}

func (e *setupFailure) Error() string { return e.err.Error() }
func (e *setupFailure) Unwrap() error { return e.err }

// SetupClass reports a fixed reason when initial signaling cannot start.
func SetupClass(err error) string {
	var failure *setupFailure
	if errors.As(err, &failure) {
		return failure.class
	}
	return ClassProof
}

// localCandidate queues a candidate until the description has gone out, then
// trickles it; "" is the end of gathering.
func (a *Attempt) localCandidate(raw string) {
	a.mu.Lock()
	if !a.described {
		a.pending = append(a.pending, raw)
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	a.sendCandidate(raw)
}

func (a *Attempt) flushCandidates() {
	a.mu.Lock()
	a.described = true
	pending := a.pending
	a.pending = nil
	a.mu.Unlock()
	for _, raw := range pending {
		a.sendCandidate(raw)
	}
}

func (a *Attempt) sendCandidate(raw string) {
	if raw == "" {
		if counts := a.endpoint.Counts(); counts["host"]+counts["srflx"] == 0 {
			a.fail(StageGathering, ClassNoCandidates)
			return
		}
		a.mu.Lock()
		a.gathered = true
		a.mu.Unlock()
		a.announceNAT()
		return
	}
	body, _ := Canonical(Candidate{Type: "candidate", Candidate: raw})
	_ = a.send(FrameCandidate, body)
}

func (a *Attempt) observeNAT(class string) {
	a.mu.Lock()
	if !a.finished {
		a.localNAT = class
	}
	a.mu.Unlock()
	a.announceNAT()
}

func (a *Attempt) announceNAT() {
	a.mu.Lock()
	if a.finished || !a.gathered || a.natSent || !knownNAT(a.localNAT) {
		a.mu.Unlock()
		return
	}
	a.natSent = true
	nat := a.localNAT
	a.mu.Unlock()
	// Gathering does not wait for a broker write to publish its observation.
	go func() {
		body, _ := Canonical(End{Type: "end", Stage: StageGathering, Class: ClassNone, NAT: nat})
		_ = a.send(FrameEnd, body)
	}()
}

func (a *Attempt) sendDescription(description Description) error {
	a.mu.Lock()
	header := a.header
	header.Seq = a.seq
	a.mu.Unlock()
	if err := Sign(a.config.Peer.Identity, header, a.config.Relay.SessionID, &description); err != nil {
		return err
	}
	body, err := Canonical(description)
	if err != nil {
		return err
	}
	frameType := FrameOffer
	if description.Type == "answer" {
		frameType = FrameAnswer
	}
	return a.send(frameType, body)
}

func (a *Attempt) send(frameType byte, plaintext []byte) error {
	a.mu.Lock()
	header := a.header
	header.Seq = a.seq
	a.seq++
	a.mu.Unlock()
	body, err := Seal(a.key, a.sendDir, header, plaintext)
	if err != nil {
		return err
	}
	return a.config.Send(frameType, Frame{Header: header, Body: body})
}

func (a *Attempt) openDescription(frame Frame, kind string) (Description, error) {
	plain, err := Open(a.key, a.openDir, frame)
	if err != nil {
		return Description{}, err
	}
	var description Description
	if err := json.Unmarshal(plain, &description); err != nil || description.Type != kind {
		return Description{}, ErrProof
	}
	if err := Verify(a.config.Peer.PeerKey, frame.Header, a.config.Relay.SessionID, description); err != nil {
		return Description{}, err
	}
	return description, nil
}

// Handle takes one signaling frame the broker forwarded for this attempt.
func (a *Attempt) Handle(frameType byte, frame Frame) {
	if frame.AttemptID != a.header.AttemptID || frame.PairingID != a.header.PairingID || frame.SenderKeyID != a.header.RecipientKeyID {
		return
	}
	if frame.ExpiresAt != a.header.ExpiresAt {
		a.fail(a.Stage(), ClassProof)
		return
	}
	if frame.ExpiresAt <= a.config.now().UnixMilli() {
		a.fail(a.Stage(), ClassPeerTimeout)
		return
	}
	switch frameType {
	case FrameAnswer:
		if a.config.Role != Agent {
			return
		}
		description, err := a.openDescription(frame, "answer")
		if err != nil {
			a.fail(StageOffered, ClassProof)
			return
		}
		if description.Version != Version || !slices.Contains(description.Caps, CapDirect) {
			a.fail(StageOffered, ClassVersion)
			return
		}
		a.setStage(StageAnswered)
		select {
		case a.remote <- Local{ICEUfrag: description.ICEUfrag, ICEPwd: description.ICEPwd, DTLSFingerprint: description.DTLSFingerprint, MaxMessage: PeerMaxMessage(description.Caps)}:
		default:
		}
	case FrameCandidate:
		plain, err := Open(a.key, a.openDir, frame)
		if err != nil {
			a.fail(a.Stage(), ClassProof)
			return
		}
		var candidate Candidate
		if json.Unmarshal(plain, &candidate) != nil || candidate.Type != "candidate" {
			return
		}
		_ = a.endpoint.AddRemote(candidate.Candidate)
	case FrameEnd:
		plain, err := Open(a.key, a.openDir, frame)
		if err != nil {
			return
		}
		var end End
		if json.Unmarshal(plain, &end) != nil || end.Type != "end" {
			return
		}
		if knownNAT(end.NAT) {
			a.mu.Lock()
			a.peerNAT = end.NAT
			a.mu.Unlock()
		}
		if end.Stage == StageGathering && end.Class == ClassNone {
			return // the peer has no more candidates
		}
		switch end.Class {
		case ClassNoCandidates, ClassUDPBlocked, ClassNATBoth, ClassPeerTimeout, ClassSignalingLost, ClassProof, ClassVersion, ClassRevoked, ClassRouteLost:
		default:
			end.Class = ClassRouteLost
		}
		a.finish(a.Stage(), end.Class, false, Refused{})
	}
}

// Refused is the broker's refusal of this attempt's frame.
func (a *Attempt) Refused(refused Refused) {
	if refused.AttemptID != a.header.AttemptID {
		return
	}
	class := ClassSignalingLost
	switch refused.Reason {
	case "direct_stale":
		if refused.Clock != "not_milliseconds" {
			class = ClassPeerTimeout
		}
	case "peer_absent", "direct_replay", "direct_rate", "direct_size":
	default:
		refused.Reason = ClassUnknown
	}
	a.finish(a.Stage(), class, true, refused)
}

// Lost is the broker connection closing mid-setup.
func (a *Attempt) Lost() { a.fail(a.Stage(), ClassSignalingLost) }

// Wait runs the route to an open channel within the setup budget, counted from
// the offer, and returns the open endpoint; on failure the endpoint is closed,
// DIRECT_END is sent and the Result names the stage and class.
func (a *Attempt) Wait(ctx context.Context) (*Endpoint, Result) {
	deadline := a.started.Add(SetupBudget)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var remote Local
	select {
	case remote = <-a.remote:
	case <-a.done:
		return nil, a.result()
	case <-ctx.Done():
		a.fail(a.Stage(), ClassPeerTimeout)
		return nil, a.result()
	}
	a.setStage(StageChecking)
	if err := a.endpoint.Start(ctx, remote); err != nil {
		select {
		case <-a.done:
			return nil, a.result()
		default:
		}
		stage, class := StageChecking, ClassRouteLost
		if errors.Is(err, ErrFingerprint) {
			class = ClassProof
		} else if len(err.Error()) >= 10 && err.Error()[:10] == "connecting" {
			stage = StageConnect
		}
		if ctx.Err() != nil {
			class = ClassPeerTimeout
		}
		if class != ClassProof && stage == StageChecking && a.endpoint.Counts()["srflx"] == 0 && a.config.STUN != "" {
			class = ClassUDPBlocked
		}
		a.fail(stage, class)
		return nil, a.result()
	}
	a.setStage(StageSession)
	return a.endpoint, a.result()
}

// Ended returns the reason of a finished attempt, including a verified peer end.
func (a *Attempt) Ended() (Result, bool) {
	select {
	case <-a.done:
		return a.result(), true
	default:
		return Result{}, false
	}
}

// Pinned marks the setup complete once the Noise session on the channel is ready.
func (a *Attempt) Pinned() Result {
	a.mu.Lock()
	a.stage, a.finished = StagePinned, true
	a.mu.Unlock()
	return a.result()
}

// Fail ends the attempt at its current stage with a class (for example a Noise
// session that did not complete on the channel).
func (a *Attempt) Fail(class string) Result {
	a.fail(a.Stage(), class)
	return a.result()
}

func (a *Attempt) fail(stage, class string) { a.finish(stage, class, true, Refused{}) }

func (a *Attempt) finish(stage, class string, tell bool, refused Refused) {
	a.mu.Lock()
	if a.finished {
		a.mu.Unlock()
		return
	}
	if a.config.Role == Agent && (stage == StageChecking || stage == StageConnect) &&
		(class == ClassPeerTimeout || class == ClassUDPBlocked) && a.localNAT == NATAddressDependent && a.peerNAT == NATAddressDependent {
		class = ClassNATBoth
	}
	a.finished = true
	a.stage, a.class = stage, class
	a.refusalReason = refused.Reason
	if refused.Reason == "direct_stale" && (refused.Clock == "ahead" || refused.Clock == "behind" || refused.Clock == "agrees") &&
		(refused.ClockSkewS > 20 || refused.ClockSkewS < -20) {
		a.clockSkewS = min(max(refused.ClockSkewS, -86400), 86400)
	}
	nat := a.localNAT
	a.mu.Unlock()
	if tell {
		body, _ := Canonical(End{Type: "end", Stage: stage, Class: class, NAT: nat})
		_ = a.send(FrameEnd, body)
	}
	if a.endpoint != nil {
		_ = a.endpoint.Close()
	}
	close(a.done)
}

func (a *Attempt) setStage(stage string) {
	a.mu.Lock()
	if !a.finished {
		a.stage = stage
	}
	a.mu.Unlock()
}

// Stage is where the attempt is now.
func (a *Attempt) Stage() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stage
}

// ID is the attempt id (hex).
func (a *Attempt) ID() string { return a.header.AttemptID }

func (a *Attempt) result() Result {
	a.mu.Lock()
	defer a.mu.Unlock()
	counts := map[string]int{}
	if a.endpoint != nil {
		counts = a.endpoint.Counts()
	}
	nat := a.localNAT
	if !knownNAT(nat) {
		nat = NATUnknown
	}
	return Result{Stage: a.stage, Class: a.class, NAT: nat, Counts: counts, Took: a.config.now().Sub(a.started),
		RefusalReason: a.refusalReason, ClockSkewS: a.clockSkewS}
}
