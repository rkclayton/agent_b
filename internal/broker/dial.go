package broker

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	fhttp "github.com/Noooste/fhttp"
	"github.com/Noooste/websocket"
)

// the live transport. One outbound WebSocket to the broker's
// /v1/connect, and nothing listens on this machine for it.
//
// The WebSocket implementation exposes peer close codes. TLS still uses the
// standard Go dialer and certificate verification.

// Dial builds a Dialer for a broker address. An empty address is not an error here: it
// is the caller's business to not dial at all, which is what means by
// empty meaning off.
func Dial(address string) Dialer {
	return func(ctx context.Context) (Transport, error) {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		endpoint, err := connectURL(address)
		if err != nil {
			return nil, err
		}
		tlsDialer := &tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
		var stopUpgrade func() bool
		interruptible := func(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
			return func(ctx context.Context, network, address string) (net.Conn, error) {
				connection, err := dial(ctx, network, address)
				if err == nil {
					// The WebSocket dialer applies a deadline to the HTTP upgrade,
					// but cancellation alone does not interrupt that read.
					stopUpgrade = context.AfterFunc(ctx, func() {
						if err := connection.SetDeadline(time.Now()); err != nil && !errors.Is(err, net.ErrClosed) {
							_ = connection.Close()
						}
					})
				}
				return connection, err
			}
		}
		dialer := websocket.Dialer{NetDialContext: interruptible((&net.Dialer{}).DialContext), NetDialTLSContext: interruptible(tlsDialer.DialContext)}
		header := fhttp.Header{"User-Agent": {"Agent_b"}, "Origin": {"https://" + hostOf(endpoint)}}
		connection, response, err := dialer.DialContext(ctx, endpoint, header, nil)
		if stopUpgrade != nil {
			stopUpgrade()
		}
		if response != nil && response.Body != nil {
			if closeErr := response.Body.Close(); closeErr != nil && err != nil {
				err = errors.Join(err, closeErr)
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			if connection != nil {
				err = errors.Join(err, connection.Close())
			}
			return nil, fmt.Errorf("broker dial: %w", errors.Join(ctxErr, err))
		}
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("broker dial timeout: %w", err)
			}
			if isTLSFailure(err) {
				return nil, &handshakeFailure{step: "tls", err: fmt.Errorf("broker dial: %w", err)}
			}
			return nil, fmt.Errorf("broker dial: %w", err)
		}
		return newSocketTransport(connection), nil
	}
}

func isTLSFailure(err error) bool {
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	var header tls.RecordHeaderError
	if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostname) || errors.As(err, &header) {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "tls:") || strings.Contains(text, "x509:")
}

// connectURL turns whatever the operator typed into the endpoint the document names.
// A bare host becomes wss://host/v1/connect; an address that already names a path is
// left as it is, because he may be pointing at something else on purpose.
func connectURL(address string) (string, error) {
	trimmed := strings.TrimSpace(address)
	if trimmed == "" {
		return "", errors.New("broker: no address")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "wss://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("broker: %q is not an address: %w", address, err)
	}
	switch parsed.Scheme {
	case "wss", "ws":
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	default:
		return "", fmt.Errorf("broker: %q is not a WebSocket address", address)
	}
	if strings.Trim(parsed.Path, "/") == "" {
		parsed.Path = "/v1/connect"
	}
	return parsed.String(), nil
}

func hostOf(endpoint string) string {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	return parsed.Host
}

// SendFrameRate is the most frames a connection writes in a second: one step below the
// broker's limit of 240 frames per connection per second, past which it stops reading the
// connection until the second turns (item 2wo).
const SendFrameRate = 200

// controlRunMax is how many ACK and PONG frames the writer sends in a row while a data
// frame waits; then the data frame goes (item 350).
const controlRunMax = 4

// SendByteRate is the most data a connection writes in a second, a quarter of the broker's
// 16 MiB, which it refuses fatally: bursts after a stall stay under it (item 309).
const SendByteRate = 4 << 20

