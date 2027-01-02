package broker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/direct"
	"harness/internal/failure"
)

// DefaultURL is THE broker address, and this is the one place it is written.
// the operator asked "cant you just have the broker url hard coded in the app? we dont
// need to manipulate it or even expose it" once the broker went public, because a fresh
// install could not pair a phone until someone found and typed an address. A broker.url
// in the configuration file still wins — for tests and for anyone running their own —
// but nothing in the page shows or edits it.
const DefaultURL = "wss://broker.agentb.app/v1/connect"

// DIAL OUT AND HOLD.
//
// Nothing listens. This client dials the broker, authenticates as the agent endpoint,
// establishes one peer session with the paired device and holds it, reconnecting with
// backoff as a NEW session when the socket drops. The delivery layer is the document's:
// ACK, RESEND after a reconnect, resync after a broker restart, and close 4001 meaning
// a newer connection for this key won.
//
// THE TRANSPORT IS AN INTERFACE so the scenarios can be driven by a scripted broker in
// tests. The live one is a WebSocket; nothing else in this file knows that.

// Transport is one connection to the broker.
type Transport interface {
	Send(frame []byte) error
	Receive(ctx context.Context) ([]byte, error)
	Close(code int, reason string) error
}

// backlogged is a transport whose unsent data a bulk sender can wait on (item 350).
type backlogged interface {
	WaitBacklog(frames, bytes int) error
}

// bulkAheadFrames and bulkAheadBytes bound how much stream data is sealed and waiting for
// the relay's paced writer: at SendFrameRate that is 80 ms, so a command's response,
// sealed after it, is not held behind a transfer (item 350; rel-1.62.372 measured 1.95 s).
const bulkAheadFrames, bulkAheadBytes = 16, 256 << 10

// Dialer opens one. A live dialer speaks WebSocket to wss://<broker>/v1/connect.
type Dialer func(ctx context.Context) (Transport, error)

// generational is a transport that discards the unsent data frames of a dropped session, so
// none reaches the broker after it replaced that session (item 309).
type generational interface {
	Generation() uint64
	DropData() [][]byte // the frames it discarded
	SendFor(generation uint64, frame []byte) error
}

// Pairing is what a completed pairing leaves behind: the ids and the peer's public
// keys. It is what the client needs to establish a session, and it is stored by the
// caller, never by this package.
type Pairing struct {
	LANAdvice       string `json:"-"`
	AccountLinked   bool
	PairingID       []byte
	DeviceKeyID     []byte
	DeviceSigning   []byte
	DeviceAgreement []byte
}

// Delivery is one application message in flight, retained by the sender until it is
// acknowledged so a RESEND can encrypt the same id again under a fresh session.
type Delivery struct {
	liveOnly     bool
	acknowledged func()
	MessageID    []byte
	Plaintext    []byte
	Counter      uint64
	Epoch        uint32
	Queued       bool
	wire         []byte
	session      *Session // the one it was last sealed under
	hold         bool     // item 352: sent by DeliverWhenDirect; back to the held list if the route falls to the relay
	reply        bool
}

type handledRequest struct {
	answer []byte
	sentIn string
}

type deliverySend struct {
	liveOnly     bool
	acknowledged func()
	hold         bool
	reply        bool
	replay       *Delivery
	session      *Session
}

