package broker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/direct"
)

// Route modes of a transport session (docs/direct-transport-v1.md § 6).
const (
	routeRelay      = iota // every frame through the broker
	routePinning           // the Noise handshake on the direct channel, the rest through the broker
	routePinned            // the session's frames on the direct channel; control through the broker
	routeRecovering        // relay handshake underway; the old ciphertext is held by the sender
)

// frameDirectOpen is never on the wire: the route transport hands it to the
// reader when the direct channel has opened, so the reader runs the new Noise
// session on it in order with everything else it reads.
const frameDirectOpen byte = 0xF1

// sessionChannel is a route that is not the broker: a direct data channel or a LAN
// connection (item 3ct).
type sessionChannel interface {
	Send(frame []byte) error
	WaitBuffered(ctx context.Context, limit uint64) error
	Keepalive() error
	Keepalives() (sent, heard int)
	Silent(now time.Time) time.Duration
	PeerMax() int
	Close() error
}

// routeTransport is one transport session's two paths: the broker connection,
// which always carries heartbeat, revocation, status and signaling, and, once a
// direct route opens, the data channel, which carries the session's frames.
type routeTransport struct {
	broker Transport // the current broker connection; replaced after a loss (item 350)

	mu       sync.Mutex
	mode     int
	endpoint sessionChannel
	pinnedAt time.Time // item 35q: for the route's age on the line that records its end
	inbox    chan []byte
	failed   chan error
	stopped  chan struct{}
	stopOnce sync.Once
	readOnce sync.Once

	brokerFrames chan brokerRead
	brokerBroken bool // protected by mu
	fromRelay    bool // the last frame returned to the single reader
}

func newRouteTransport(broker Transport) Transport {
	route := &routeTransport{broker: broker, inbox: make(chan []byte, 256), failed: make(chan error, 1), stopped: make(chan struct{}), brokerFrames: make(chan brokerRead)}
	_, route.brokerBroken = broker.(*absentBroker)
	if generationalBroker, ok := broker.(generational); ok {
		return &generationalRoute{routeTransport: route, queue: generationalBroker}
	}
	return route
}

// sessionFrame is a frame the end-to-end session owns.
func sessionFrame(kind byte, mode int) bool {
	switch kind {
	case FrameSessionInit, FrameSessionResp, FrameSessionFinish, FrameSessionReady:
		return mode == routePinned || mode == routePinning
	case FrameCiphertext, FrameAck:
		return mode == routePinned
	}
	return false
}

func (r *routeTransport) direct(frame []byte) (sessionChannel, bool) {
	if len(frame) < 2 {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.endpoint != nil && sessionFrame(frame[1], r.mode) {
		return r.endpoint, true
	}
	return nil, false
}

func (r *routeTransport) Send(frame []byte) error {
	if endpoint, ok := r.direct(frame); ok {
		return r.sendDirect(endpoint, frame)
	}
	if r.holdsData(frame) {
		return nil
	}
	return r.currentBroker().Send(frame)
}

func (r *routeTransport) sendDirect(endpoint sessionChannel, frame []byte) error {
	err := endpoint.Send(frame)
	if errors.Is(err, direct.ErrRouteClosed) && (frame[1] == FrameCiphertext || frame[1] == FrameAck) && r.endpointMode() != routePinning {
		// Only the ordered reader can change routes. A missed ACK leaves the
		// original unit retained for recovery, just as a missed ciphertext does.
		return nil
	}
	return err
}

func (r *routeTransport) holdsData(frame []byte) bool {
	return len(frame) > 1 && (frame[1] == FrameCiphertext || frame[1] == FrameAck) && r.endpointMode() == routeRecovering
}

func (r *routeTransport) currentBroker() Transport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.broker
}

// brokerLost is the broker connection failing under a pinned direct route: the
// session holds on the route while the agent dials the broker again (§ 8, item 350).
type brokerLost struct{ err error }

func (e *brokerLost) Error() string {
	return "broker: connection lost under a direct route: " + e.err.Error()
}
func (e *brokerLost) Unwrap() error { return e.err }

// replaceBroker puts a re-authenticated broker connection under the route; its
// frames join the reader from now on.
func (r *routeTransport) replaceBroker(broker Transport) {
	r.mu.Lock()
	old := r.broker
	r.broker = broker
	r.brokerBroken = false
	r.mu.Unlock()
	if old != nil && old != broker {
		_ = old.Close(1000, "replaced")
	}
	go r.readFrom(broker)
}

// WaitBacklog is the broker connection's on the relay. On a pinned route it waits until
// fewer than bytes are buffered in the data channel, so a bulk sender keeps about one
// part queued and a stop or an approval waits behind at most that (§ 11, item 35k); a
// frame that does not wait here (an ACK, a handler's answer) is written at once.
func (r *routeTransport) WaitBacklog(frames, bytes int) error {
	if r.Pinned() {
		r.mu.Lock()
		endpoint := r.endpoint
		r.mu.Unlock()
		if endpoint == nil {
			return nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-r.stopped:
				cancel()
			case <-ctx.Done():
			}
		}()
		// pacing only: a route that closes meanwhile leaves the send to choose its path
		_ = endpoint.WaitBuffered(ctx, uint64(bytes))
		return nil
	}
	if queue, ok := r.currentBroker().(backlogged); ok {
		return queue.WaitBacklog(frames, bytes)
	}
	return nil
}