// The frames waiting for the writer are bounded by count and, for data, by bytes, the
// same bounds the agent's retained deliveries have; past them Send waits.
const maxQueuedFrames, maxQueuedBytes = maxPendingDeliveries, maxPendingBytes

// socketTransport has ONE WRITER, paced to SendFrameRate, so whoever reads the link never
// waits on a write. ACK and PONG go ahead of everything else, so an ACK never waits behind
// data; every other frame keeps its order.
type socketTransport struct {
	connection    *websocket.Conn
	control, data chan []byte
	done, drained chan struct{}
	once          sync.Once
	mu            sync.Mutex
	err           error
	queuedBytes   int
	lastWrite     time.Time
	silence       func(time.Duration)
	generation    uint64 // advanced by DropData
	readOnce      sync.Once
	reads         chan brokerRead
	written       *sync.Cond // on mu: a data frame was written or dropped, or the link ended
}

var errDroppedSession = errors.New("broker: the frame's session was dropped")

func (t *socketTransport) Generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

// DropData discards the data frames not yet written and advances the generation, so a frame
// sealed for the session that ended is never queued after it.
func (t *socketTransport) DropData() (dropped [][]byte) {
	t.mu.Lock()
	t.generation++
	for drained := false; !drained; {
		select {
		case frame := <-t.data:
			t.queuedBytes -= len(frame)
			dropped = append(dropped, frame)
		default:
			drained = true
		}
	}
	if t.written != nil {
		t.written.Broadcast()
	}
	t.mu.Unlock()
	select {
	case t.drained <- struct{}{}:
	default:
	}
	return dropped
}

func (t *socketTransport) Send(frame []byte) error { return t.send(frame, false, 0) }

// WaitBacklog returns once fewer than frames data frames and bytes bytes wait for the
// writer, or the link has ended. A bulk sender calls it before it seals its next unit,
// so a response sealed after it waits behind at most that much (item 350).
func (t *socketTransport) WaitBacklog(frames, bytes int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.written != nil && t.err == nil && (len(t.data) >= frames || t.queuedBytes >= bytes) {
		t.written.Wait()
	}
	return t.err
}

func (t *socketTransport) SendFor(generation uint64, frame []byte) error {
	return t.send(frame, true, generation)
}

func newSocketTransport(connection *websocket.Conn) *socketTransport {
	connection.SetReadLimit(32 << 20)
	t := &socketTransport{connection: connection, control: make(chan []byte, maxQueuedFrames), data: make(chan []byte, maxQueuedFrames), done: make(chan struct{}), drained: make(chan struct{}, 1)}
	t.written = sync.NewCond(&t.mu)
	go t.write()
	return t
}

func (t *socketTransport) send(frame []byte, checked bool, generation uint64) error {
	if len(frame) > 1 && (frame[1] == FrameAck || frame[1] == FramePong) {
		select {
		case t.control <- frame:
			return nil
		case <-t.done:
			return t.failure()
		}
	}
	// Data is queued under mu, so DropData never misses a frame of the session it drops.
	for {
		t.mu.Lock()
		if checked && generation != t.generation {
			t.mu.Unlock()
			return errDroppedSession
		}
		if len(t.data) < cap(t.data) && (t.queuedBytes == 0 || t.queuedBytes+len(frame) <= maxQueuedBytes) {
			t.queuedBytes += len(frame)
			t.data <- frame
			t.mu.Unlock()
			return nil
		}
		t.mu.Unlock()
		select {
		case <-t.drained:
		case <-t.done:
			return t.failure()
		}
	}
}