// Status is what Settings shows.
type Status struct {
	State         string `json:"state"`
	BrokerBuild   string `json:"broker_build,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	EndedReason   string `json:"ended_reason,omitempty"`
	NextAttemptAt string `json:"next_attempt_at,omitempty"`
	LastMessageAt string `json:"last_message_at,omitempty"`
	Reconnects    int    `json:"reconnects"`
	PairedDevice  string `json:"paired_device,omitempty"`
	LogPath       string `json:"log_path,omitempty"`
	// Route is the linked phone's route while it is connected, "lan", "direct" or "relay", from
	// the route this PC pinned (docs/direct-transport-v1.md § 7.1; item 352). Empty while
	// the route is being selected or no phone is connected.
	Route string `json:"route,omitempty"`
	// Settling is true while a connected phone's route is still being selected: the LAN and
	// a direct route are tried while the relay carries the hello, and no route is named.
	Settling bool `json:"route_settling,omitempty"`
}

// Client holds the one session.
type Client struct {
	identity Identity
	pairing  Pairing
	dial     Dialer
	handle   func(messageID []byte, plaintext []byte) []byte
	now      func() time.Time
	wait     func(time.Duration) <-chan time.Time // the reconnect backoff's timer

	mu               sync.Mutex
	status           Status
	clockNotice      string
	clockReported    bool
	authConnectionID string
	session          *Session
	generation       uint64   // the transport generation this session's frames are queued under
	dropped          []string // retained deliveries whose frames DropData discarded, oldest first
	transport        Transport
	sendCount        uint64
	epoch            uint32
	pending          map[string]*Delivery
	pendingOrder     []string
	pendingBytes     int
	room             *sync.Cond // signalled when pending shrinks or the session changes
	heldPeer         *peerPayload
	// item 35q: a broker handshake waiting for SESSION_RESPONSE may be replaced at once by
	// a PEER connected=true (the phone connected again), once it has waited peerRestartAge
	peerRestarts  bool
	responseWait  bool
	handshakeSent time.Time
	rateRefusals  int
	rateBefore    uint64
	rateTries     int       // resends of this refusal episode (item 34z)
	rateSince     time.Time // the episode's first refusal
	rateCounts    rateCounts
	retryTimer    *time.Timer
	queueRefused  bool // a queue_full came; the next session sends the refused again
	// handled remembers executed requests and where their cached replies were sent.
	handled      map[string]handledRequest
	handledOrder []string
	// sendMu keeps sealed frames on the wire in counter order when the
	// answer to a request and the downstream stream send at the same time, and
	// connected is told each time a session is up, with a context that ends with it.
	sendMu    sync.Mutex
	pushes    [maxPendingPushes]string
	pushHead  int
	pushLen   int
	holding   func(context.Context)
	connected func(context.Context)
	refused   func(code, detail string)
	event     func(string)
	telemetry func(string, map[string]any)
	silence   func(time.Duration)
	link      *linkSessionStats

	// item 34d: the direct route (client_direct.go)
	directOn   bool
	directSTUN string
	directNow  *directState
	// connectedAt and shownRoute say whether a phone's route has settled (routeShownLocked)
	connectedAt time.Time
	shownRoute  string
	routes      routeTally // under mu
	// establishing is when the handshake under way began; the read loop alone uses it
	establishing time.Time
	connection   context.Context
	directLoop   bool     // tests: loopback candidates only
	held         heldList // item 352: units of a waiting kind, until a direct route is pinned
	// directMax is the largest message the phone stated it accepts on its last pinned
	// direct route; zero until one is pinned (item 35s)
	directMax int
	// item 3ct (lan.go): a proven LAN connection the reader has not taken yet
	lanNext               *lanChannel
	lanSignal             chan struct{}
	lanAddresses          func() []string
	lanPeer               *Session
	lanChanges            chan struct{}
	lanFailed, lanOffered *Session
	lanBlocked            string
	lanNotice             chan struct{}

	// item 350: the reader's own handshake state for one broker connection. A handshake
	// that runs out of its bound ends alone: its id is kept so its late frames are
	// ignored, the next one waits a little longer, and the connection stays open.
	handshakeBound time.Duration
	abandonedIDs   [8]string
	abandonedNext  int
	brokerRegained atomic.Bool // the next PEER answers a broker connection made under a held route
}

type linkSessionStats struct {
	started               time.Time
	sent, acked, received int64
	sentAt                map[string]time.Time
	ackBuckets            [32]uint64
	ackSamples            uint64
	ackMaxMS              int64
}

type handshakeFailure struct {
	step     string
	elapsed  time.Duration
	err      error
	reported bool // the peer step already sent its own link.handshake
}

func (e *handshakeFailure) Error() string { return e.err.Error() }
func (e *handshakeFailure) Unwrap() error { return e.err }

const maxPendingPushes = 128

// deliveryIntentLimit is the broker's: it holds at most 64 delivery intents per pairing
// and refuses the next with queue_full (agent_b_server internal/broker/server.go:45,
// deliveryLimit). Deliver keeps no more than this many unacknowledged, so the broker is
// never asked to queue more (item 2wq).
const deliveryIntentLimit = 64

// handshakeLimit bounds SESSION_INIT to SESSION_READY. The live broker's encrypted round
// trip is about 53 ms, so a handshake is about two of them; ten times that is under the
// 5 s floor. A handshake not done by then is abandoned and the reconnect backoff runs, so a
// phone that dropped mid-handshake is never left at "holding" (item 2wr).
const handshakeLimit = 5 * time.Second

// handshakeLimitMax is the most an attempt waits: each handshake abandoned on one broker
// connection doubles the next one's bound up to this, so a phone that always answers
// late still gets its session on the same connection (item 350).
const handshakeLimitMax = 4 * handshakeLimit

// handshakeRetry is how long after an abandoned handshake the next one starts on the
// same connection, when no PEER has started one first (item 350).
const handshakeRetry = time.Second

// peerRestartAge is how long a handshake waits for SESSION_RESPONSE before a report that
// the phone connected again replaces it with a fresh one; reports closer together than
// this start one handshake between them, never a burst (item 35q).
const peerRestartAge = time.Second

// errPeerReconnected is a handshake replaced because the phone connected again (item 35q).
var errPeerReconnected = errors.New("broker: the phone connected again during the handshake")

// queueFullWait is how long, after the session that follows a queue_full, the sender
// waits for the broker's RESENDs before it sends the refused messages again (item 2wr).
const queueFullWait = time.Second
const maxPendingBytes = 16 << 20
const maxPendingDeliveries = 2048

func (c *Client) OnHolding(holding func(context.Context)) { c.holding = holding }

// OnConnected is called, on its own goroutine, each time a session is established;
// its context is cancelled when that connection ends. Set it before Run.
func (c *Client) OnConnected(connected func(context.Context)) { c.connected = connected }

func (c *Client) OnSessionEvent(event func(string)) { c.event = event }

// OnWriteSilence reports gaps between successful WebSocket frame writes.
func (c *Client) OnWriteSilence(observe func(time.Duration)) { c.silence = observe }

// OnTelemetry receives only the two content-free link records documented in
// docs/telemetry-trace.md. The host decides whether telemetry is enabled.
func (c *Client) OnTelemetry(observe func(string, map[string]any)) { c.telemetry = observe }

func (c *Client) observe(kind string, fields map[string]any) {
	if c.telemetry != nil {
		c.telemetry(kind, fields)
	}
}

func (c *Client) handshakeError(step string, started time.Time, err error) error {
	var failure *handshakeFailure
	if errors.As(err, &failure) {
		if failure.elapsed == 0 {
			failure.elapsed = c.now().Sub(started)
		}
		return failure
	}
	return &handshakeFailure{step: step, elapsed: c.now().Sub(started), err: err}
}

// reportHandshake sends one failed handshake with why it failed, how many failed in a row and
// the wait before the next try (item 35e: dials went out with no class and the digest could
// only say "unclassified"). It says whether it sent one, so the caller can count the run.
func (c *Client) reportHandshake(err error, attempt int, backoff time.Duration) bool {
	var failure *handshakeFailure
	if !errors.As(err, &failure) || failure.reported {
		return false
	}
	c.observe("link.handshake", failedHandshakeFields(failure.step, failure.elapsed, failure.err, attempt, backoff))
	return true
}

// failedHandshakeFields is the failed link.handshake record: counts and fixed words only.
func failedHandshakeFields(step string, elapsed time.Duration, err error, attempt int, backoff time.Duration) map[string]any {
	// a peer handshake ends in its own three words (ready, abandoned, refused) and carries no
	// error class; one that ended any other way keeps the legacy record, as the document says
	if step == "peer" {
		return map[string]any{"step": step, "elapsed_ms": max(int64(0), elapsed.Milliseconds())}
	}
	class, code := handshakeErrorClass(step, err)
	// the document gives a failed dial five words only; a dial that failed another way is `other`
	if step == "dial" && class != "dns" && class != "refused" && class != "timeout" && class != "tls" {
		class, code = "other", ""
	}
	fields := map[string]any{"step": step, "elapsed_ms": max(int64(0), elapsed.Milliseconds()), "outcome": "failed", "error": class,
		"attempt": min(max(attempt, 1), 999), "backoff_ms": min(max(int64(0), backoff.Milliseconds()), int64(2147483647))}
	if code != "" {
		fields["code"] = code
	}
	return fields
}

func (c *Client) recordEvent(message string) {
	if c.event != nil {
		c.event(message)
	}
}

func (c *Client) safeReason(err error) string {
	reason := err.Error()
	c.mu.Lock()
	secrets := []string{hexID(c.pairing.PairingID), hexID(c.pairing.DeviceKeyID), hexID(c.identity.KeyID())}
	if c.session != nil {
		secrets = append(secrets, c.session.SessionID())
	}
	c.mu.Unlock()
	for _, secret := range secrets {
		if len(secret) > 8 {
			reason = strings.ReplaceAll(reason, secret, secret[:8])
		}
	}
	return reason
}

// Deliver sends one downstream unit under a fresh message id on the live session. With
// deliveryIntentLimit messages unacknowledged it waits for an ACK or an expiry, and
// returns an error if the session ends meanwhile. A handler, which runs on the reader
// that receives those ACKs, uses DeliverNow.
func (c *Client) Deliver(plaintext []byte) error {
	return c.deliverUnit(plaintext, false)
}

func (c *Client) deliverUnit(plaintext []byte, hold bool) error {
	return c.deliverTracked(context.Background(), plaintext, hold, nil)
}

// DeliverWithAck carries one part of a phone stream. The callback runs once
// after an ACK for this delivery passes both pairing and session checks.
// Queueing, expiry, transport failure and replacement do not acknowledge it.
func (c *Client) DeliverWithAck(ctx context.Context, plaintext []byte, acknowledged func()) error {
	return c.deliverTracked(ctx, plaintext, false, acknowledged)
}

func (c *Client) deliverTracked(ctx context.Context, plaintext []byte, hold bool, acknowledged func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Pinning a direct route establishes a fresh transport session on
	// the same link. Bind the send only once that selection has settled.
	c.waitRoute()
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	transport, messageID, err := c.live()
	if err != nil {
		return err
	}
	c.mu.Lock()
	for len(c.pending) >= deliveryIntentLimit && c.session == session && session != nil {
		c.room.Wait()
	}
	ended := c.session != session || session == nil
	c.mu.Unlock()
	if ended {
		return errors.New("broker: no session")
	}
	if queue, ok := transport.(backlogged); ok {
		if err := queue.WaitBacklog(bulkAheadFrames, bulkAheadBytes); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.send(messageID, plaintext, transport, deliverySend{hold: hold, session: session, acknowledged: acknowledged})
}

// DeliverNow is Deliver without the wait, for a handler on the reader's goroutine.
func (c *Client) DeliverNow(plaintext []byte) error {
	transport, messageID, err := c.live()
	if err != nil {
		return err
	}
	return c.Send(messageID, plaintext, transport)
}

func (c *Client) Notify(kind, chatID, notice string, approval *PushApproval) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	messageID := make([]byte, 16)
	if _, err := rand.Read(messageID); err != nil {
		return err
	}
	c.mu.Lock()
	transport := c.transport
	if transport == nil {
		c.mu.Unlock()
		return errors.New("broker: no connection")
	}
	if c.pushLen >= maxPendingPushes {
		c.mu.Unlock()
		return errors.New("broker: too many pushes awaiting answers")
	}
	c.pushes[(c.pushHead+c.pushLen)%maxPendingPushes] = kind
	c.pushLen++
	c.mu.Unlock()
	err := c.Push(transport, messageID, kind, chatID, notice, approval)
	if err != nil {
		c.mu.Lock()
		c.pushLen--
		c.mu.Unlock()
		return err
	}
	return nil
}

func (c *Client) live() (Transport, []byte, error) {
	c.mu.Lock()
	transport, session := c.transport, c.session
	c.mu.Unlock()
	if transport == nil || session == nil {
		return nil, nil, errors.New("broker: no session")
	}
	messageID := make([]byte, 16)
	if _, err := rand.Read(messageID); err != nil {
		return nil, nil, err
	}
	return transport, messageID, nil
}

// NewClient builds one. handle is the application boundary: it is given a decrypted
// request and returns the response plaintext.
func NewClient(identity Identity, pairing Pairing, dial Dialer, handle func(messageID, plaintext []byte) []byte) *Client {
	client := &Client{
		identity: identity,
		pairing:  pairing,
		dial:     dial,
		handle:   handle,
		now:      time.Now,
		wait:     time.After,
		status:   Status{State: "broker unreachable"},
		pending:  map[string]*Delivery{},
		handled:  map[string]handledRequest{},

		lanSignal: make(chan struct{}, 1),
		lanNotice: make(chan struct{}, 1),
	}
	client.room = sync.NewCond(&client.mu)
	return client
}

// Status is a snapshot for the Settings page.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := c.status
	if status.State == "phone connected" {
		if status.LastError == "" {
			status.LastError = c.clockNotice
		}
		status.Route = c.routeShownLocked()
		status.Settling = status.Route == ""
	}
	return status
}

func (c *Client) setState(state string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state != "phone connected" {
		c.shownRoute = ""
	} else if c.status.State != state {
		c.connectedAt = c.now()
	}
	c.status.State = state
	if err != nil {
		c.status.LastError = err.Error()
		return
	}
	if state == "holding" || state == "phone connected" {
		c.status.LastError = ""
		c.status.NextAttemptAt = ""
	}
}

func formatEndedReason(code, detail string) string {
	if detail == "" {
		return code
	}
	return code + ": " + detail
}

// PairingReplaced is the broker's word for a pairing that a new one took the place of on
// the Free plan (item 3cy). A revoked Problem carries it as its detail.
const PairingReplaced = "pairing_replaced"

// Problem preserves an ERROR frame for the host that reports it.
type Problem struct {
	Code, Detail string
	Fatal        bool
}

func (e *Problem) Error() string { return formatEndedReason(e.Code, e.Detail) }

func pairingEnded(problem *Problem) bool {
	return problem != nil && (problem.Code == "tombstoned" ||
		problem.Fatal && (problem.Code == "revoked" || problem.Code == "not_paired"))
}

// OnRefused observes structured broker refusals without exposing any frame payload.
func (c *Client) OnRefused(fn func(code, detail string)) { c.refused = fn }

// Run dials and holds, reconnecting with backoff until the context ends. Each
// reconnection is a NEW session: fresh ephemerals, a fresh handshake id, a new session
// id. Nothing from the old session is reused.
func (c *Client) Run(ctx context.Context) error {
	noticeContext, stopNotice := context.WithCancel(ctx)
	noticeDone := make(chan struct{})
	go func() {
		defer close(noticeDone)
		c.sendLANNotices(noticeContext)
	}()
	defer func() {
		stopNotice()
		<-noticeDone
	}()
	// Keep accepted work in order even if its broker socket drops mid-request.
	work := make(chan func(), deliveryIntentLimit)
	defer close(work)
	go func() {
		for job := range work {
			job()
		}
	}()
	backoff := time.Second
	failures := 0
	for ctx.Err() == nil {
		var held time.Duration
		err := c.once(ctx, work, &held)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.mu.Lock()
		wasConnected := c.status.State == "holding" || c.status.State == "phone connected"
		c.mu.Unlock()
		var problem *Problem
		// A fatal refusal keeps backing off even after a connection: the broker refuses
		// the same thing again on the next one (item 2wq).
		fatal := errors.As(err, &problem) && problem.Fatal
		if wasConnected {
			failures = 0
			if !fatal && held >= time.Minute {
				backoff = time.Second
			}
			c.recordEvent("disconnected reason=" + c.safeReason(err))
		}
		// no retry follows a replaced connection or a revoked pairing: its wait is 0
		final := problem != nil && (problem.Code == "connection_replaced" || pairingEnded(problem))
		wait := backoff
		if final {
			wait = 0
		}
		if c.reportHandshake(err, failures+1, wait) {
			failures++
		}
		if errors.As(err, &problem) && c.refused != nil {
			c.refused(problem.Code, problem.Detail)
		}
		if errors.As(err, &problem) && problem.Code == "connection_replaced" {
			// 4001 newest-wins. Another connection for this key took
			// over; this one stops rather than fighting it.
			c.mu.Lock()
			c.status.State = "broker unreachable"
			c.status.EndedReason = err.Error()
			c.mu.Unlock()
			return nil
		}
		if pairingEnded(problem) {
			c.mu.Lock()
			c.status.State = "not paired"
			c.status.LastError = err.Error()
			c.status.EndedReason = err.Error()
			c.status.NextAttemptAt = ""
			c.mu.Unlock()
			return nil
		}
		c.mu.Lock()
		c.status.Reconnects++
		c.mu.Unlock()
		log.Printf("broker: the session dropped, reconnecting: %v held_ms=%d wait_ms=%d", err, held.Milliseconds(), backoff.Milliseconds())
		c.mu.Lock()
		c.status.State = "broker unreachable"
		c.status.LastError = err.Error()
		if code := failure.Code(err); code != "unknown" {
			c.status.LastError = failure.Lookup(code).Message("Broker connection", err) + " Retrying automatically."
		}
		c.status.NextAttemptAt = c.now().Add(backoff).UTC().Format(time.RFC3339)
		if errors.As(err, &problem) {
			c.status.EndedReason = formatEndedReason(problem.Code, problem.Detail)
		}
		c.mu.Unlock()
		c.recordEvent("reconnect attempt backoff=" + backoff.String())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.lanSignal:
			c.signalLAN() // item 3ct: the phone is here, broker or not
		case <-c.wait(backoff):
		}
		backoff = nextReconnectBackoff(backoff, fatal)
	}
	return ctx.Err()
}

// nextReconnectBackoff doubles the wait after a failed attempt: to 60 s while the broker
// refuses fatally (item 2wq), and to 8 s otherwise, so a dropped link or a failed dial is
// tried again within seconds of the network coming back (item 30e).
func nextReconnectBackoff(previous time.Duration, refused bool) time.Duration {
	if refused {
		return min(previous*2, 60*time.Second)
	}
	return min(previous*2, 8*time.Second)
}

func (c *Client) once(ctx context.Context, work chan<- func(), held *time.Duration) (result error) {
	dialStarted := c.now()
	transport, err := c.dialOrLAN(ctx)
	if err != nil {
		return c.handshakeError("dial", dialStarted, err)
	}
	_, absent := transport.(*absentBroker)
	if socket, ok := transport.(*socketTransport); ok && c.silence != nil {
		socket.mu.Lock()
		socket.silence, socket.lastWrite = c.silence, time.Now()
		socket.mu.Unlock()
	}
	c.mu.Lock()
	directOn := c.directOn
	c.mu.Unlock()
	if directOn || absent {
		// item 34d: one transport session's two paths, the broker and a direct route
		transport = newRouteTransport(transport)
	}
	defer func() {
		c.endDirect()
		c.dropSession(linkCloseReason(result, ctx), linkRefusalCode(result))
		c.mu.Lock()
		c.transport = nil
		c.mu.Unlock()
		_ = transport.Close(1000, "done")
	}()
	c.mu.Lock()
	c.connection = ctx
	c.transport = transport
	c.pushHead, c.pushLen = 0, 0
	c.mu.Unlock()
	c.handshakeBound = handshakeLimit

	connection, ended := context.WithCancel(ctx)
	defer ended()
	if absent {
		c.recordEvent("the phone came on the LAN with no broker")
	} else {
		helloStarted := c.now()
		if err := c.authenticate(ctx, transport); err != nil {
			return c.handshakeError("hello", helloStarted, err)
		}
		// Measure the authenticated broker link independently of peer and LAN changes.
		ready := c.now()
		defer func() { *held = c.now().Sub(ready) }()
		c.recordEvent("connected")
		query, err := Encode(FramePeerQuery, peerQueryPayload{PairingID: hexID(c.pairing.PairingID)})
		if err != nil {
			return err
		}
		if err := transport.Send(query); err != nil {
			return err
		}
		c.recordEvent("PEER_QUERY sent")
	}
	c.setState("holding", nil)
	if route := asRoute(transport); route != nil {
		go c.attachLANs(connection, route)
	}
	if c.holding != nil {
		go c.holding(connection)
	}
	return c.serve(ctx, transport, work)
}

type helloPayload struct {
	Role         string `json:"role"`
	Client       string `json:"client,omitempty"`
	ConnectionID string `json:"connection_id"`
	KeyID        string `json:"key_id"`
	Ed25519      string `json:"ed25519_public"`
	X25519       string `json:"x25519_public"`
	PCRemoval    bool   `json:"pc_removal,omitempty"`
}

type challengePayload struct {
	ConnectionID string `json:"connection_id"`
	Challenge    string `json:"challenge"`
}

type authPayload struct {
	ConnectionID string `json:"connection_id"`
	Signature    string `json:"signature"`
}

type readyPayload struct {
	ConnectionID string `json:"connection_id"`
	ServerTime   string `json:"server_time"`
	Build        string `json:"build,omitempty"`
}

type peerQueryPayload struct {
	PairingID string `json:"pairing_id"`
}

type peerPayload struct {
	PairingID string `json:"pairing_id"`
	Connected bool   `json:"connected"`
	LastSeen  string `json:"last_seen,omitempty"`
}

type ErrorPayload struct {
	PairingID string `json:"pairing_id,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	Fatal     bool   `json:"fatal"`
}