// fail ends the transport session with err at the reader's next read.
func (r *routeTransport) fail(err error) {
	select {
	case r.failed <- err:
	default:
	}
}

// Receive merges the two paths: a frame from either, in each path's order. One
// reader drains the broker connection for the life of the transport, so no
// broker read is ever cancelled (a cancelled WebSocket read closes the socket).
func (r *routeTransport) Receive(ctx context.Context) ([]byte, error) {
	r.readOnce.Do(func() { go r.readBroker() })
	r.fromRelay = false
	select {
	case frame := <-r.inbox:
		return frame, nil
	case err := <-r.failed:
		return nil, err
	default:
	}
	select {
	case frame := <-r.inbox:
		return frame, nil
	case read := <-r.brokerFrames:
		r.fromRelay = true
		if read.err != nil && r.Pinned() {
			return nil, &brokerLost{err: read.err}
		}
		return read.frame, read.err
	case err := <-r.failed:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type brokerRead struct {
	frame []byte
	err   error
}

func (r *routeTransport) readBroker() { r.readFrom(r.currentBroker()) }

func (r *routeTransport) readFrom(broker Transport) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-r.stopped
		cancel()
	}()
	for {
		frame, err := broker.Receive(ctx)
		if err != nil {
			r.mu.Lock()
			current := r.broker == broker
			if current {
				r.brokerBroken = true
			}
			r.mu.Unlock()
			if !current {
				return // replaced: its end is not this transport's
			}
		}
		select {
		case r.brokerFrames <- brokerRead{frame: frame, err: err}:
		case <-r.stopped:
			return
		}
		if err != nil {
			return
		}
	}
}

// fromDirect is the channel's receive callback.
func (r *routeTransport) fromDirect(frame []byte) {
	if r.endpointMode() == routeRecovering {
		return
	}
	select {
	case r.inbox <- frame:
	case <-r.stopped:
	}
}

// attach puts the opened channel under this transport session: the Noise
// handshake goes on it, and the reader is told to run it.
func (r *routeTransport) attach(endpoint *direct.Endpoint) {
	if r.onLAN() {
		_ = endpoint.Close() // the phone came on the LAN meanwhile
		return
	}
	r.take(endpoint)
}

// attachLAN puts the phone's LAN connection under this transport in place of any other
// route; the reader then runs the session on it.
func (r *routeTransport) attachLAN(channel *lanChannel) {
	r.take(channel)
	channel.start(func(frame []byte) {
		r.mu.Lock()
		current := r.endpoint == sessionChannel(channel)
		r.mu.Unlock()
		if current {
			r.fromDirect(frame)
		}
	})
}

// onLAN reports whether the route is, or is being opened on, a LAN connection.
func (r *routeTransport) onLAN() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, lan := r.endpoint.(*lanChannel)
	return lan
}

// absent reports that no broker connection is under the route.
func (r *routeTransport) absent() bool {
	_, absent := r.currentBroker().(*absentBroker)
	return absent
}

// probe ends a LAN route that does not answer within three seconds: the broker says the
// phone connected again or left, and only the LAN connection knows whether it is here.
func (r *routeTransport) probe() {
	r.mu.Lock()
	channel, _ := r.endpoint.(*lanChannel)
	r.mu.Unlock()
	if channel == nil {
		return
	}
	asked := time.Now()
	_ = channel.Keepalive()
	time.AfterFunc(lanProbeLimit, func() {
		if channel.Silent(time.Now()) >= time.Since(asked) {
			_ = channel.Close() // the keepalive loop reports it
		}
	})
}

func (r *routeTransport) take(endpoint sessionChannel) {
	r.mu.Lock()
	old := r.endpoint
	r.endpoint, r.mode = endpoint, routePinning
	r.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	open := []byte{WireVersion, frameDirectOpen, 0, 0, 0, 0}
	select {
	case r.inbox <- open:
	case <-r.stopped:
	}
	go r.keepalive(endpoint)
}

// pin moves the session's frames to the channel for the rest of this transport session.
func (r *routeTransport) pin() {
	r.mu.Lock()
	r.mode, r.pinnedAt = routePinned, time.Now()
	r.mu.Unlock()
}

func routeClosure(endpoint sessionChannel) string {
	if lan, ok := endpoint.(*lanChannel); ok {
		return lan.closure()
	}
	return ""
}

func routeLossMessage(route string, silent time.Duration, closedBy string) string {
	if closedBy != "" {
		return route + " route lost fell_back=relay closed by=" + closedBy
	}
	return fmt.Sprintf("%s route lost fell_back=relay silent_s=%.3f", route, silent.Seconds())
}

