package direct

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// Role is which end of the route this is (§ 6): the agent is the ICE
// controlling agent and the DTLS client; the device is the other side.
type Role int

const (
	Agent Role = iota
	Device
)

// The route's timings (§ 4, § 8).
const (
	SetupBudget       = 5 * time.Second
	KeepaliveInterval = 15 * time.Second
	LossAfter         = 3 * KeepaliveInterval
	// BrokerLostHold is how long a healthy direct route is kept while the broker
	// connection is lost and has not re-authenticated (§ 8, § 10).
	BrokerLostHold = 120 * time.Second
	MaxCandidates  = 16
	// MaxMessageSize is the largest message either end sends or accepts on the session
	// channel: the largest frame the wire allows, an 8 MiB CIPHERTEXT payload and its
	// 6-byte header (§ 11, item 35k). SCTP's default of 64 KiB refused every part.
	MaxMessageSize = 8<<20 + 6
	// SCTP's receive buffer is twice the accepted message: it must hold a whole message
	// or a message over it never completes. It is a bound, not an allocation.
	sessionLabel   = "agentb-v1"
	keepaliveLabel = "agentb-keepalive"
)

// Local is what an end tells the other in its offer or answer.
type Local struct {
	ICEUfrag, ICEPwd, DTLSFingerprint string
	// MaxMessage is the largest session-channel message the end accepts, as its caps
	// state it (item 35s); zero is UnstatedMaxMessage.
	MaxMessage int
}

// Endpoint is one end of a direct route: an ICE gatherer and transport, DTLS,
// SCTP, the session channel on stream 0 and the keepalive channel on stream 1.
type Endpoint struct {
	role       Role
	gatherer   *webrtc.ICEGatherer
	ice        *webrtc.ICETransport
	dtls       *webrtc.DTLSTransport
	sctp       *webrtc.SCTPTransport
	api        *webrtc.API
	candidates func(string)
	cancelNAT  context.CancelFunc

	mu          sync.Mutex
	here, there observations
	gathered    int
	counts      map[string]int
	session     *webrtc.DataChannel
	keepalive   *webrtc.DataChannel
	lastHeard   time.Time
	receive     func([]byte)
	closed      bool
	open        chan struct{}
	// drained is signalled when the session channel's buffered bytes fall low
	drained chan struct{}
	// peerMax is the largest message the other end accepts; nothing larger is sent (item 35s)
	peerMax int
	// keepalives sent and heard on stream 1, for the pairing log's end-of-route line (item 35q)
	keepalivesSent, keepalivesHeard int
	accept                          int
}

// Options configure an endpoint. STUN is the broker host's STUN address
// ("host:3478"); empty gathers host candidates only (loopback tests).
type Options struct {
	STUN string
	// Candidate is called with each local candidate as an RFC 8839 attribute
	// value without "a=", and with "" when gathering has ended.
	Candidate func(string)
	// ObserveNAT receives a known two-destination class when the probe completes.
	ObserveNAT func(string)
	// Receive is called with each session-channel message, in order.
	Receive func([]byte)
	// Loopback admits loopback addresses as host candidates (tests only).
	Loopback bool
	// AcceptMax is the largest message this end accepts; zero is MaxMessageSize.
	AcceptMax int
}

// NewEndpoint starts gathering for one attempt.
func NewEndpoint(role Role, options Options) (*Endpoint, error) {
	setting := webrtc.SettingEngine{}
	// addresses are offered as they are; no mDNS names, which the other end
	// could not resolve and which would also announce this host on the LAN
	setting.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	setting.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	accept := options.AcceptMax
	if accept <= 0 {
		accept = MaxMessageSize
	}
	setting.SetSCTPMaxMessageSize(uint32(accept))
	setting.SetSCTPMaxReceiveBufferSize(uint32(2 * accept))
	if options.Loopback {
		// tests bind loopback only: no LAN socket, so no firewall question
		setting.SetIncludeLoopbackCandidate(true)
		setting.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	}
	api := webrtc.NewAPI(webrtc.WithSettingEngine(setting))
	gather := webrtc.ICEGatherOptions{}
	if options.STUN != "" {
		gather.ICEServers = []webrtc.ICEServer{{URLs: []string{"stun:" + options.STUN}}}
	}
	gatherer, err := api.NewICEGatherer(gather)
	if err != nil {
		return nil, err
	}
	transport := api.NewICETransport(gatherer)
	dtls, err := api.NewDTLSTransport(transport, nil)
	if err != nil {
		return nil, err
	}
	end := &Endpoint{role: role, api: api, gatherer: gatherer, ice: transport, dtls: dtls, sctp: api.NewSCTPTransport(dtls),
		candidates: options.Candidate, receive: options.Receive, accept: accept, counts: map[string]int{}, open: make(chan struct{}), drained: make(chan struct{}, 1)}
	gatherer.OnLocalCandidate(func(candidate *webrtc.ICECandidate) {
		end.localCandidate(candidate)
	})
	if options.STUN != "" && options.ObserveNAT != nil {
		probeContext, stopProbe := context.WithCancel(context.Background())
		end.cancelNAT = stopProbe
		go func() {
			defer stopProbe()
			if class := probeNAT(probeContext, options.STUN); knownNAT(class) {
				options.ObserveNAT(class)
			}
		}()
	}
	if err := gatherer.Gather(); err != nil {
		if end.cancelNAT != nil {
			end.cancelNAT()
		}
		return nil, err
	}
	return end, nil
}