func (c *Client) authenticate(ctx context.Context, transport Transport) error {
	underlying := transport
	if route := asRoute(transport); route != nil {
		underlying = route.currentBroker()
	}
	if lane, ok := underlying.(*installLane); ok {
		c.mu.Lock()
		c.status.BrokerBuild, c.authConnectionID = lane.socket.ready.BrokerBuild, lane.socket.auth
		c.mu.Unlock()
		return nil
	}
	connectionID := make([]byte, 16)
	if _, err := rand.Read(connectionID); err != nil {
		return err
	}
	hello, err := Encode(FrameHello, helloPayload{
		Role: "agent",
		// The broker records the client as <os>/<version> and accepts any
		// platform word; naming the real one is what lets it tell machines apart.
		Client:       runtime.GOOS + "/" + buildinfo.Current().Tag,
		ConnectionID: hexID(connectionID),
		KeyID:        hexID(c.identity.KeyID()),
		Ed25519:      base64.RawURLEncoding.EncodeToString(c.identity.SigningPublic()),
		X25519:       base64.RawURLEncoding.EncodeToString(c.identity.AgreementPublic()),
		PCRemoval:    true,
	})
	if err != nil {
		return err
	}
	if err := transport.Send(hello); err != nil {
		return err
	}
	frame, err := c.read(ctx, transport)
	if err != nil {
		return err
	}
	if err := c.expect(frame, FrameChallenge, "CHALLENGE"); err != nil {
		return err
	}
	var challenge challengePayload
	if err := DecodeInto(frame.Payload, &challenge); err != nil {
		return err
	}
	raw, err := base64.RawURLEncoding.DecodeString(challenge.Challenge)
	if err != nil {
		return fmt.Errorf("broker: the challenge is not base64url: %w", err)
	}
	auth, err := Encode(FrameAuth, authPayload{
		ConnectionID: challenge.ConnectionID,
		Signature:    base64.RawURLEncoding.EncodeToString(SignAuth(c.identity, "agent", connectionID, raw)),
	})
	if err != nil {
		return err
	}
	if err := transport.Send(auth); err != nil {
		return err
	}
	frame, err = c.read(ctx, transport)
	if err != nil {
		return err
	}
	if err := c.expect(frame, FrameReady, "READY"); err != nil {
		return err
	}
	var ready readyPayload
	if err := DecodeInto(frame.Payload, &ready); err != nil {
		return err
	}
	c.mu.Lock()
	c.status.BrokerBuild = ready.Build
	c.authConnectionID = hexID(connectionID)
	c.mu.Unlock()
	return nil
}