func (t *socketTransport) failure() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func (t *socketTransport) write() {
	pace := time.NewTicker(time.Second / SendFrameRate)
	defer pace.Stop()
	var window time.Time
	spent, controlRun := 0, 0
	for {
		var frame []byte
		data := false
		// ACK and PONG go first, but never more than controlRunMax in a row while data
		// waits: a link ACKing a transfer at the full pace would otherwise never send a
		// request of its own until the transfer ended (item 350).
		if controlRun >= controlRunMax {
			select {
			case frame = <-t.data:
				data = true
			default:
			}
		}
		if frame == nil {
			select {
			case frame = <-t.control:
			default:
				select {
				case frame = <-t.control:
				case frame = <-t.data:
					data = true
				case <-t.done:
					return
				}
			}
		}
		if data {
			controlRun = 0
		} else {
			controlRun++
		}
		if data {
			if time.Since(window) >= time.Second {
				window, spent = time.Now(), 0
			}
			// Past the byte budget, data waits for the next second; ACK and PONG do not.
			for spent > 0 && spent+len(frame) > SendByteRate {
				select {
				case control := <-t.control:
					if err := t.writeFrame(control); err != nil {
						t.end(err)
						return
					}
				case <-time.After(time.Until(window.Add(time.Second))):
					window, spent = time.Now(), 0
				case <-t.done:
					return
				}
			}
			spent += len(frame)
		}
		if err := t.writeFrame(frame); err != nil {
			t.end(err)
			return
		}
		if data {
			t.mu.Lock()
			t.queuedBytes -= len(frame)
			t.written.Broadcast()
			t.mu.Unlock()
			select {
			case t.drained <- struct{}{}:
			default:
			}
		}
		select {
		case <-pace.C:
		case <-t.done:
			return
		}
	}
}

func (t *socketTransport) writeFrame(frame []byte) error {
	if err := brokerSocketError(t.connection.WriteMessage(websocket.BinaryMessage, frame)); err != nil {
		return err
	}
	t.mu.Lock()
	observe, gap := t.silence, time.Duration(0)
	if observe != nil {
		now := time.Now()
		gap, t.lastWrite = now.Sub(t.lastWrite), now
	}
	t.mu.Unlock()
	if gap >= time.Second {
		observe(gap)
	}
	return nil
}

func (t *socketTransport) end(err error) {
	t.once.Do(func() {
		t.mu.Lock()
		t.err = err
		observe, gap := t.silence, time.Since(t.lastWrite)
		t.silence = nil
		close(t.done)
		if t.written != nil {
			t.written.Broadcast()
		}
		t.mu.Unlock()
		_ = t.connection.Close()
		if observe != nil {
			observe(gap)
		}
	})
}

// Receive returns the next frame. One reader drains the connection for its life, so a
// caller's context that ends — a handshake's bound — returns from the wait and leaves
// the connection open: a cancelled WebSocket read would close the socket (item 350).
func (t *socketTransport) Receive(ctx context.Context) ([]byte, error) {
	t.readOnce.Do(func() {
		t.reads = make(chan brokerRead)
		go t.read()
	})
	select {
	case read := <-t.reads:
		return read.frame, read.err
	case <-t.done:
		// item 35k: the link ended here (Close, a failed write). The reader may already
		// have gone without handing over its error — read() selects on done as well — so
		// waiting on reads alone left the caller blocked and a lost link unnoticed.
		t.mu.Lock()
		err := t.err
		t.mu.Unlock()
		if err == nil {
			err = errors.New("broker: connection closed")
		}
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// socketReadLimit is how long the connection may be silent; the broker pings well inside it.
const socketReadLimit = 90 * time.Second

func (t *socketTransport) read() {
	for {
		deadlineErr := t.connection.SetReadDeadline(time.Now().Add(socketReadLimit))
		var frame []byte
		err := deadlineErr
		if err == nil {
			var kind int
			kind, frame, err = t.connection.ReadMessage()
			if err == nil && kind != websocket.BinaryMessage {
				err = errors.New("broker: expected a binary WebSocket message")
			}
		}
		err = brokerSocketError(err)
		if err != nil {
			frame = nil
		}
		select {
		case t.reads <- brokerRead{frame: frame, err: err}:
		case <-t.done:
			return
		}
		if err != nil {
			return
		}
	}
}

func brokerSocketError(err error) error {
	var closed *websocket.CloseError
	if errors.As(err, &closed) && closed.Code == CloseConnectionReplaced {
		return &Problem{Code: "connection_replaced", Detail: "a newer connection for this key", Fatal: true}
	}
	return err
}

func (t *socketTransport) Close(int, string) error {
	t.end(errors.New("broker: connection closed"))
	return nil
}