func (e *Endpoint) localCandidate(candidate *webrtc.ICECandidate) {
	if e.candidates == nil {
		return
	}
	if candidate == nil {
		e.candidates("")
		return
	}
	e.mu.Lock()
	if e.gathered >= MaxCandidates || candidate.Typ == webrtc.ICECandidateTypeRelay {
		e.mu.Unlock()
		return
	}
	e.gathered++
	e.here.add(candidate)
	e.counts[candidate.Typ.String()]++
	e.mu.Unlock()
	e.candidates(candidate.ToJSON().Candidate)
}

// Counts are the local candidates by type (host, srflx), for telemetry.
func (e *Endpoint) Counts() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]int, len(e.counts))
	for kind, count := range e.counts {
		out[kind] = count
	}
	return out
}

// Local is this end's ICE credentials and DTLS fingerprint for its offer or answer.
func (e *Endpoint) Local() (Local, error) {
	parameters, err := e.gatherer.GetLocalParameters()
	if err != nil {
		return Local{}, err
	}
	dtls, err := e.dtls.GetLocalParameters()
	if err != nil {
		return Local{}, err
	}
	for _, print := range dtls.Fingerprints {
		if print.Algorithm == "sha-256" {
			return Local{ICEUfrag: parameters.UsernameFragment, ICEPwd: parameters.Password, DTLSFingerprint: "sha-256 " + strings.ToUpper(print.Value), MaxMessage: e.accept}, nil
		}
	}
	return Local{}, errors.New("direct: no sha-256 certificate fingerprint")
}

// AddRemote adds one trickled remote candidate.
func (e *Endpoint) AddRemote(raw string) error {
	parsed, err := ice.UnmarshalCandidate(strings.TrimPrefix(raw, "a="))
	if err != nil {
		return err
	}
	if parsed.Type() == ice.CandidateTypeRelay {
		return errors.New("direct: relay candidates are not used")
	}
	protocol, err := webrtc.NewICEProtocol(parsed.NetworkType().NetworkShort())
	if err != nil {
		return err
	}
	kind, err := webrtc.NewICECandidateType(parsed.Type().String())
	if err != nil {
		return err
	}
	candidate := webrtc.ICECandidate{Foundation: parsed.Foundation(), Priority: parsed.Priority(), Address: parsed.Address(), Protocol: protocol,
		Port: uint16(parsed.Port()), Typ: kind, Component: parsed.Component()}
	if related := parsed.RelatedAddress(); related != nil {
		candidate.RelatedAddress, candidate.RelatedPort = related.Address, uint16(related.Port)
	}
	if err := e.ice.AddRemoteCandidate(&candidate); err != nil {
		return err
	}
	e.mu.Lock()
	e.there.add(&candidate)
	e.mu.Unlock()
	return nil
}

// ErrFingerprint is a remote description whose fingerprint is malformed.
var ErrFingerprint = errors.New("direct: the remote fingerprint is not sha-256")