func (c *Client) expect(frame Frame, want byte, name string) error {
	if frame.Type == want {
		return nil
	}
	if frame.Type != FrameError {
		return fmt.Errorf("broker: expected %s, got frame 0x%02x", name, frame.Type)
	}
	var problem ErrorPayload
	if err := DecodeInto(frame.Payload, &problem); err != nil {
		return err
	}
	c.recordEvent("ERROR code=" + problem.Code + " detail=" + problem.Detail)
	return &Problem{Code: problem.Code, Detail: problem.Detail, Fatal: problem.Fatal}
}

type SessionFrame struct {
	PairingID    string `json:"pairing_id"`
	HandshakeID  string `json:"handshake_id"`
	SenderKeyID  string `json:"sender_key_id"`
	RecipientID  string `json:"recipient_key_id"`
	Noise        string `json:"noise,omitempty"`
	Signature    string `json:"signature,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
}

// establish makes a new peer session with a fresh handshake id and ephemerals.
func (c *Client) establish(ctx context.Context, transport Transport) error {
	c.establishing = c.now()
	handshakeID := make([]byte, 16)
	if _, err := rand.Read(handshakeID); err != nil {
		return err
	}
	ephemeral := make([]byte, 32)
	if _, err := rand.Read(ephemeral); err != nil {
		return err
	}
	prologue := SessionPrologue(c.pairing.PairingID, handshakeID, c.identity.KeyID(), c.pairing.DeviceKeyID)
	session, err := NewInitiator(c.identity, c.pairing.DeviceAgreement, prologue, ephemeral)
	if err != nil {
		return err
	}
	messageOne, err := session.WriteInit()
	if err != nil {
		return err
	}
	init, err := Encode(FrameSessionInit, SessionFrame{
		PairingID:   hexID(c.pairing.PairingID),
		HandshakeID: hexID(handshakeID),
		SenderKeyID: hexID(c.identity.KeyID()),
		RecipientID: hexID(c.pairing.DeviceKeyID),
		Noise:       base64.RawURLEncoding.EncodeToString(messageOne),
		Signature:   base64.RawURLEncoding.EncodeToString(session.InitSignature(messageOne)),
	})
	if err != nil {
		return err
	}
	if err := transport.Send(init); err != nil {
		return err
	}
	started := c.now()
	bound := c.handshakeBound
	if bound <= 0 {
		bound = handshakeLimit
	}
	bounded, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	c.handshakeSent, c.responseWait = time.Now(), true
	frame, err := c.readHandshake(bounded, transport, hexID(handshakeID))
	c.responseWait = false
	if errors.Is(err, errPeerReconnected) {
		// the phone's new connection never saw this SESSION_INIT; its late answer, if
		// any, is ignored, and the bound is not doubled: the phone was not slow
		c.abandonedIDs[c.abandonedNext] = hexID(handshakeID)
		c.abandonedNext = (c.abandonedNext + 1) % len(c.abandonedIDs)
		return err
	}
	if err != nil {
		return c.abandoned(ctx, bounded, err, "response", hexID(handshakeID), bound, started)
	}
	if frame.Type != FrameSessionResp {
		return fmt.Errorf("broker: expected SESSION_RESPONSE, got frame 0x%02x", frame.Type)
	}
	var response SessionFrame
	if err := DecodeInto(frame.Payload, &response); err != nil {
		return err
	}
	messageTwo, err := base64.RawURLEncoding.DecodeString(response.Noise)
	if err != nil {
		return fmt.Errorf("broker: the response noise is not base64url: %w", err)
	}
	signature, err := base64.RawURLEncoding.DecodeString(response.Signature)
	if err != nil {
		return fmt.Errorf("broker: the response signature is not base64url: %w", err)
	}
	if err := session.ReadResponse(messageTwo, c.pairing.DeviceSigning, signature); err != nil {
		return &handshakeRefused{err: err}
	}
	finish, err := session.SealFinish()
	if err != nil {
		return err
	}
	finishFrame, err := Encode(FrameSessionFinish, SessionFrame{
		PairingID:    hexID(c.pairing.PairingID),
		HandshakeID:  hexID(handshakeID),
		SenderKeyID:  hexID(c.identity.KeyID()),
		RecipientID:  hexID(c.pairing.DeviceKeyID),
		Confirmation: base64.RawURLEncoding.EncodeToString(finish),
	})
	if err != nil {
		return err
	}
	if err := transport.Send(finishFrame); err != nil {
		return err
	}
	frame, err = c.readHandshake(bounded, transport, hexID(handshakeID))
	if err != nil {
		return c.abandoned(ctx, bounded, err, "ready", hexID(handshakeID), bound, started)
	}
	if frame.Type != FrameSessionReady {
		return fmt.Errorf("broker: expected SESSION_READY, got frame 0x%02x", frame.Type)
	}
	var readyFrame SessionFrame
	if err := DecodeInto(frame.Payload, &readyFrame); err != nil {
		return err
	}
	confirmation, err := base64.RawURLEncoding.DecodeString(readyFrame.Confirmation)
	if err != nil {
		return fmt.Errorf("broker: the ready confirmation is not base64url: %w", err)
	}
	if err := session.OpenReady(confirmation); err != nil {
		return &handshakeRefused{err: err}
	}
	if readyFrame.SessionID != session.SessionID() {
		return &handshakeRefused{err: fmt.Errorf("broker: the device names session %s, this side derived %s", readyFrame.SessionID, session.SessionID())}
	}
	c.handshakeBound = handshakeLimit
	c.observe("link.handshake", map[string]any{"step": "peer", "elapsed_ms": max(int64(0), c.now().Sub(started).Milliseconds()), "outcome": "ready"})
	c.mu.Lock()
	c.session = session
	if queue, ok := transport.(generational); ok {
		c.generation = queue.Generation()
	}
	c.sendCount = 1 // the sealed finish was counter 0
	c.epoch = 0
	if route := asRoute(transport); route == nil || route.endpointMode() != routeRecovering {
		c.link = &linkSessionStats{started: c.now(), sentAt: map[string]time.Time{}}
	}
	c.status.SessionID = session.SessionID()
	c.mu.Unlock()
	return nil
}

type CiphertextFrame struct {
	PairingID      string `json:"pairing_id"`
	SessionID      string `json:"session_id"`
	MessageID      string `json:"message_id"`
	SenderKeyID    string `json:"sender_key_id"`
	RecipientKeyID string `json:"recipient_key_id"`
	Epoch          uint32 `json:"epoch"`
	Counter        uint64 `json:"counter"`
	PlaintextBytes int    `json:"plaintext_bytes"`
	Ciphertext     string `json:"ciphertext"`
}

type IDOnlyFrame struct {
	PairingID      string `json:"pairing_id,omitempty"`
	SessionID      string `json:"session_id,omitempty"`
	MessageID      string `json:"message_id"`
	RecipientKeyID string `json:"recipient_key_id,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func linkCloseReason(err error, ctx context.Context) string {
	if ctx.Err() != nil {
		return "user"
	}
	var problem *Problem
	if errors.As(err, &problem) {
		switch problem.Code {
		case "connection_replaced":
			return "replaced"
		case "revoked", "not_paired":
			return "user"
		}
		if problem.Fatal {
			return "refused"
		}
	}
	if err == nil {
		return "other"
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "eof") || strings.Contains(lower, "closed") {
		return "peer_closed"
	}
	return "network"
}

// brokerRefusalCodes is the closed set `refused` may carry (docs/telemetry-trace.md,
// link.session); any other code is left out.
var brokerRefusalCodes = map[string]bool{"unsupported_version": true, "malformed": true,
	"frame_too_large": true, "unexpected_frame": true, "auth_failed": true, "not_paired": true,
	"revoked": true, "offline": true, "rate_limited": true, "internal": true, "old_epoch": true,
	"wrong_session": true, "counter_invalid": true, "queue_full": true, "delivery_expired": true,
	"push_provider": true}

// linkRefusalCode is the broker's code when it ended the link with a fatal refusal.
func linkRefusalCode(err error) string {
	var problem *Problem
	if errors.As(err, &problem) && problem.Fatal && brokerRefusalCodes[problem.Code] {
		return problem.Code
	}
	return ""
}

func ackPercentile50(stats *linkSessionStats) int64 {
	if stats.ackSamples == 0 {
		return 0
	}
	want, seen := (stats.ackSamples+1)/2, uint64(0)
	for index, count := range stats.ackBuckets {
		seen += count
		if seen >= want {
			if index == 0 {
				return 0
			}
			return int64(1) << (index - 1)
		}
	}
	return stats.ackMaxMS
}

func (c *Client) dropSession(reason, code string) {
	c.mu.Lock()
	stats := c.link
	c.rateRefusals = 0
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.link = nil
	c.session = nil
	c.lanPeer, c.lanFailed, c.lanOffered = nil, nil, nil
	c.signalLANLocked()
	c.status.SessionID = ""
	c.room.Broadcast()
	transport := c.transport
	c.mu.Unlock()
	if queue, ok := transport.(generational); ok {
		// They never reached the broker, so no RESEND will ask for them: the next
		// session offers them again (resendDropped).
		dropped := queue.DropData()
		c.mu.Lock()
		for _, frame := range dropped {
			var carried CiphertextFrame
			if decoded, err := Decode(frame); err == nil && decoded.Type == FrameCiphertext && DecodeInto(decoded.Payload, &carried) == nil && c.pending[carried.MessageID] != nil && len(c.dropped) < maxPendingDeliveries {
				c.dropped = append(c.dropped, carried.MessageID)
			}
		}
		c.mu.Unlock()
	}
	if stats == nil {
		return
	}
	if reason == "user" {
		c.recordEvent("session ended reason=user")
	}
	age := c.now().Sub(stats.started)
	if age < 0 {
		age = 0
	}
	event := map[string]any{
		"role": "agent", "sent": stats.sent, "acked": stats.acked,
		"unacked": stats.sent - stats.acked, "received": stats.received,
		"received_unacked": int64(0), "ack_p50_ms": ackPercentile50(stats),
		"ack_max_ms": stats.ackMaxMS, "age_s": int64(age / time.Second), "close": reason,
	}
	if reason == "refused" && code != "" {
		event["code"] = code
	}
	c.mu.Lock()
	uses := c.routes.take()
	c.mu.Unlock()
	c.observe("link.session", event)
	for _, use := range uses {
		c.observe("route.use", use)
	}
}

