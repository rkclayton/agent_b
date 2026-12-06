package broker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/direct"
)

// Route modes of a transport session (docs/direct-transport-v1.md § 6).
const (
	routeRelay   = iota // every frame through the broker
	routePinning        // the Noise handshake on the direct channel, the rest through the broker
	routePinned         // the session's frames on the direct channel; control through the broker
)

// frameDirectOpen is never on the wire: the route transport hands it to the
// reader when the direct channel has opened, so the reader runs the new Noise
// session on it in order with everything else it reads.
const frameDirectOpen byte = 0xF1

// routeTransport is one transport session's two paths: the broker connection,
// which always carries heartbeat, revocation, status and signaling, and, once a
// direct route opens, the data channel, which carries the session's frames.
type routeTransport struct {
	broker Transport

	mu       sync.Mutex
	mode     int
	endpoint *direct.Endpoint
	inbox    chan []byte
	failed   chan error
	stopped  chan struct{}
	stopOnce sync.Once
	readOnce sync.Once

	brokerFrames chan brokerRead
}

func newRouteTransport(broker Transport) Transport {
	route := &routeTransport{broker: broker, inbox: make(chan []byte, 256), failed: make(chan error, 1), stopped: make(chan struct{}), brokerFrames: make(chan brokerRead)}
	if generationalBroker, ok := broker.(generational); ok {
		return &generationalRoute{routeTransport: route, queue: generationalBroker}
	}
	return route
}

// sessionFrame is a frame the end-to-end session owns.
func sessionFrame(kind byte, mode int) bool {
	switch kind {
	case FrameSessionInit, FrameSessionResp, FrameSessionFinish, FrameSessionReady:
		return mode != routeRelay
	case FrameCiphertext, FrameAck:
		return mode == routePinned
	}
	return false
}

func (r *routeTransport) direct(frame []byte) (*direct.Endpoint, bool) {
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
		return endpoint.Send(frame)
	}
	return r.broker.Send(frame)
}

// Receive merges the two paths: a frame from either, in each path's order. One
// reader drains the broker connection for the life of the transport, so no
// broker read is ever cancelled (a cancelled WebSocket read closes the socket).
func (r *routeTransport) Receive(ctx context.Context) ([]byte, error) {
	r.readOnce.Do(func() { go r.readBroker() })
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

func (r *routeTransport) readBroker() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-r.stopped
		cancel()
	}()
	for {
		frame, err := r.broker.Receive(ctx)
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
	select {
	case r.inbox <- frame:
	case <-r.stopped:
	}
}

// attach puts the opened channel under this transport session: the Noise
// handshake goes on it, and the reader is told to run it.
func (r *routeTransport) attach(endpoint *direct.Endpoint) {
	r.mu.Lock()
	r.endpoint, r.mode = endpoint, routePinning
	r.mu.Unlock()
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
	r.mode = routePinned
	r.mu.Unlock()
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

// Pinned reports whether this transport session's route is direct.
func (r *routeTransport) Pinned() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mode == routePinned
}

// The direct route's keepalive and loss timings (§ 8); tests shorten them.
var routeKeepaliveEvery, routeLossAfter atomic.Int64

func init() {
	routeKeepaliveEvery.Store(int64(direct.KeepaliveInterval))
	routeLossAfter.Store(int64(direct.LossAfter))
}

// errRouteLost ends a transport session whose direct route went silent (§ 8).
var errRouteLost = errors.New("direct: route lost after 45 seconds silent")

// keepalive sends one empty message on stream 1 every 15 seconds and ends the
// transport session when nothing has arrived for 45 (§ 8).
func (r *routeTransport) keepalive(endpoint *direct.Endpoint) {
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
			if endpoint.Silent(now) >= lossAfter {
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
	return r.broker.Close(code, reason)
}

// generationalRoute keeps the broker socket's generations for relay frames: a
// frame on the direct channel is written at once and never queued.
type generationalRoute struct {
	*routeTransport
	queue generational
}

func (g *generationalRoute) Generation() uint64 { return g.queue.Generation() }
func (g *generationalRoute) DropData() [][]byte { return g.queue.DropData() }
func (g *generationalRoute) SendFor(generation uint64, frame []byte) error {
	if endpoint, ok := g.direct(frame); ok {
		return endpoint.Send(frame)
	}
	return g.queue.SendFor(generation, frame)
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