func (r *routeTransport) beginRecovery() (time.Duration, string, bool) {
	r.mu.Lock()
	endpoint := r.endpoint
	if r.brokerBroken || r.mode != routePinned || endpoint == nil {
		r.mu.Unlock()
		return 0, "", false
	}
	r.endpoint, r.mode = nil, routeRecovering
	r.mu.Unlock()
	silent, closedBy := endpoint.Silent(time.Now()), routeClosure(endpoint)
	_ = endpoint.Close()
	for len(r.inbox) != 0 {
		<-r.inbox
	}
	select {
	case <-r.failed:
	default:
	}
	return silent, closedBy, true
}

func (r *routeTransport) finishRecovery() {
	r.mu.Lock()
	r.mode = routeRelay
	r.mu.Unlock()
}

// leave closes a pinned route whose phone has gone or connected again, and returns the
// transport to the broker for the next handshake: the broker connection stays (item
// 35q). It returns the route's age and keepalive counts; ok is false when nothing was
// pinned.
func (r *routeTransport) leave() (age time.Duration, sent, heard int, ok bool) {
	r.mu.Lock()
	endpoint, pinned, at := r.endpoint, r.mode == routePinned, r.pinnedAt
	r.endpoint, r.mode = nil, routeRelay
	r.mu.Unlock()
	if endpoint == nil {
		return 0, 0, 0, false
	}
	sent, heard = endpoint.Keepalives()
	_ = endpoint.Close()
	if !pinned {
		return 0, sent, heard, false
	}
	return time.Since(at), sent, heard, true
}

// detach gives up a channel that did not reach route_pinned; the relay carries on.
func (r *routeTransport) detach() {
	r.mu.Lock()
	endpoint := r.endpoint
	r.endpoint, r.mode = nil, routeRelay
	r.mu.Unlock()
	if endpoint != nil {
		_ = endpoint.Close()
	}
}

// endpointMode is the route's mode now.
func (r *routeTransport) endpointMode() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mode
}

// peerMax is the largest message the other end accepts on the pinned route; zero when
// the route is not pinned (item 35s).
func (r *routeTransport) peerMax() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mode != routePinned || r.endpoint == nil {
		return 0
	}
	return r.endpoint.PeerMax()
}

// Pinned reports whether this transport session's route is direct.
func (r *routeTransport) Pinned() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mode == routePinned
}

// The direct route's keepalive and loss timings (§ 8); tests shorten them.
var routeKeepaliveEvery, routeLossAfter atomic.Int64

// routeBrokerHold is direct.BrokerLostHold; tests shorten it.
var routeBrokerHold atomic.Int64

func init() {
	routeKeepaliveEvery.Store(int64(direct.KeepaliveInterval))
	routeLossAfter.Store(int64(direct.LossAfter))
	routeBrokerHold.Store(int64(direct.BrokerLostHold))
}

// errRouteLost ends a transport session whose direct route went silent (§ 8).
var errRouteLost = errors.New("direct: route lost after 45 seconds silent")

// keepalive sends one empty message on stream 1 every 15 seconds and ends the
// transport session when nothing has arrived for 45 (§ 8).
func (r *routeTransport) keepalive(endpoint sessionChannel) {
	every, lossAfter := time.Duration(routeKeepaliveEvery.Load()), time.Duration(routeLossAfter.Load())
	ticker := time.NewTicker(min(time.Second, every))
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-r.stopped:
			return
		case now := <-ticker.C:
			r.mu.Lock()
			current := r.endpoint
			r.mu.Unlock()
			if current != endpoint {
				return
			}
			if now.Sub(last) >= every {
				_ = endpoint.Keepalive()
				last = now
			}
			if routeClosure(endpoint) != "" || endpoint.Silent(now) >= lossAfter {
				select {
				case r.failed <- errRouteLost:
				default:
				}
				return
			}
		}
	}
}

// Close ends both paths; a direct route's keys go with it.
func (r *routeTransport) Close(code int, reason string) error {
	r.stopOnce.Do(func() { close(r.stopped) })
	r.mu.Lock()
	endpoint := r.endpoint
	r.endpoint, r.mode = nil, routeRelay
	r.mu.Unlock()
	if endpoint != nil {
		_ = endpoint.Close()
	}
	return r.currentBroker().Close(code, reason)
}

// generationalRoute keeps the broker socket's generations for relay frames: a
// frame on the direct channel is written at once and never queued.
type generationalRoute struct {
	*routeTransport
	queue generational // the first broker connection's; currentQueue follows a replacement
}

func (g *generationalRoute) currentQueue() generational {
	if queue, ok := g.currentBroker().(generational); ok {
		return queue
	}
	return g.queue
}

func (g *generationalRoute) Generation() uint64 { return g.currentQueue().Generation() }
func (g *generationalRoute) DropData() [][]byte { return g.currentQueue().DropData() }
func (g *generationalRoute) SendFor(generation uint64, frame []byte) error {
	if endpoint, ok := g.direct(frame); ok {
		return g.sendDirect(endpoint, frame)
	}
	if g.holdsData(frame) {
		return nil
	}
	return g.currentQueue().SendFor(generation, frame)
}

// asRoute finds the route transport under a transport, if direct is enabled.
func asRoute(transport Transport) *routeTransport {
	switch value := transport.(type) {
	case *routeTransport:
		return value
	case *generationalRoute:
		return value.routeTransport
	}
	return nil
}