// Start runs ICE, DTLS (aborting on a peer certificate other than the signed
// fingerprint) and SCTP, and opens the session and keepalive channels. It
// returns when the session channel is open or ctx ends.
func (e *Endpoint) Start(ctx context.Context, remote Local) error {
	algorithm, value, ok := strings.Cut(remote.DTLSFingerprint, " ")
	if !ok || algorithm != "sha-256" || value == "" {
		return ErrFingerprint
	}
	iceRole, remoteDTLS := webrtc.ICERoleControlled, webrtc.DTLSRoleClient
	if e.role == Agent {
		iceRole, remoteDTLS = webrtc.ICERoleControlling, webrtc.DTLSRoleServer
	}
	if err := e.ice.StartContext(ctx, e.gatherer, webrtc.ICEParameters{UsernameFragment: remote.ICEUfrag, Password: remote.ICEPwd}, &iceRole); err != nil {
		return fmt.Errorf("checking: %w", err)
	}
	if err := e.dtls.StartContext(ctx, webrtc.DTLSParameters{Role: remoteDTLS, Fingerprints: []webrtc.DTLSFingerprint{{Algorithm: "sha-256", Value: strings.ToLower(value)}}}); err != nil {
		return fmt.Errorf("connecting: %w", err)
	}
	// the other end's stated limit is SCTP's sending limit: a larger message is refused
	// here, never put on the wire where it would close the peer's association (item 35s)
	peerMax := remote.MaxMessage
	if peerMax <= 0 {
		peerMax = UnstatedMaxMessage
	}
	e.mu.Lock()
	e.peerMax = peerMax
	e.mu.Unlock()
	if err := e.sctp.StartContext(ctx, webrtc.SCTPCapabilities{MaxMessageSize: uint32(peerMax)}); err != nil {
		return fmt.Errorf("connecting: %w", err)
	}
	zero, one := uint16(0), uint16(1)
	session, err := e.api.NewDataChannel(e.sctp, &webrtc.DataChannelParameters{Label: sessionLabel, ID: &zero, Ordered: true, Negotiated: true})
	if err != nil {
		return fmt.Errorf("connecting: %w", err)
	}
	keepalive, err := e.api.NewDataChannel(e.sctp, &webrtc.DataChannelParameters{Label: keepaliveLabel, ID: &one, Ordered: true, Negotiated: true})
	if err != nil {
		return fmt.Errorf("connecting: %w", err)
	}
	heard := func() {
		e.mu.Lock()
		e.lastHeard = time.Now()
		e.mu.Unlock()
	}
	session.OnMessage(func(message webrtc.DataChannelMessage) {
		heard()
		if e.receive != nil {
			e.receive(message.Data)
		}
	})
	keepalive.OnMessage(func(webrtc.DataChannelMessage) {
		heard()
		e.mu.Lock()
		e.keepalivesHeard++
		e.mu.Unlock()
	})
	session.OnBufferedAmountLow(func() {
		select {
		case e.drained <- struct{}{}:
		default:
		}
	})
	session.OnOpen(func() {
		heard()
		e.mu.Lock()
		select {
		case <-e.open:
		default:
			close(e.open)
		}
		e.mu.Unlock()
	})
	e.mu.Lock()
	e.session, e.keepalive = session, keepalive
	e.mu.Unlock()
	select {
	case <-e.open:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("connecting: %w", ctx.Err())
	}
}

// PeerMax is the largest message the other end accepts (item 35s); zero before Start.
func (e *Endpoint) PeerMax() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.peerMax
}

// ErrRouteClosed means the data channel is unavailable.
var ErrRouteClosed = errors.New("direct: the route is closed")

// Send writes one message on the session channel (stream 0).
func (e *Endpoint) Send(data []byte) error {
	e.mu.Lock()
	session, closed := e.session, e.closed
	e.mu.Unlock()
	if closed || session == nil {
		return ErrRouteClosed
	}
	err := session.Send(data)
	if err != nil && (errors.Is(err, webrtc.ErrDataChannelNotOpen) || session.ReadyState() != webrtc.DataChannelStateOpen) {
		return ErrRouteClosed
	}
	return err
}

// WaitBuffered returns once fewer than limit bytes wait in the session channel to be
// sent, so a bulk sender keeps about one part queued and a stop sent meanwhile goes out
// behind at most that (§ 11). It returns an error when the route closes or ctx ends.
func (e *Endpoint) WaitBuffered(ctx context.Context, limit uint64) error {
	for {
		e.mu.Lock()
		session, closed := e.session, e.closed
		e.mu.Unlock()
		if closed || session == nil {
			return errors.New("direct: the route is closed")
		}
		if session.BufferedAmount() < limit {
			return nil
		}
		session.SetBufferedAmountLowThreshold(limit)
		if session.BufferedAmount() < limit {
			return nil
		}
		// the signal is the fast path; the short tick covers a signal raced away
		select {
		case <-e.drained:
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Keepalive sends one empty message on stream 1 (§ 8).
func (e *Endpoint) Keepalive() error {
	e.mu.Lock()
	keepalive, closed := e.keepalive, e.closed
	e.mu.Unlock()
	if closed || keepalive == nil {
		return errors.New("direct: the route is closed")
	}
	if err := keepalive.Send([]byte{}); err != nil {
		return err
	}
	e.mu.Lock()
	e.keepalivesSent++
	e.mu.Unlock()
	return nil
}

// Keepalives are the keepalives this end sent and heard on the route (item 35q).
func (e *Endpoint) Keepalives() (sent, heard int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.keepalivesSent, e.keepalivesHeard
}

// Silent is how long nothing has arrived on the route.
func (e *Endpoint) Silent(now time.Time) time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lastHeard.IsZero() {
		return 0
	}
	return now.Sub(e.lastHeard)
}

// Close ends the route and releases its sockets and keys.
func (e *Endpoint) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	session, keepalive := e.session, e.keepalive
	e.mu.Unlock()
	if e.cancelNAT != nil {
		e.cancelNAT()
	}
	var errs []error
	for _, channel := range []*webrtc.DataChannel{session, keepalive} {
		if channel != nil {
			errs = append(errs, channel.Close())
		}
	}
	errs = append(errs, e.sctp.Stop(), e.dtls.Stop(), e.ice.Stop(), e.gatherer.Close())
	return errors.Join(errs...)
}