func (c *Client) startConnected(ctx context.Context) context.CancelFunc {
	session, stop := context.WithCancel(ctx)
	go func() {
		c.connected(session)
		if session.Err() != nil {
			return
		}
		c.mu.Lock()
		transport := c.transport
		c.mu.Unlock()
		if transport != nil {
			_ = transport.Close(1011, "event listener dropped")
		}
	}()
	return stop
}

// serve handles one documented behaviour per frame and rejects unknown frames.
func (c *Client) serve(ctx context.Context, transport Transport, work chan<- func()) error {
	ended := "pairing revoked"
	var stopSession context.CancelFunc
	defer func() {
		if stopSession != nil {
			stopSession()
		}
	}()
	// openSession runs one handshake with the phone. An abandoned one ends alone and
	// the next starts after handshakeRetry on this same connection (item 350).
	var retryAt time.Time
	openSession := func() error {
		retryAt = time.Time{}
		route := asRoute(transport)
		recovering := route != nil && route.endpointMode() == routeRecovering
		lan := route != nil && route.onLAN()
		if lan {
			c.startLAN(route)
		}
		if recovering || lan {
			c.sendMu.Lock()
		}
		unlock := sync.OnceFunc(func() {
			if recovering || lan {
				c.sendMu.Unlock()
			}
		})
		defer unlock()
		peerStarted := c.now()
		c.peerRestarts = true
		err := c.establish(ctx, transport)
		c.peerRestarts = false
		if err != nil {
			if errors.Is(err, errOpeningUndeliverable) {
				return nil
			}
			if errors.Is(err, errPeerReconnected) {
				// item 35q: one fresh handshake for the phone's new connection, at once
				c.recordEvent("PEER received connected=true during the handshake: a fresh handshake at once")
				retryAt = time.Now()
				return nil
			}
			if errors.Is(err, errHandshakeAbandoned) {
				// a report held because the handshake was young: the phone is there, so
				// the next handshake starts at once rather than after the retry (item 35q)
				wait := handshakeRetry
				if held := c.heldPeer; held != nil && held.Connected {
					wait = 0
				}
				c.heldPeer = nil
				retryAt = time.Now().Add(wait)
				return nil
			}
			failure := c.handshakeError("peer", peerStarted, err)
			var refused *handshakeRefused
			var problem *Problem
			if errors.As(err, &refused) || errors.As(err, &problem) {
				fields := map[string]any{"step": "peer", "elapsed_ms": max(int64(0), c.now().Sub(peerStarted).Milliseconds()), "outcome": "refused"}
				if code := linkRefusalCode(err); code != "" {
					fields["code"] = code
				}
				c.observe("link.handshake", fields)
				var marked *handshakeFailure
				if errors.As(failure, &marked) {
					marked.reported = true
				}
			}
			return failure
		}
		// A PEER that came during the handshake came before the device's
		// SESSION_READY, and the broker relays one connection's frames in order:
		// connected=true is the connection the handshake just reached, and
		// connected=false describes an older connection, never this one (item 2wv).
		if held := c.heldPeer; held != nil {
			c.heldPeer = nil
			if !held.Connected {
				c.recordEvent("PEER connected=false ignored: it came before this handshake's SESSION_READY")
			}
		}
		if !lan {
			c.mu.Lock()
			c.routes.add(RouteRelay, c.now().Sub(c.establishing))
			c.mu.Unlock()
		}
		if recovering {
			return c.replayOnRelay(route, transport)
		}
		if lan {
			c.pinLAN(route)
			if err := c.replayPending(transport); err != nil {
				return err
			}
			unlock()
			if route.absent() {
				c.holdDirect(ctx, route, errBrokerAbsent)
			}
			go c.flushHeld()
			c.tellLAN()
		}
		if err := c.resendDropped(transport); err != nil {
			return err
		}
		c.setState("phone connected", nil)
		c.recordEvent("session ready")
		c.sendRefused(transport)
		if c.connected != nil {
			stopSession = c.startConnected(ctx)
		}
		return nil
	}
	for {
		readCtx, stopRead := ctx, context.CancelFunc(func() {})
		if !retryAt.IsZero() {
			readCtx, stopRead = context.WithDeadline(ctx, retryAt)
		}
		frame, err := c.read(readCtx, transport)
		stopRead()
		var lost *brokerLost
		if errors.As(err, &lost) && ctx.Err() == nil {
			var problem *Problem
			if errors.As(lost, &problem) && problem.Code == "connection_replaced" {
				return problem
			}
			if route := asRoute(transport); route != nil {
				c.holdDirect(ctx, route, lost)
				continue
			}
		}
		if errors.Is(err, errRouteLost) && ctx.Err() == nil {
			if c.recoverDirect(asRoute(transport)) {
				if err := openSession(); err != nil {
					return err
				}
				continue
			}
			// item 35q: a silent direct route ends alone; the broker connection stays and
			// the next handshake starts on it
			if stopSession != nil {
				stopSession()
				stopSession = nil
			}
			c.dropSession("timeout", "")
			c.leaveDirect(transport, "silent")
			c.setState("holding", nil)
			if err := openSession(); err != nil {
				return err
			}
			continue
		}
		if err != nil && ctx.Err() == nil && readCtx.Err() != nil {
			c.recordEvent("handshake again on the same connection")
			if err := openSession(); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if c.lateHandshake(frame) {
			c.recordEvent("late frame of an abandoned handshake ignored")
			continue
		}
		switch frame.Type {
		case FramePeer:
			var peer peerPayload
			if err := DecodeInto(frame.Payload, &peer); err != nil {
				return err
			}
			if peer.PairingID != hexID(c.pairing.PairingID) {
				return errors.New("broker: PEER names another pairing")
			}
			c.recordEvent(fmt.Sprintf("PEER received connected=%t", peer.Connected))
			// The answer to the PEER_QUERY of a broker connection made again under a
			// held direct route: the session is on the route, and stays (item 350).
			regained := c.brokerRegained.Swap(false)
			if route := asRoute(transport); route != nil && route.onLAN() {
				c.recordEvent("PEER kept: the phone is on the LAN")
				route.probe()
				continue
			}
			if regained {
				if route := asRoute(transport); route != nil && route.Pinned() {
					c.recordEvent("PEER kept: the direct route holds the session")
					continue
				}
			}
			if stopSession != nil {
				stopSession()
				stopSession = nil
			}
			// item 35q: a pinned route belonged to the phone's earlier connection; it ends
			// here and the next handshake goes through the broker on this same connection
			reason := "replaced"
			if !peer.Connected {
				reason = "peer_closed"
			}
			// Retire the old session and its queued data before the direct
			// route can expose the relay to a sender from that session.
			c.dropSession(reason, "")
			c.leaveDirect(transport, map[bool]string{false: "the phone left", true: "the phone connected again"}[peer.Connected])
			c.setState("holding", nil)
			if !peer.Connected {
				retryAt = time.Time{}
				continue
			}
			if err := openSession(); err != nil {
				return err
			}
		case FrameCiphertext:
			if err := c.deliver(frame, transport, work); err != nil {
				return err
			}
		case direct.FrameOffer, direct.FrameAnswer, direct.FrameCandidate, direct.FrameEnd, direct.FrameRefused:
			if err := c.directFrame(frame); err != nil {
				return err
			}
		case frameDirectOpen:
			if route := asRoute(transport); route != nil && route.onLAN() {
				if stopSession != nil {
					stopSession()
					stopSession = nil
				}
				c.dropSession("replaced", "")
				c.setState("holding", nil)
				if err := openSession(); err != nil {
					return err
				}
				continue
			}
			if err := c.directOpened(ctx, transport); err != nil {
				return err
			}
		case FrameAck:
			var ack IDOnlyFrame
			if err := DecodeInto(frame.Payload, &ack); err != nil {
				return err
			}
			c.acknowledge(ack)
		case FrameQueued:
			// The device is offline; the broker holds an intent. The plaintext stays
			// retained here until an ACK or a RESEND.
			var queued IDOnlyFrame
			if err := DecodeInto(frame.Payload, &queued); err != nil {
				return err
			}
			c.mu.Lock()
			if delivery := c.pending[queued.MessageID]; delivery != nil {
				delivery.Queued = true
			}
			c.mu.Unlock()
		case FrameResend:
			var resend IDOnlyFrame
			if err := DecodeInto(frame.Payload, &resend); err != nil {
				return err
			}
			if err := c.resend(resend.MessageID, transport); err != nil {
				return err
			}
		case FrameExpired:
			var expired IDOnlyFrame
			if err := DecodeInto(frame.Payload, &expired); err != nil {
				return err
			}
			c.mu.Lock()
			if d := c.pending[expired.MessageID]; d != nil && d.session == c.session && d.Counter < c.rateBefore {
				c.rateRefusals = 0
			}
			c.removePendingLocked(expired.MessageID)
			c.mu.Unlock()
		case FramePing:
			var ping struct {
				Token string `json:"token"`
			}
			if err := DecodeInto(frame.Payload, &ping); err != nil {
				return err
			}
			pong, err := Encode(FramePong, ping)
			if err != nil {
				return err
			}
			if err := transport.Send(pong); err != nil {
				return err
			}
		case FrameAccountChanged:
			continue
		case FramePushAccepted:
			if _, err := c.pushAnswer(frame); err != nil {
				return err
			}
		case FrameError:
			var problem ErrorPayload
			if err := DecodeInto(frame.Payload, &problem); err != nil {
				return err
			}
			if problem.Fatal || problem.Code == "tombstoned" {
				c.recordEvent("ERROR code=" + problem.Code + " detail=" + problem.Detail)
				return &Problem{Code: problem.Code, Detail: problem.Detail, Fatal: true}
			}
			var flags struct {
				Fatal *bool `json:"fatal"`
			}
			if problem.Code == "rate_limited" && json.Unmarshal(frame.Payload, &flags) == nil && flags.Fatal != nil {
				if problem.Detail == "account_over_allowance" && c.refused != nil {
					c.refused(problem.Code, problem.Detail)
				}
				c.recordEvent("ERROR code=rate_limited detail=" + c.rateCounts.add(problem.Detail))
				c.retryRateLimited(transport)
				continue
			}
			if handled, err := c.pushAnswer(frame); handled || err != nil {
				if err != nil {
					return err
				}
				continue
			}
			c.recordEvent("ERROR code=" + problem.Code + " detail=" + problem.Detail)
			log.Printf("broker: %s (%s)", problem.Code, problem.Detail)
			if problem.Code == PairingReplaced {
				ended = PairingReplaced // the REVOKED behind this notice
			}
			if problem.Code == "queue_full" {
				c.mu.Lock()
				c.queueRefused = true
				c.mu.Unlock()
			}
		case FrameRevoked:
			var revoked revokePayload
			if err := DecodeInto(frame.Payload, &revoked); err != nil {
				return err
			}
			if revoked.PairingID != "" && revoked.PairingID != hexID(c.pairing.PairingID) {
				continue
			}
			return &Problem{Code: "revoked", Detail: ended, Fatal: true}
		case FramePCTombstoned:
			var notice tombstoneReceipt
			if err := DecodeInto(frame.Payload, &notice); err != nil {
				return err
			}
			if notice.KeyID == hexID(c.identity.KeyID()) && notice.PairingID == hexID(c.pairing.PairingID) {
				return &Problem{Code: "tombstoned", Detail: "pairing unavailable", Fatal: true}
			}
		default:
			return fmt.Errorf("broker: unexpected frame 0x%02x", frame.Type)
		}
	}
}

// deliver opens one application message, executes it at most once, and answers.
func (c *Client) deliver(frame Frame, transport Transport, work chan<- func()) error {
	var payload CiphertextFrame
	if err := DecodeInto(frame.Payload, &payload); err != nil {
		return err
	}
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == nil || payload.SessionID != session.SessionID() {
		return fmt.Errorf("broker: wrong_session %s", payload.SessionID)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(payload.Ciphertext)
	if err != nil {
		return fmt.Errorf("broker: ciphertext is not base64url: %w", err)
	}
	messageID, err := hex.DecodeString(payload.MessageID)
	if err != nil {
		return fmt.Errorf("broker: message id is not hex: %w", err)
	}
	sessionID, err := hex.DecodeString(payload.SessionID)
	if err != nil {
		return fmt.Errorf("broker: session id is not hex: %w", err)
	}
	aad := TransportAAD(c.pairing.PairingID, sessionID, payload.Epoch, DirectionDeviceToAgent,
		c.pairing.DeviceKeyID, c.identity.KeyID(), messageID, payload.Counter)
	plaintext, err := session.OpenMessage(aad, ciphertext)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.link != nil {
		c.link.received++
	}
	c.status.LastMessageAt = c.now().UTC().Format(time.RFC3339)
	c.mu.Unlock()
	ack, err := Encode(FrameAck, IDOnlyFrame{PairingID: payload.PairingID, SessionID: payload.SessionID, MessageID: payload.MessageID})
	if err != nil {
		return err
	}
	if err := transport.Send(ack); err != nil {
		return err
	}
	if c.lanReport(session, plaintext) {
		return nil
	}
	if hello, ok := isDirectHello(plaintext); ok {
		c.mu.Lock()
		connection := c.connection
		if c.session == session && c.lanPeer != session && contains(hello.Caps, lanCap) {
			c.lanPeer = session
			c.tellLAN()
		}
		c.mu.Unlock()
		if connection != nil {
			go c.offerDirect(connection, transport, hello)
		}
	}

	// DEDUPLICATED AT THE EXECUTION BOUNDARY. A retried request never
	// executes twice; the answer it produced the first time is sent again. The
	// worker runs requests in arrival order, so a retry is checked after its first.
	// item 352: a request of a waiting kind that came on the relay is not executed; it is
	// answered here with the error word (§ 7.1). A device on the shared client never sends one.
	refusedOnRelay, onRelay := []byte(nil), false
	if (WaitsForDirect(plaintext) || bytes.Contains(plaintext, []byte(`"screen.watch"`)) || bytes.Contains(plaintext, []byte(`"screen.touch"`))) && c.Route() == RouteRelay {
		refusedOnRelay, onRelay = directRouteRequiredAnswer(plaintext)
	}
	work <- func() {
		if onRelay {
			c.recordEvent("a request that waits for a direct route came on the relay; answered " + DirectRouteRequired)
			if err := c.send(messageID, refusedOnRelay, nil, deliverySend{}); err != nil {
				log.Printf("broker: an answer was not sent: %v", err)
			}
			return
		}
		c.mu.Lock()
		handled, already := c.handled[payload.MessageID]
		c.mu.Unlock()
		if !already {
			handled.answer = c.handle(messageID, plaintext)
			c.mu.Lock()
			c.rememberHandled(payload.MessageID, handled.answer)
			c.mu.Unlock()
		}
		if len(handled.answer) > 0 {
			if err := c.send(messageID, handled.answer, nil, deliverySend{reply: true}); err != nil {
				log.Printf("broker: an answer was not sent: %v", err)
			}
		}
	}
	return nil
}

func (c *Client) rememberHandled(id string, answer []byte) {
	c.handled[id] = handledRequest{answer: answer}
	c.handledOrder = append(c.handledOrder, id)
	if len(c.handledOrder) > 1024 {
		delete(c.handled, c.handledOrder[0])
		c.handledOrder = c.handledOrder[1:]
	}
}

// Send seals one application message to the device and retains it until it is
// acknowledged.
func (c *Client) Send(messageID, plaintext []byte, transport Transport) error {
	return c.send(messageID, plaintext, transport, deliverySend{})
}

func (c *Client) send(messageID, plaintext []byte, transport Transport, options deliverySend) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.sendLocked(messageID, plaintext, transport, options)
}

func (c *Client) sendLocked(messageID, plaintext []byte, transport Transport, options deliverySend) error {
	// item 352: a unit of a waiting kind is never sealed for the relay (§ 7.1)
	if WaitsForDirect(plaintext) && c.Route() == RouteRelay {
		return ErrDirectRouteRequired
	}
	id := hexID(messageID)
	c.mu.Lock()
	session := c.session
	// Answers queued by a prior socket use the transport that owns these keys.
	if transport == nil {
		transport = c.transport
	}
	sessionName := c.status.SessionID
	pending := c.pending[id]
	alreadySent := options.reply && sessionName != "" && c.handled[id].sentIn == sessionName
	superseded := options.replay != nil && pending != options.replay
	counter := c.sendCount
	epoch := c.epoch
	generation := c.generation
	c.mu.Unlock()
	// A replay and a duplicate request can both reach the sender on the new session.
	// Whichever queues the retained answer first owns that session's reply.
	if alreadySent || superseded {
		return nil
	}
	if session == nil || transport == nil || options.session != nil && options.session != session {
		return errors.New("broker: no session")
	}
	sessionID, err := hex.DecodeString(session.SessionID())
	if err != nil {
		return err
	}
	frame := CiphertextFrame{
		PairingID: hexID(c.pairing.PairingID), SessionID: session.SessionID(),
		MessageID: id, SenderKeyID: hexID(c.identity.KeyID()),
		RecipientKeyID: hexID(c.pairing.DeviceKeyID), Epoch: epoch,
		Counter: counter, PlaintextBytes: len(plaintext),
	}
	// Noise's ChaChaPoly adds a 16-byte tag, then the frame base64-encodes it.
	// Refuse before Encrypt advances its nonce or we retain an unsendable frame.
	header, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(plaintext) > ciphertextPayloadMax || len(header)+base64.RawURLEncoding.EncodedLen(len(plaintext)+16) > ciphertextPayloadMax {
		return errors.New("broker frame: application message exceeds the encrypted payload limit")
	}
	// item 35s: on a pinned route nothing over the phone's stated limit is sealed; the
	// route would refuse it after the nonce had moved on
	if route := asRoute(transport); route != nil {
		if limit := route.peerMax(); limit > 0 && frameWireBytes(len(header), len(plaintext)) > limit {
			return ErrOverPeerLimit
		}
	}
	c.mu.Lock()
	if c.session != session {
		c.mu.Unlock()
		return errors.New("broker: no session")
	}
	if options.replay != nil && c.pending[id] != options.replay {
		c.mu.Unlock()
		return nil
	}
	c.sendCount++
	retainedData := plaintext
	if options.liveOnly {
		retainedData = nil
	}
	c.retainPendingLocked(&Delivery{liveOnly: options.liveOnly, acknowledged: options.acknowledged, MessageID: messageID, Plaintext: retainedData, Counter: counter, Epoch: epoch, session: session, hold: options.hold, reply: options.reply})
	c.mu.Unlock()
	aad := TransportAAD(c.pairing.PairingID, sessionID, epoch, DirectionAgentToDevice,
		c.identity.KeyID(), c.pairing.DeviceKeyID, messageID, counter)
	ciphertext, err := session.SealMessage(aad, plaintext)
	if err != nil {
		return err
	}
	frame.Ciphertext = base64.RawURLEncoding.EncodeToString(ciphertext)
	out, err := Encode(FrameCiphertext, frame)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if session != c.session {
		c.mu.Unlock()
		return errors.New("broker: no session")
	}
	if retained := c.pending[frame.MessageID]; retained != nil && !options.liveOnly {
		retained.wire = out
	}
	c.mu.Unlock()
	if options.liveOnly {
		route := asRoute(transport)
		if route == nil {
			return ErrDirectRouteRequired
		}
		endpoint, ok := route.direct(out)
		if !ok {
			return ErrDirectRouteRequired
		}
		err = endpoint.Send(out)
	} else if queue, ok := transport.(generational); ok {
		err = queue.SendFor(generation, out)
	} else {
		err = transport.Send(out)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	if options.reply {
		if handled, ok := c.handled[id]; ok {
			handled.sentIn = sessionName
			c.handled[id] = handled
		}
	}
	if c.session == session && c.link != nil {
		c.link.sent++
		if len(c.link.sentAt) < maxPendingDeliveries {
			c.link.sentAt[id] = c.now()
		}
	}
	c.mu.Unlock()
	return nil
}

// An ACK may arrive during a handshake for a delivery still retained from the
// previous session. It cannot settle the same ID once it has been sent again.
func (c *Client) acknowledge(ack IDOnlyFrame) {
	c.mu.Lock()
	delivery := c.pending[ack.MessageID]
	if delivery == nil {
		c.mu.Unlock()
		return
	}
	reason := ""
	switch {
	case ack.PairingID != hexID(c.pairing.PairingID):
		reason = "pairing"
	case delivery.session == nil || ack.SessionID != delivery.session.SessionID():
		reason = "session"
	}
	if reason != "" {
		c.mu.Unlock()
		c.recordEvent("ACK refused reason=" + reason)
		return
	}
	if c.link != nil && delivery.session == c.session {
		if sentAt, present := c.link.sentAt[ack.MessageID]; present {
			ms := max(int64(0), c.now().Sub(sentAt).Milliseconds())
			bucket := 0
			for value := ms; value > 0 && bucket < len(c.link.ackBuckets)-1; value >>= 1 {
				bucket++
			}
			c.link.ackBuckets[bucket]++
			c.link.ackSamples++
			c.link.ackMaxMS = max(c.link.ackMaxMS, ms)
			c.link.acked++
			delete(c.link.sentAt, ack.MessageID)
		}
	}
	c.removePendingLocked(ack.MessageID)
	c.rateSettledLocked()
	c.mu.Unlock()
	if delivery.acknowledged != nil {
		delivery.acknowledged()
	}
}

// ERROR has no frame ID. After the pause, ACKed or queued frames have a
// positive disposition. Replay only when every remaining candidate was refused. The pause
// doubles while the refusal repeats, and past rateGiveUpAfter the refused frames are
// given up (item 34z).
func (c *Client) retryRateLimited(transport Transport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil || len(c.pending) == 0 {
		return
	}
	c.rateRefusals = min(c.rateRefusals+1, maxPendingDeliveries+1)
	c.rateBefore = c.sendCount
	if c.rateSince.IsZero() {
		c.rateSince = c.now()
	}
	if c.retryTimer == nil {
		session := c.session
		delay := rateRetryDelay(c.rateTries)
		c.rateTries++
		c.retryTimer = time.AfterFunc(delay, func() { c.retryRefusedFrames(session, transport) })
	}
}

// rateSettledLocked ends a refusal episode once nothing it refused is still held.
func (c *Client) rateSettledLocked() {
	if c.rateTries == 0 || c.retryTimer != nil {
		return
	}
	for _, d := range c.pending {
		if d.session == c.session && d.Counter < c.rateBefore {
			return
		}
	}
	c.rateTries, c.rateSince = 0, time.Time{}
}

func (c *Client) retryRefusedFrames(session *Session, transport Transport) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	if c.session != session {
		c.mu.Unlock()
		return
	}
	var frames []*Delivery
	for _, d := range c.pending {
		if !d.Queued && d.session == session && d.Counter < c.rateBefore && d.wire != nil {
			frames = append(frames, d)
		}
	}
	if c.rateRefusals > 0 && len(frames) > c.rateRefusals {
		// A recipient ACK can arrive later than the broker's refusal.
		c.retryTimer.Reset(queueFullWait)
		c.mu.Unlock()
		return
	}
	count, generation := c.rateRefusals, c.generation
	c.retryTimer = nil
	c.rateRefusals = 0
	if len(frames) == count && count > 0 && c.now().Sub(c.rateSince) >= time.Duration(rateGiveUpAfter.Load()) {
		for _, d := range frames {
			c.removePendingLocked(hexID(d.MessageID))
		}
		waited := c.now().Sub(c.rateSince).Round(time.Second)
		c.rateTries, c.rateSince = 0, time.Time{}
		c.mu.Unlock()
		c.recordEvent(fmt.Sprintf("rate limited: %d messages given up after %s", count, waited))
		return
	}
	c.mu.Unlock()
	if len(frames) != count {
		return
	}
	sort.Slice(frames, func(i, j int) bool { return frames[i].Counter < frames[j].Counter })
	for _, d := range frames {
		var err error
		if queue, ok := transport.(generational); ok {
			err = queue.SendFor(generation, d.wire)
		} else {
			err = transport.Send(d.wire)
		}
		if err != nil {
			c.recordEvent("rate limited frame retry failed")
			return
		}
	}
}

// RateLimited is how many nonfatal rate_limited answers came, by detail word.
func (c *Client) RateLimited() map[string]int64 { return c.rateCounts.snapshot() }

// resend encrypts a retained message again under the CURRENT session, which is what
// RESEND means after a reconnect: the same message id, new keys and a new counter.
func (c *Client) resend(messageID string, transport Transport) error {
	c.mu.Lock()
	delivery, ok := c.pending[messageID]
	c.mu.Unlock()
	if !ok {
		// Declined once; the broker drops the intent and tells the recipient (item 2wr).
		c.recordEvent("RESEND_DECLINED for a message no longer held: " + messageID[:min(8, len(messageID))])
		declined, err := Encode(FrameResendDeclined, IDOnlyFrame{PairingID: hexID(c.pairing.PairingID), MessageID: messageID})
		if err != nil {
			return err
		}
		return transport.Send(declined)
	}
	return c.replayDelivery(messageID, delivery, transport)
}

func (c *Client) replayDelivery(id string, delivery *Delivery, transport Transport) error {
	if delivery.liveOnly {
		c.mu.Lock()
		if c.pending[id] == delivery {
			c.removePendingLocked(id)
		}
		c.mu.Unlock()
		return nil
	}
	err := c.send(delivery.MessageID, delivery.Plaintext, transport, deliverySend{hold: delivery.hold, reply: delivery.reply, replay: delivery})
	return c.relayRefusedResend(id, delivery, err)
}

// relayRefusedResend is a retained unit of a waiting kind that the route, now the relay,
// will not carry (item 352): one sent by DeliverWhenDirect waits again for a direct route,
// any other is given up, as the request it answered is answered again when it is asked
// again. Any other error is returned unchanged.
func (c *Client) relayRefusedResend(id string, expected *Delivery, err error) error {
	if !errors.Is(err, ErrDirectRouteRequired) {
		return err
	}
	c.mu.Lock()
	delivery := c.pending[id]
	if delivery != expected {
		c.mu.Unlock()
		return nil
	}
	held := delivery.hold && c.held.add(heldUnit{plaintext: delivery.Plaintext})
	c.removePendingLocked(id)
	c.mu.Unlock()
	if held {
		c.recordEvent("a unit that waits for a direct route is held again; the route is the relay")
	} else {
		c.recordEvent("a unit that waits for a direct route was given up on the relay")
	}
	return nil
}

// resendDropped offers again, under the session just made and before anything new, each
// retained delivery whose frame was discarded with the last session.
func (c *Client) resendDropped(transport Transport) error {
	c.mu.Lock()
	ids := c.dropped
	c.dropped = nil
	c.mu.Unlock()
	for _, id := range ids {
		c.mu.Lock()
		delivery := c.pending[id]
		c.mu.Unlock()
		if delivery == nil {
			continue
		}
		if err := c.replayDelivery(id, delivery, transport); err != nil {
			return err
		}
	}
	return nil
}

// Resync is what an endpoint does after a broker restart: the volatile delivery intents
// are gone, so everything still retained is offered again under the live session.
func (c *Client) Resync(transport Transport) error {
	c.mu.Lock()
	ids := make([]string, 0, len(c.pending))
	for id := range c.pending {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	for _, id := range ids {
		if err := c.resend(id, transport); err != nil {
			return err
		}
	}
	return nil
}

// Pending reports how many messages are retained awaiting acknowledgement.
func (c *Client) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

func (c *Client) PendingBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pendingBytes
}

func (c *Client) removePendingLocked(id string) {
	if delivery := c.pending[id]; delivery != nil {
		c.pendingBytes -= len(delivery.Plaintext)
		delete(c.pending, id)
		c.room.Broadcast()
	}
	for index, pendingID := range c.pendingOrder {
		if pendingID == id {
			c.pendingOrder = append(c.pendingOrder[:index], c.pendingOrder[index+1:]...)
			return
		}
	}
}

func (c *Client) retainPendingLocked(delivery *Delivery) {
	id := hexID(delivery.MessageID)
	if current := c.pending[id]; current != nil {
		current.Counter, current.Epoch, current.session = delivery.Counter, delivery.Epoch, delivery.session
		current.Queued, current.wire = false, nil
		return
	}
	for c.pendingBytes+len(delivery.Plaintext) > maxPendingBytes || len(c.pending) >= maxPendingDeliveries {
		evicted := false
		for _, oldest := range c.pendingOrder {
			if candidate := c.pending[oldest]; candidate != nil && !candidate.Queued {
				c.rateRefusals = 0 // eviction removes evidence for correlating an unnumbered refusal
				c.removePendingLocked(oldest)
				evicted = true
				break
			}
		}
		if !evicted {
			return
		}
	}
	c.pending[id] = delivery
	c.pendingOrder = append(c.pendingOrder, id)
	c.pendingBytes += len(delivery.Plaintext)
}

var errOpeningUndeliverable = errors.New("broker: session opening recipient absent")

// errHandshakeAbandoned is a handshake that ran out of its bound. Only that handshake
// ended: the broker connection stays open and the next handshake starts on it (item 350).
var errHandshakeAbandoned = errors.New("broker: handshake abandoned")

// handshakeRefused is a handshake the peer's proof failed.
type handshakeRefused struct{ err error }

func (e *handshakeRefused) Error() string { return e.err.Error() }
func (e *handshakeRefused) Unwrap() error { return e.err }

// abandoned names a handshake that ran out of its bound; other errors pass through. wait
// says which answer did not come: "response" or "ready".
func (c *Client) abandoned(ctx, bounded context.Context, err error, wait, handshakeID string, bound time.Duration, started time.Time) error {
	if deadline, _ := bounded.Deadline(); ctx.Err() != nil || time.Now().Before(deadline) {
		return err
	}
	c.abandonedIDs[c.abandonedNext] = handshakeID
	c.abandonedNext = (c.abandonedNext + 1) % len(c.abandonedIDs)
	c.handshakeBound = min(bound*2, handshakeLimitMax)
	name := map[string]string{"response": "SESSION_RESPONSE", "ready": "SESSION_READY"}[wait]
	c.recordEvent("handshake abandoned: no " + name + " within " + bound.String() + "; the connection stays open")
	c.observe("link.handshake", map[string]any{"step": "peer", "elapsed_ms": max(int64(0), c.now().Sub(started).Milliseconds()), "outcome": "abandoned", "wait": wait})
	return fmt.Errorf("%w: no %s within %s", errHandshakeAbandoned, name, bound)
}

// lateHandshake says whether a session frame belongs to a handshake this connection
// abandoned; such a frame is ignored.
func (c *Client) lateHandshake(frame Frame) bool {
	if frame.Type != FrameSessionResp && frame.Type != FrameSessionReady {
		return false
	}
	var session SessionFrame
	if DecodeInto(frame.Payload, &session) != nil || session.HandshakeID == "" {
		return false
	}
	for _, id := range c.abandonedIDs {
		if id == session.HandshakeID {
			return true
		}
	}
	return false
}

// sendRefused follows a queue_full. The broker refuses only for a recipient with no
// session, so the refused frame's session is ending and it holds no intent for it: once
// this session's RESENDs have had queueFullWait to arrive, whatever is still retained
// under an earlier session is sent again, same message id, under this one (item 2wr).
func (c *Client) sendRefused(transport Transport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.queueRefused {
		return
	}
	c.queueRefused = false
	session := c.session
	go func() {
		<-c.wait(queueFullWait)
		c.mu.Lock()
		var refused []*Delivery
		for _, id := range c.pendingOrder {
			if delivery := c.pending[id]; delivery != nil && delivery.session != session && c.session == session {
				refused = append(refused, delivery)
			}
		}
		c.mu.Unlock()
		for _, delivery := range refused {
			if c.replayDelivery(hexID(delivery.MessageID), delivery, transport) != nil {
				return
			}
		}
	}()
}

func (c *Client) readHandshake(ctx context.Context, transport Transport, handshakeID string) (Frame, error) {
	for {
		frame, err := c.read(ctx, transport)
		if err == nil && c.lateHandshake(frame) {
			c.recordEvent("late frame of an abandoned handshake ignored")
			continue
		}
		if err == nil && (frame.Type == FramePushAccepted || frame.Type == FrameError) {
			if handled, answerErr := c.pushAnswer(frame); handled || answerErr != nil {
				if answerErr != nil {
					return Frame{}, answerErr
				}
				continue
			}
		}
		if err == nil && frame.Type == FrameError {
			var problem ErrorPayload
			if err := DecodeInto(frame.Payload, &problem); err != nil {
				return Frame{}, err
			}
			c.recordEvent("ERROR code=" + problem.Code + " detail=" + problem.Detail)
			if !problem.Fatal {
				if problem.Code == "queue_full" {
					c.mu.Lock()
					c.queueRefused = true
					c.mu.Unlock()
				}
				continue
			}
			return Frame{}, &Problem{Code: problem.Code, Detail: problem.Detail, Fatal: problem.Fatal}
		}
		if err == nil && frame.Type == FrameQueued {
			var queued IDOnlyFrame
			if err := DecodeInto(frame.Payload, &queued); err != nil {
				return Frame{}, err
			}
			if queued.MessageID == handshakeID && queued.RecipientKeyID == hexID(c.pairing.DeviceKeyID) {
				return Frame{}, errOpeningUndeliverable
			}
			c.mu.Lock()
			if delivery := c.pending[queued.MessageID]; delivery != nil {
				delivery.Queued = true
			}
			c.mu.Unlock()
			continue
		}
		// Item 2wq: frames of the session being replaced, and presence, arrive between
		// SESSION_INIT and SESSION_RESPONSE. A PEER is held for after the handshake; an
		// ACK or an expiry settles its delivery; a CIPHERTEXT of the old session is left
		// unacknowledged, so the broker resends it under the new one; a RESEND waits for
		// the RESEND the broker sends once the new session is ready.
		if err == nil && frame.Type == FramePeer {
			var peer peerPayload
			if err := DecodeInto(frame.Payload, &peer); err != nil {
				return Frame{}, err
			}
			if peer.Connected && c.peerRestarts && c.responseWait && time.Since(c.handshakeSent) >= peerRestartAge {
				c.heldPeer = nil
				return Frame{}, errPeerReconnected
			}
			c.heldPeer = &peer
			continue
		}
		if err == nil && (frame.Type == FrameAck || frame.Type == FrameExpired) {
			var settled IDOnlyFrame
			if err := DecodeInto(frame.Payload, &settled); err != nil {
				return Frame{}, err
			}
			if frame.Type == FrameAck {
				c.acknowledge(settled)
			} else {
				c.mu.Lock()
				c.removePendingLocked(settled.MessageID)
				c.mu.Unlock()
			}
			continue
		}
		if err == nil && (frame.Type == FrameCiphertext || frame.Type == FrameResend) {
			continue
		}
		if err == nil && frame.Type == frameDirectOpen {
			if route := asRoute(transport); route != nil && route.onLAN() {
				return Frame{}, errPeerReconnected // item 3ct: handshake again, on the LAN
			}
		}
		if err != nil || frame.Type != FramePing {
			return frame, err
		}
		if frame.Type == FramePing {
			var ping struct {
				Token string `json:"token"`
			}
			if err := DecodeInto(frame.Payload, &ping); err != nil {
				return Frame{}, err
			}
			pong, err := Encode(FramePong, ping)
			if err != nil {
				return Frame{}, err
			}
			if err := transport.Send(pong); err != nil {
				return Frame{}, err
			}
		}
	}
}

func (c *Client) pushAnswer(frame Frame) (bool, error) {
	answer := ""
	switch frame.Type {
	case FramePushAccepted:
		answer = "accepted"
	case FrameError:
		var problem ErrorPayload
		if err := DecodeInto(frame.Payload, &problem); err != nil {
			return true, err
		}
		if problem.Fatal {
			return false, nil
		}
		if problem.Code == "malformed" && problem.Detail == "recipient_no_token" {
			answer = "no_token"
		} else {
			answer = "refused"
		}
	default:
		return false, nil
	}
	c.mu.Lock()
	if c.pushLen == 0 {
		c.mu.Unlock()
		return false, nil
	}
	kind := c.pushes[c.pushHead]
	c.pushes[c.pushHead] = ""
	c.pushHead = (c.pushHead + 1) % maxPendingPushes
	c.pushLen--
	c.mu.Unlock()
	c.recordEvent("PUSH kind=" + kind + " answer=" + answer)
	return true, nil
}

func (c *Client) read(ctx context.Context, transport Transport) (Frame, error) {
	message, err := transport.Receive(ctx)
	if err != nil {
		return Frame{}, err
	}
	return Decode(message)
}
