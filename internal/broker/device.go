package broker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"harness/internal/direct"
	"slices"
	"strings"
	"sync"
	"time"
)

// THE DEVICE ROLE, beside the agent's Client (item 2wo). A phone's core is this and a
// binding: it pairs with a code, authenticates as "device", answers the agent's session
// handshake as the responder, and then sends and receives ciphertext with ACK and RESEND.
// Nothing outside this package builds a frame.

// maxDeviceInbox bounds the opened messages waiting for the received handler. The
// messages a device retains for RESEND are bounded at deliveryIntentLimit, the broker's
// intent bound, and Send waits for room (item 2wq).
const maxDeviceInbox = 256

// Keep more receipts than the sender can have outstanding. They survive a Noise
// session change on this link, including an ACK lost with the direct route.
const maxDeliveryReceipts = 1024

type deliveryReceipts struct {
	ids  map[string]bool
	keys [maxDeliveryReceipts]string
	next int
}

func (r *deliveryReceipts) contains(id string) bool { return r.ids[id] }

func (r *deliveryReceipts) add(id string) {
	if r.ids == nil {
		r.ids = make(map[string]bool, maxDeliveryReceipts)
	}
	delete(r.ids, r.keys[r.next])
	r.keys[r.next], r.ids[id] = id, true
	r.next = (r.next + 1) % len(r.keys)
}

// deliveryLifetime is the broker's: an intent or relayed message unacknowledged this long
// is dropped (agent_b_server internal/broker/server.go:47). A retained message older than
// this frees its slot even if the broker never says DELIVERY_EXPIRED (item 2wq).
const deliveryLifetime = 5 * time.Minute

// Counters are application frames: sent, received, re-encrypted on RESEND, and sent but
// not yet acknowledged.
type Counters struct{ Sent, Received, Resent, Unacknowledged int64 }

// DeviceClient is the phone's end of one pairing.
type DeviceClient struct {
	identity Identity
	agent    Pairing // the AGENT's keys, in the fields Pairing names for the far end
	slots    chan struct{}

	mu        sync.Mutex
	sendMu    sync.Mutex // keeps sealed frames on the wire in counter order
	now       func() time.Time
	link      Transport
	stop      context.CancelCauseFunc
	session   *Session
	counter   uint64
	pending   map[string]devicePending
	order     uint64
	counts    Counters
	pairing   *devicePairing // between BeginPair and ConfirmPair
	tickets   TicketService  // item 3da (pair_ticket.go)
	replaced  func(ReplacedPairing)
	client    string
	telemetry func(string, map[string]any)
	closed    func(error)
	stats     *deviceSessionStats
	removal   *deviceRemovalLink
	onRemoved func(string) error
	lastSeen  string

	// item 34d: the direct route (device_direct.go)
	directOn     bool
	directSTUN   string
	directNow    *deviceDirect
	routes       routeTally // under mu
	connecting   time.Time  // under mu; zero once a session has stated its time
	helloSent    bool
	seenAttempts map[string]bool
	routeChanged func(string)
	directLoop   bool // tests: loopback candidates only
	// tests (item 35s): a phone that accepts less, or that states no limit at all
	directAccept   int
	directUnstated bool
	lan            deviceLAN // item 3ct (device_lan.go)
	held           heldList  // item 352: units of a waiting kind, until a direct route is pinned

	// item 34z: a nonfatal rate_limited, as the agent handles it (rate_limit.go)
	rateRefusals int
	rateBefore   uint64
	rateTries    int
	rateSince    time.Time
	rateTimer    *time.Timer
	rateCounts   rateCounts
	// rateHold is set from a refusal until the refused frames are accepted: the broker
	// takes counters strictly in order and a refused frame did not spend its own, so a
	// frame sealed meanwhile is kept, not sent, and goes after them (item 35k)
	rateHold bool
}

type devicePending struct {
	order     uint64
	plaintext []byte
	sent      time.Time
	session   string // the one it was last sealed under
	delivery  *DeviceDelivery
	wire      []byte // the frame as last sent, for a rate_limited resend of the same bytes
	counter   uint64
	queued    bool // the broker answered QUEUED: it holds an intent, so it was not refused
	deferred  bool // sealed during a refusal and not sent yet (item 35k)
}

type devicePairing struct {
	link   Transport
	peerID string
	agent  Pairing
}

type deviceRemovalLink struct {
	connectionID string
	receipt      chan tombstoneReceipt
	waiting      bool // guarded by DeviceClient.mu
}

// NewDeviceClient builds one from a device identity and, when it is already paired, the
// pairing Pair returned last time; keeping both is the caller's business.
func NewDeviceClient(identity Identity, agent Pairing) *DeviceClient {
	return &DeviceClient{identity: identity, agent: agent, slots: make(chan struct{}, deliveryIntentLimit), now: time.Now, pending: map[string]devicePending{}}
}

// Pairing is what Pair learned: the pairing id and the agent's key id and public keys.
func (d *DeviceClient) Pairing() Pairing {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agent
}

func deviceRead(ctx context.Context, t Transport, want byte, into any) error {
	raw, err := t.Receive(ctx)
	if err != nil {
		return err
	}
	frame, err := Decode(raw)
	if err != nil {
		return err
	}
	if frame.Type == FrameError {
		var problem ErrorPayload
		_ = DecodeInto(frame.Payload, &problem)
		return &Problem{Code: problem.Code, Detail: problem.Detail, Fatal: problem.Fatal}
	}
	if frame.Type != want {
		return fmt.Errorf("broker: expected frame 0x%02x, got 0x%02x", want, frame.Type)
	}
	return DecodeInto(frame.Payload, into)
}

func deviceSend(t Transport, kind byte, payload any) error {
	frame, err := Encode(kind, payload)
	if err != nil {
		return err
	}
	return t.Send(frame)
}

// BeginPair sends the agent's code as the device's PAIR_BEGIN and returns the fingerprint
// the person compares with the one the agent shows; nothing is paired until ConfirmPair.
// agentSigning, when set, is the key a scanned pairing link carried, and a PC whose key
// differs is refused (item 2wq).
func (d *DeviceClient) BeginPair(ctx context.Context, dial Dialer, code string, agentSigning []byte) (string, error) {
	return d.beginPair(ctx, dial, code, agentSigning, nil)
}

// BeginPairLink completes a verified scan including ticket checks. A nonempty
// fingerprint requires manual comparison followed by ConfirmPair.
func (d *DeviceClient) BeginPairLink(ctx context.Context, dial Dialer, link string) (string, error) {
	code, key, err := ReadPairingLink(link)
	if err != nil {
		return "", err
	}
	scan, err := readScan(link)
	if err != nil {
		return "", err
	}
	return d.beginPair(ctx, dial, code, key, scan)
}

func (d *DeviceClient) beginPair(ctx context.Context, dial Dialer, code string, agentSigning []byte, scan *ScanSecret) (string, error) {
	d.endPairing()
	t, err := d.dialDevice(ctx, dial)
	if err != nil {
		return "", err
	}
	b64, id := base64.RawURLEncoding, d.identity
	owned := true
	defer func() {
		if owned {
			_ = t.Close(1000, "refused")
		}
	}()
	begin := map[string]string{"role": "device", "ed25519_public": b64.EncodeToString(id.SigningPublic()), "x25519_public": b64.EncodeToString(id.AgreementPublic()), "code": code}
	if scan != nil {
		begin["proof"] = scan.scheme()
	}
	if err := deviceSend(t, FramePairBegin, begin); err != nil {
		return "", err
	}
	var peer PairPeerPayload
	if err := deviceRead(ctx, t, FramePairPeer, &peer); err != nil {
		return "", err
	}
	pairingID, _ := hex.DecodeString(peer.PairingID)
	signing, _ := b64.DecodeString(peer.Ed25519)
	agreement, _ := b64.DecodeString(peer.X25519)
	keyID := KeyIDFor(signing, agreement)
	if hexID(keyID) != peer.PeerKeyID || len(pairingID) != 16 || hexID(pairingID) != peer.PairingID || len(signing) != 32 || len(agreement) != 32 {
		return "", errors.New("pairing: the peer key id does not match the peer keys")
	}
	if agentSigning != nil && !bytes.Equal(agentSigning, signing) {
		return "", errors.New("pairing: the PC's key is not the one scanned")
	}
	verified := false
	if scan != nil {
		hash := TranscriptHash(pairingID, signing, agreement, id.SigningPublic(), id.AgreementPublic())
		verified, err = scan.exchange(t, "device", "agent", peer.PairingID, hash, func() (Frame, error) {
			raw, err := t.Receive(ctx)
			if err != nil {
				return Frame{}, err
			}
			return Decode(raw)
		})
		if err != nil {
			return "", err
		}
	}
	owned = false
	d.mu.Lock()
	d.pairing = &devicePairing{link: t, peerID: peer.PairingID, agent: Pairing{PairingID: pairingID, DeviceKeyID: keyID, DeviceSigning: signing, DeviceAgreement: agreement}}
	d.mu.Unlock()
	if verified {
		return "", d.ConfirmPair(ctx)
	}
	return Fingerprint(signing, agreement, id.SigningPublic(), id.AgreementPublic()), nil
}

// ConfirmPair, once the person has said the fingerprints match, waits for the server's
// ticket for this pair, checks it, and only then sends PAIR_CONFIRM (item 3da). It keeps
// the pairing when the broker completes it. Without a good ticket the pairing ends with a
// *Problem whose Code is one of the Ticket reasons, and nothing is kept.
func (d *DeviceClient) ConfirmPair(ctx context.Context) error {
	d.mu.Lock()
	p := d.pairing
	d.mu.Unlock()
	if p == nil {
		return errors.New("pairing: nothing to confirm")
	}
	defer d.endPairing()
	id, a := d.identity, p.agent
	// The link is read during the wait too: a PC that leaves ends it at once.
	waiting, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var complete pairCompletePayload
	answered := make(chan error, 1)
	go func() {
		err := deviceRead(ctx, p.link, FramePairComplete, &complete)
		if err != nil {
			stop(err)
		}
		answered <- err
	}()
	d.mu.Lock()
	tickets := d.tickets
	d.mu.Unlock()
	replaces, err := tickets.check(waiting, id, "device", a.DeviceKeyID)
	if cause := context.Cause(waiting); cause != nil {
		return cause
	}
	if err != nil {
		return err
	}
	transcript := TranscriptHash(a.PairingID, a.DeviceSigning, a.DeviceAgreement, id.SigningPublic(), id.AgreementPublic())
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(id.SigningSeed), transcript)
	if err := deviceSend(p.link, FramePairConfirm, pairConfirmPayload{PairingID: p.peerID, TranscriptHash: hexID(transcript), Signature: base64.RawURLEncoding.EncodeToString(signature)}); err != nil {
		return err
	}
	if err := <-answered; err != nil {
		return err
	}
	if complete.PairingID != p.peerID {
		return errors.New("pairing: wrong completion id")
	}
	d.mu.Lock()
	d.agent = a
	d.lastSeen = ""
	d.mu.Unlock()
	for _, old := range replaces {
		d.tellReplaced(old)
	}
	return nil
}

// endPairing closes a pairing begun and not confirmed.
func (d *DeviceClient) endPairing() {
	d.mu.Lock()
	p := d.pairing
	d.pairing = nil
	d.mu.Unlock()
	if p != nil {
		_ = p.link.Close(1000, "paired")
	}
}

// OnClosed observes a terminal link error after cleanup. Close/context cancellation
// does not notify it. The callback runs outside the client mutex and should return promptly.
func (d *DeviceClient) OnClosed(closed func(error)) {
	d.mu.Lock()
	d.closed = closed
	d.mu.Unlock()
}

// OnPCRemoval opts in to PC_REMOVED notices. Apply the removal durably before
// returning nil. The callback runs on the receive loop, which sends the ACK
// after it returns. If applying fails, the broker can replay the notice.
func (d *DeviceClient) OnPCRemoval(apply func(keyID string) error) {
	d.mu.Lock()
	d.onRemoved = apply
	d.mu.Unlock()
}

// PeerLastSeen returns the latest timestamp the broker supplied for this pairing.
func (d *DeviceClient) PeerLastSeen() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastSeen
}

// TombstonePC removes this pairing on the current broker link and waits for
// its receipt. The PC itself may be offline.
func (d *DeviceClient) TombstonePC(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	t, removal, pair := d.link, d.removal, d.agent
	if t == nil || removal == nil || len(pair.PairingID) != 16 || removal.waiting {
		d.mu.Unlock()
		return errors.New("broker: PC removal needs a paired link with no removal in progress")
	}
	removal.waiting = true
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		removal.waiting = false
		d.mu.Unlock()
	}()
	pairID := hexID(pair.PairingID)
	if err := sendPCTombstone(t, d.identity, "device", "phone", pairID, removal.connectionID); err != nil {
		return err
	}
	select {
	case receipt, ok := <-removal.receipt:
		if !ok {
			return errors.New("broker: link closed before PC removal was confirmed")
		}
		if receipt.KeyID != hexID(pair.DeviceKeyID) || receipt.PairingID != pairID {
			return errors.New("broker confirmed a different PC removal")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Connect authenticates as the device and serves the link on its own goroutine until
// Close or the context ends. received is given each opened message, in order, on a
// goroutine of its own, so it may call Send (item 2wp); event gets one line per session
// change, "peer connected" or "peer gone" as the PC comes and goes (item 2wq), and
// "closed: <why>" when the link ends on its own.
func (d *DeviceClient) Connect(ctx context.Context, dial Dialer, received func([]byte), event func(string)) error {
	d.mu.Lock()
	pairID, canReceiveRemoval := d.agent.PairingID, d.onRemoved != nil
	d.connecting = d.now()
	d.mu.Unlock()
	if len(pairID) != 16 && (len(pairID) != 0 || !canReceiveRemoval) {
		return errors.New("broker: not paired")
	}
	ctx, stop := context.WithCancelCause(ctx)
	t, connectionID, background, err := d.open(ctx, dial, pairID)
	if err != nil {
		stop(nil)
		return err
	}
	removal := &deviceRemovalLink{connectionID: connectionID, receipt: make(chan tombstoneReceipt, 1)}
	d.mu.Lock()
	d.link, d.stop, d.removal = t, stop, removal
	d.mu.Unlock()
	if background != nil {
		go background()
	}
	event("ready")
	inbox := make(chan []byte, maxDeviceInbox)
	go func() {
		for plaintext := range inbox {
			if d.learnLAN(plaintext) {
				continue
			}
			received(plaintext)
		}
	}()
	go func() {
		serving, served := context.WithCancel(ctx)
		go d.watchPlan(serving, t)
		err := d.serve(ctx, t, inbox, event)
		served()
		close(removal.receipt)
		d.endDirect()
		close(inbox)
		_ = t.Close(1000, "done")
		d.mu.Lock()
		closed := d.closed
		var record map[string]any
		if d.link == t { // a Connect that came after this link ended keeps its own
			record = d.sessionRecordLocked(linkCloseReason(err, ctx))
			d.link, d.session, d.removal = nil, nil, nil
		}
		d.mu.Unlock()
		if record != nil {
			d.observeSession(record)
		}
		if ctx.Err() == nil {
			if closed != nil {
				closed(err)
			}
			event("closed: " + err.Error())
		}
	}()
	return nil
}

func (d *DeviceClient) authenticate(ctx context.Context, t Transport) (string, error) {
	b64, id := base64.RawURLEncoding, d.identity
	connectionID := make([]byte, 16)
	if _, err := rand.Read(connectionID); err != nil {
		return "", err
	}
	var challenge challengePayload
	var ready readyPayload
	d.mu.Lock()
	client, pcRemoval := d.client, d.onRemoved != nil
	d.mu.Unlock()
	conn := hexID(connectionID)
	err := deviceSend(t, FrameHello, helloPayload{Role: "device", Client: client, ConnectionID: conn, KeyID: hexID(id.KeyID()), Ed25519: b64.EncodeToString(id.SigningPublic()), X25519: b64.EncodeToString(id.AgreementPublic()), PCRemoval: pcRemoval})
	if err == nil {
		err = deviceRead(ctx, t, FrameChallenge, &challenge)
	}
	if err == nil {
		raw, _ := b64.DecodeString(challenge.Challenge)
		err = deviceSend(t, FrameAuth, authPayload{ConnectionID: challenge.ConnectionID, Signature: b64.EncodeToString(SignAuth(id, "device", connectionID, raw))})
	}
	if err == nil {
		err = deviceRead(ctx, t, FrameReady, &ready)
	}
	return conn, err
}

func (d *DeviceClient) serve(ctx context.Context, t Transport, inbox chan<- []byte, event func(string)) (serveErr error) {
	b64, p, me := base64.RawURLEncoding, d.Pairing(), d.identity.KeyID()
	route := asRoute(t)
	var accepted deliveryReceipts
	var opening *Session
	var openedAt time.Time
	ended := "pairing revoked"
	defer func() {
		if !openedAt.IsZero() && serveErr != nil {
			d.reportHandshake("peer", openedAt, serveErr)
		}
	}()
	for {
		raw, err := t.Receive(ctx)
		if err != nil {
			var lost *brokerLost
			if errors.As(err, &lost) && route.onLAN() && ctx.Err() == nil {
				go d.brokerUnderLAN(ctx, route, nil)
				continue // item 3ct: the LAN route does not need the broker
			}
			if route != nil && errors.Is(err, errRouteLost) && ctx.Err() == nil && (route.endpointMode() == routeRecovering || d.recoverDirect(route, event)) {
				continue
			}
			return err
		}
		frame, err := Decode(raw)
		if err != nil {
			return err
		}
		switch frame.Type {
		case FrameSessionInit, FrameSessionFinish:
			var in SessionFrame
			if err := DecodeInto(frame.Payload, &in); err != nil {
				return err
			}
			if in.PairingID != hexID(p.PairingID) {
				// item 3cq: a phone paired with two PCs has one broker connection, and the
				// other PC's handshake arrives here too; it is not this link's to answer
				continue
			}
			out, kind := SessionFrame{PairingID: in.PairingID, HandshakeID: in.HandshakeID, SenderKeyID: hexID(me), RecipientID: in.SenderKeyID}, byte(FrameSessionResp)
			if frame.Type == FrameSessionInit {
				if !openedAt.IsZero() {
					d.reportHandshake("peer", openedAt, errors.New("handshake replaced"))
				}
				handshake, _ := hex.DecodeString(in.HandshakeID)
				ephemeral := make([]byte, 32)
				if _, err := rand.Read(ephemeral); err != nil {
					return err
				}
				m1, _ := b64.DecodeString(in.Noise)
				signature, _ := b64.DecodeString(in.Signature)
				var m2 []byte
				openedAt = d.now()
				if opening, err = NewResponder(d.identity, SessionPrologue(p.PairingID, handshake, p.DeviceKeyID, me), ephemeral); err == nil {
					if err = opening.ReadInit(m1, p.DeviceSigning, signature); err == nil {
						m2, err = opening.WriteResponse()
					}
				}
				if err != nil {
					return err
				}
				if route != nil && route.fromRelay && route.Pinned() {
					d.recoverDirect(route, event)
				}
				out.Noise, out.Signature = b64.EncodeToString(m2), b64.EncodeToString(opening.ConfirmSignature())
			} else {
				if opening == nil {
					return errors.New("broker: SESSION_FINISH without SESSION_INIT")
				}
				finish, _ := b64.DecodeString(in.Confirmation)
				if err := opening.OpenFinish(finish, p.DeviceSigning); err != nil {
					return err
				}
				sealed, err := opening.SealReady()
				if err != nil {
					return err
				}
				// SESSION_READY is queued before the session is published, so no Send can
				// put a CIPHERTEXT ahead of it (item 2wp).
				out.SessionID, out.Confirmation = opening.SessionID(), b64.EncodeToString(sealed)
				recovering := route != nil && route.endpointMode() == routeRecovering
				if err := d.readySession(t, route, out, opening, ctx, recovering); err != nil {
					return err
				}
				// item 34d: a handshake that came on the direct channel pins the route;
				// one on the relay is where the device offers to go direct
				if route := asRoute(t); route != nil && route.endpointMode() == routePinning {
					d.directPinned(t)
				} else {
					d.sayHello(ctx, t)
				}
				opening = nil
				openedAt = time.Time{}
				if !recovering {
					event("session " + out.SessionID[:8])
				}
				continue
			}
			if err := deviceSend(t, kind, out); err != nil {
				return err
			}
		case FrameCiphertext:
			var in CiphertextFrame
			if err := DecodeInto(frame.Payload, &in); err != nil {
				return err
			}
			d.mu.Lock()
			s := d.session
			d.mu.Unlock()
			if s == nil || in.SessionID != s.SessionID() {
				return fmt.Errorf("broker: wrong_session %s", in.SessionID)
			}
			sessionID, _ := hex.DecodeString(in.SessionID)
			messageID, _ := hex.DecodeString(in.MessageID)
			sealed, _ := b64.DecodeString(in.Ciphertext)
			plaintext, err := s.OpenMessage(TransportAAD(p.PairingID, sessionID, in.Epoch, DirectionAgentToDevice, p.DeviceKeyID, me, messageID, in.Counter), sealed)
			if err != nil {
				return err
			}
			// The reader never waits on the handler: a message that finds the queue
			d.mu.Lock()
			if d.stats != nil {
				d.stats.received++
			}
			d.mu.Unlock()
			// full is not acknowledged, so the broker keeps it in flight, and the link
			// ends saying so.
			if !accepted.contains(in.MessageID) {
				select {
				case inbox <- plaintext:
					accepted.add(in.MessageID)
				default:
					return fmt.Errorf("broker: %d received messages not yet handled", maxDeviceInbox)
				}
			}
			if err := deviceSend(t, FrameAck, IDOnlyFrame{PairingID: in.PairingID, SessionID: in.SessionID, MessageID: in.MessageID}); err != nil {
				return err
			}
			d.mu.Lock()
			d.counts.Received++
			if d.stats != nil {
				d.stats.receivedAcked++
			}
			d.mu.Unlock()
		case FrameAck, FrameExpired, FrameResend, FrameQueued:
			var in IDOnlyFrame
			if err := DecodeInto(frame.Payload, &in); err != nil {
				return err
			}
			d.mu.Lock()
			retained, held := d.pending[in.MessageID]
			if held && (frame.Type == FrameAck || frame.Type == FrameExpired) {
				outcome := "expired"
				if frame.Type == FrameAck {
					outcome = "delivered"
					d.ackLocked(in.MessageID)
				}
				d.endLocked(in.MessageID, outcome)
				d.rateSettledLocked()
			}
			if held && frame.Type == FrameQueued {
				retained.queued = true
				d.pending[in.MessageID] = retained
			}
			release := d.rateHold && held && frame.Type != FrameResend
			d.mu.Unlock()
			if release {
				go d.releaseDeferred(t)
			}
			if frame.Type == FrameResend && held {
				messageID, _ := hex.DecodeString(in.MessageID)
				if err := d.seal(t, messageID, retained.plaintext, true); err != nil {
					return err
				}
			} else if frame.Type == FrameResend {
				// Declined once, as the document says (item 2wr).
				if err := deviceSend(t, FrameResendDeclined, IDOnlyFrame{PairingID: hexID(p.PairingID), MessageID: in.MessageID}); err != nil {
					return err
				}
			}
		case FramePeer:
			var peer peerPayload
			if err := DecodeInto(frame.Payload, &peer); err != nil {
				return err
			}
			if peer.PairingID != hexID(p.PairingID) {
				continue // the phone's other PC (item 3cq)
			}
			d.mu.Lock()
			if d.link == t && peer.LastSeen != "" && peer.PairingID == hexID(d.agent.PairingID) {
				d.lastSeen = peer.LastSeen
			}
			d.mu.Unlock()
			event(map[bool]string{true: "peer connected", false: "peer gone"}[peer.Connected])
		case FramePCRemoved:
			if err := d.applyPCRemoval(t, frame.Payload); err != nil {
				return err
			}
		case FramePCTombstoned:
			var receipt tombstoneReceipt
			if err := DecodeInto(frame.Payload, &receipt); err != nil {
				return err
			}
			d.mu.Lock()
			removal := d.removal
			waiting := d.link == t && removal != nil && removal.waiting
			d.mu.Unlock()
			if !waiting {
				continue
			}
			select {
			case removal.receipt <- receipt:
			default:
			}
		case FramePing:
			var ping struct {
				Token string `json:"token"`
			}
			if err := DecodeInto(frame.Payload, &ping); err != nil {
				return err
			}
			if err := deviceSend(t, FramePong, ping); err != nil {
				return err
			}
			d.mu.Lock()
			d.expireLocked()
			d.mu.Unlock()
			// The device never waits on a handshake, but an opening the agent left is
			// dropped at the agent's longest bound (item 2wr; item 350 lets the agent's
			// next attempt on one connection wait up to handshakeLimitMax).
			if opening != nil && d.now().Sub(openedAt) >= handshakeLimitMax {
				d.reportHandshake("peer", openedAt, context.DeadlineExceeded)
				opening = nil
				openedAt = time.Time{}
				event("handshake abandoned")
			}
		case FrameAccountChanged:
			continue
		case FrameRevoked:
			var revoked revokePayload
			if err := DecodeInto(frame.Payload, &revoked); err != nil {
				return err
			}
			own := revoked.PairingID == hexID(p.PairingID)
			if ended == PairingReplaced {
				old := ReplacedPairing{PairingID: revoked.PairingID}
				if own {
					old.PeerKeyID = hexID(p.DeviceKeyID)
					d.mu.Lock()
					if bytes.Equal(d.agent.PairingID, p.PairingID) {
						d.agent = Pairing{}
					}
					d.mu.Unlock()
				}
				d.tellReplaced(old)
			}
			if !own {
				ended = "pairing revoked"
				continue // the phone's other PC (item 3cq)
			}
			return &Problem{Code: "revoked", Detail: ended, Fatal: true}
		case FrameError:
			var in ErrorPayload
			_ = DecodeInto(frame.Payload, &in)
			if in.Fatal {
				event("error " + in.Code + " " + in.Detail)
				return &Problem{Code: in.Code, Detail: in.Detail, Fatal: true}
			}
			if in.Code == "rate_limited" {
				// item 34z: the refused frame is sent again, never dropped
				event("error rate_limited " + d.rateCounts.add(in.Detail))
				d.retryRateLimited(t)
				continue
			}
			if in.Code == PairingReplaced {
				ended = PairingReplaced // the REVOKED behind this notice
			}
			event("error " + in.Code + " " + in.Detail)
		case direct.FrameOffer, direct.FrameAnswer, direct.FrameCandidate, direct.FrameEnd, direct.FrameRefused:
			if err := d.directFrame(ctx, t, frame); err != nil {
				return err
			}
		case frameDirectOpen:
			// the agent runs the Noise session on the channel; nothing to do here
		default:
			return fmt.Errorf("broker: unexpected frame 0x%02x", frame.Type)
		}
	}
}

func (d *DeviceClient) applyPCRemoval(t Transport, payload []byte) error {
	var notice struct {
		KeyID string `json:"key_id"`
	}
	if err := DecodeInto(payload, &notice); err != nil {
		return err
	}
	key, err := hex.DecodeString(notice.KeyID)
	if err != nil || len(key) != 16 || hexID(key) != notice.KeyID {
		return errors.New("broker: invalid PC removal key ID")
	}
	d.mu.Lock()
	apply := d.onRemoved
	d.mu.Unlock()
	if apply == nil {
		return nil
	}
	if err := apply(notice.KeyID); err != nil {
		return fmt.Errorf("broker: apply PC removal: %w", err)
	}
	return deviceSend(t, FramePCRemovedAck, notice)
}

func (d *DeviceClient) readySession(t Transport, route *routeTransport, ready SessionFrame, session *Session, ctx context.Context, recovering bool) error {
	if recovering {
		d.sendMu.Lock()
		defer d.sendMu.Unlock()
	}
	if err := deviceSend(t, FrameSessionReady, ready); err != nil {
		return err
	}
	d.mu.Lock()
	var record map[string]any
	if !recovering {
		record = d.sessionRecordLocked("replaced")
		d.stats = &deviceSessionStats{ctx: ctx, started: d.now(), sentAt: make(map[string]time.Time)}
	} else {
		d.seenAttempts = nil
		d.rateRefusals, d.rateTries, d.rateSince = 0, 0, time.Time{}
		if d.rateTimer != nil {
			d.rateTimer.Stop()
			d.rateTimer = nil
		}
	}
	d.session, d.counter, d.rateHold = session, 1, false // SESSION_READY spent counter zero
	if recovering || d.directNow == nil {
		d.routes.add(RouteRelay, d.connectTookLocked())
	}
	d.mu.Unlock()
	if record != nil {
		d.observeSession(record)
	}
	if recovering {
		return d.replayOnRelay(route, t)
	}
	go d.resendStale(ctx, t, session)
	return nil
}

// RegisterPush registers this device's own push token with the broker (item 2ww), on
// the live link after READY: "apns" takes the 64-hex token and sends no provider, as
// the iPhone's registration does; "fcm" takes 1-512 of [A-Za-z0-9_:-], as the broker
// checks it. It is sent once. A refusal arrives as an "error" event; sending again is
// the caller's choice.
func (d *DeviceClient) RegisterPush(provider, token string) error {
	payload := pushRegisterPayload{PairingID: hexID(d.Pairing().PairingID), DeviceToken: token}
	switch provider {
	case "apns":
		if _, err := hex.DecodeString(token); err != nil || len(token) != 64 {
			return errors.New("push register: an APNs token is 64 hex characters")
		}
		payload.DeviceToken = strings.ToLower(token)
	case "fcm":
		if !validFCMPushIdentifier(token) {
			return errors.New("push register: an FCM token is 1-512 of A-Z a-z 0-9 _ : -")
		}
		payload.Provider = provider
	default:
		return fmt.Errorf("push register: provider %q is not apns or fcm", provider)
	}
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	t := d.link
	d.mu.Unlock()
	if t == nil {
		return errors.New("broker: no link")
	}
	return d.sendPush(t, payload)
}

// RegisterPushFID registers this device's Firebase Installation ID. The broker
// accepts the same bounded character set as an FCM registration token, but the
// two values occupy different wire fields.
func (d *DeviceClient) RegisterPushFID(fid string) error {
	if !validFCMPushIdentifier(fid) {
		return errors.New("push register: a Firebase Installation ID is 1-512 of A-Z a-z 0-9 _ : -")
	}
	payload := pushRegisterPayload{PairingID: hexID(d.Pairing().PairingID), Provider: "fcm", FID: fid}
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	t := d.link
	d.mu.Unlock()
	if t == nil {
		return errors.New("broker: no link")
	}
	return d.sendPush(t, payload)
}

func validFCMPushIdentifier(value string) bool {
	if len(value) < 1 || len(value) > 512 {
		return false
	}
	for _, r := range value {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == ':' || r == '-') {
			return false
		}
	}
	return true
}

// Send seals one message to the agent and retains it until its ACK. With
// deliveryIntentLimit unacknowledged it waits for room, or for the context to end.
func (d *DeviceClient) Send(ctx context.Context, plaintext []byte) error {
	_, err := d.SendWithHandle(ctx, plaintext)
	return err
}

// SendWithHandle is Send with a delivery handle. A non-nil handle means the
// message was retained, even if the first wire write returned an error. An
// expired outcome also covers the existing five-minute local expiry fallback.
//
// A unit of a kind docs/direct-transport-v1.md § 7.1 keeps off the relay (WaitsForDirect)
// is never sent on the relay (item 352): while the route is the relay it is held and the
// error is ErrDirectRouteRequired, with a handle that ends when it is delivered — it
// starts by itself when a direct route is pinned, in this transport session or a later
// one. A nil handle with that error means the held list was full and nothing was kept.
func (d *DeviceClient) SendWithHandle(ctx context.Context, plaintext []byte) (*DeviceDelivery, error) {
	d.waitRoute(ctx) // item 34d: units wait until the route is selected
	if WaitsForDirect(plaintext) {
		d.mu.Lock()
		if d.held.busy() || !d.pinnedLocked() {
			h := &DeviceDelivery{id: "held", done: make(chan struct{})}
			if messageID := make([]byte, 16); readRandom(messageID) == nil {
				h.id = hexID(messageID)
			}
			added := d.held.add(heldUnit{plaintext: append([]byte(nil), plaintext...), handle: h})
			d.mu.Unlock()
			if !added {
				return nil, errHeldFull
			}
			return h, ErrDirectRouteRequired
		}
		d.mu.Unlock()
	}
	return d.sendWithHandle(ctx, plaintext)
}

// sendNow sends without waiting for the route (direct.hello itself).
func (d *DeviceClient) sendNow(ctx context.Context, plaintext []byte) error {
	_, err := d.sendWithHandle(ctx, plaintext)
	return err
}

func readRandom(into []byte) error { _, err := rand.Read(into); return err }

func (d *DeviceClient) sendWithHandle(ctx context.Context, plaintext []byte) (*DeviceDelivery, error) {
	return d.sendHandle(ctx, plaintext, nil)
}

// sendHandle sends under a given handle (a held unit's) or a new one.
func (d *DeviceClient) sendHandle(ctx context.Context, plaintext []byte, given *DeviceDelivery) (*DeviceDelivery, error) {
	select {
	case d.slots <- struct{}{}:
	default:
		d.mu.Lock()
		d.expireLocked()
		d.mu.Unlock()
		select {
		case d.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	d.mu.Lock()
	t := d.link
	d.mu.Unlock()
	messageID := make([]byte, 16)
	_, err := rand.Read(messageID)
	h := given
	if h == nil {
		h = &DeviceDelivery{id: hexID(messageID), done: make(chan struct{})}
	} else if raw, bad := hex.DecodeString(h.id); bad == nil && len(raw) == 16 {
		messageID = raw
	}
	if err == nil && t == nil {
		err = errors.New("broker: no link")
	}
	if err == nil {
		err = d.seal(t, messageID, append([]byte(nil), plaintext...), false, h)
	}
	if err != nil {
		d.mu.Lock()
		if _, held := d.pending[hexID(messageID)]; !held && h.Outcome() == "" {
			<-d.slots
			if given == nil {
				h = nil
			}
		}
		d.mu.Unlock()
	}
	return h, err
}

func (d *DeviceClient) seal(t Transport, messageID, plaintext []byte, resend bool, handles ...*DeviceDelivery) error {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	return d.sealLocked(t, messageID, plaintext, resend, handles...)
}

func (d *DeviceClient) sealLocked(t Transport, messageID, plaintext []byte, resend bool, handles ...*DeviceDelivery) error {
	if WaitsForDirect(plaintext) && d.Route() == RouteRelay {
		return ErrDirectRouteRequired // item 352: never sealed for the relay
	}
	d.mu.Lock()
	if resend {
		if _, held := d.pending[hexID(messageID)]; !held {
			d.mu.Unlock()
			return nil
		}
	}
	s, counter, p, me := d.session, d.counter, d.agent, d.identity.KeyID()
	if s != nil {
		d.counter++
	}
	d.mu.Unlock()
	if s == nil {
		return errors.New("broker: no session")
	}
	sessionID, _ := hex.DecodeString(s.SessionID())
	sealed, err := s.SealMessage(TransportAAD(p.PairingID, sessionID, 0, DirectionDeviceToAgent, me, p.DeviceKeyID, messageID, counter), plaintext)
	if err != nil {
		return err
	}
	frame := CiphertextFrame{PairingID: hexID(p.PairingID), SessionID: s.SessionID(), MessageID: hexID(messageID), SenderKeyID: hexID(me), RecipientKeyID: hexID(p.DeviceKeyID), Counter: counter, PlaintextBytes: len(plaintext), Ciphertext: base64.RawURLEncoding.EncodeToString(sealed)}
	wire, err := Encode(FrameCiphertext, frame)
	if err != nil {
		return err
	}
	d.mu.Lock()
	if resend {
		if _, held := d.pending[frame.MessageID]; !held {
			d.mu.Unlock()
			return nil
		}
	}
	if retained, held := d.pending[frame.MessageID]; held {
		retained.plaintext, retained.session, retained.wire, retained.counter, retained.queued = plaintext, frame.SessionID, wire, counter, false
		retained.deferred = d.rateHold && !resend
		d.pending[frame.MessageID] = retained
	} else {
		var h *DeviceDelivery
		if len(handles) > 0 {
			h = handles[0]
		}
		d.order++
		d.pending[frame.MessageID] = devicePending{order: d.order, plaintext: plaintext, sent: d.now(), session: frame.SessionID, delivery: h, wire: wire, counter: counter, deferred: d.rateHold && !resend}
	}
	if d.rateHold && !resend {
		// item 35k: sent behind the refused frames, by releaseDeferred
		d.mu.Unlock()
		return nil
	}
	if d.stats != nil {
		d.stats.sent++
		d.stats.sentAt[frame.MessageID] = d.now()
	}
	if resend {
		d.counts.Resent++
	} else {
		d.counts.Sent++
	}
	d.mu.Unlock()
	return t.Send(wire)
}

// retryRateLimited is the agent's rule on the device (item 34z): the broker refused a
// frame of this session before its counter was spent; once every frame still held from
// before the refusal has been refused, the same bytes go again after a pause that doubles
// while the refusal repeats, and past rateGiveUpAfter they end with the outcome
// rate_limited.
func (d *DeviceClient) retryRateLimited(t Transport) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == nil || len(d.pending) == 0 {
		return
	}
	d.rateRefusals = min(d.rateRefusals+1, deliveryIntentLimit+1)
	d.rateHold = true
	d.rateBefore = d.counter
	if d.rateSince.IsZero() {
		d.rateSince = d.now()
	}
	if d.rateTimer == nil {
		session := d.session
		delay := rateRetryDelay(d.rateTries)
		d.rateTries++
		d.rateTimer = time.AfterFunc(delay, func() { d.retryRefused(session, t) })
	}
}

func (d *DeviceClient) retryRefused(session *Session, t Transport) {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	if d.session != session {
		d.rateTimer, d.rateRefusals, d.rateTries, d.rateSince = nil, 0, 0, time.Time{}
		d.mu.Unlock()
		return
	}
	type refused struct {
		id      string
		wire    []byte
		counter uint64
	}
	var frames []refused
	for id, held := range d.pending {
		if !held.queued && !held.deferred && held.session == session.SessionID() && held.counter < d.rateBefore && held.wire != nil {
			frames = append(frames, refused{id, held.wire, held.counter})
		}
	}
	if d.rateRefusals > 0 && len(frames) > d.rateRefusals {
		// the far end's ACK can come after the broker's refusal
		d.rateTimer.Reset(queueFullWait)
		d.mu.Unlock()
		return
	}
	count := d.rateRefusals
	d.rateTimer, d.rateRefusals = nil, 0
	if len(frames) == count && count > 0 && d.now().Sub(d.rateSince) >= time.Duration(rateGiveUpAfter.Load()) {
		for _, frame := range frames {
			d.endLocked(frame.id, "rate_limited")
		}
		d.rateTries, d.rateSince = 0, time.Time{}
		d.mu.Unlock()
		go d.releaseDeferred(t)
		return
	}
	d.mu.Unlock()
	if len(frames) != count {
		return
	}
	slices.SortFunc(frames, func(a, b refused) int { return cmp.Compare(a.counter, b.counter) })
	for _, frame := range frames {
		if t.Send(frame.wire) != nil {
			return
		}
	}
}

// rateSettledLocked ends a refusal episode once nothing it refused is still held.
func (d *DeviceClient) rateSettledLocked() {
	if d.rateTries == 0 || d.rateTimer != nil || d.session == nil {
		return
	}
	for _, held := range d.pending {
		if !held.deferred && held.session == d.session.SessionID() && held.counter < d.rateBefore {
			return
		}
	}
	d.rateTries, d.rateSince = 0, time.Time{}
}

// releaseDeferred sends, in counter order, the frames sealed during a refusal, once no
// refused frame of the session is still waiting to be accepted (ACKed, QUEUED or given
// up). The send lock is held throughout, so nothing sealed later goes ahead of them.
func (d *DeviceClient) releaseDeferred(t Transport) {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	if !d.rateHold || d.session == nil || d.rateTimer != nil {
		d.mu.Unlock()
		return
	}
	session := d.session.SessionID()
	type kept struct {
		id      string
		wire    []byte
		counter uint64
	}
	var frames []kept
	for id, held := range d.pending {
		if held.session != session {
			continue
		}
		if !held.deferred && !held.queued && held.counter < d.rateBefore {
			d.mu.Unlock() // a refused frame is not accepted yet
			return
		}
		if held.deferred {
			frames = append(frames, kept{id, held.wire, held.counter})
		}
	}
	for _, frame := range frames {
		held := d.pending[frame.id]
		held.deferred = false
		d.pending[frame.id] = held
	}
	d.rateHold = false
	d.mu.Unlock()
	slices.SortFunc(frames, func(a, b kept) int { return cmp.Compare(a.counter, b.counter) })
	for _, frame := range frames {
		if t.Send(frame.wire) != nil {
			return
		}
	}
}

// RateLimited is how many nonfatal rate_limited answers came, by detail word: the
// phone's own telemetry carries it as link.health's rate_limited (item 34z).
func (d *DeviceClient) RateLimited() map[string]int64 { return d.rateCounts.snapshot() }

// resendStale follows the agent's rule (item 2wr) on the device (item 2wv): once a new
// session's RESENDs have had queueFullWait to arrive, whatever is still retained under
// an earlier session is sealed again, same message id, oldest first, under this one.
func (d *DeviceClient) resendStale(ctx context.Context, t Transport, s *Session) {
	select {
	case <-time.After(queueFullWait):
	case <-ctx.Done():
		return
	}
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	type stale struct {
		id        string
		plaintext []byte
		sent      time.Time
	}
	var resend []stale
	d.mu.Lock()
	if d.session == s {
		for id, retained := range d.pending {
			if retained.session != s.SessionID() {
				resend = append(resend, stale{id, retained.plaintext, retained.sent})
			}
		}
	}
	d.mu.Unlock()
	slices.SortFunc(resend, func(a, b stale) int { return a.sent.Compare(b.sent) })
	for _, message := range resend {
		messageID, _ := hex.DecodeString(message.id)
		err := d.sealLocked(t, messageID, message.plaintext, true)
		if errors.Is(err, ErrDirectRouteRequired) {
			d.holdAgain(message.id)
			continue
		}
		if err != nil {
			return
		}
	}
}

// holdAgain moves a retained unit of a waiting kind back to the held list when the route
// it would be resent on is the relay (item 352); its handle stays open. A full held list
// ends it as dropped.
func (d *DeviceClient) holdAgain(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	retained, ok := d.pending[id]
	if !ok {
		return
	}
	if retained.delivery == nil {
		retained.delivery = &DeviceDelivery{id: id, done: make(chan struct{})}
	}
	if !d.held.add(heldUnit{plaintext: retained.plaintext, handle: retained.delivery}) {
		d.endLocked(id, "dropped")
		return
	}
	delete(d.pending, id)
	if d.stats != nil {
		delete(d.stats.sentAt, id)
	}
	<-d.slots
}

// expireLocked frees what the broker has dropped by its own lifetime without saying so.
func (d *DeviceClient) expireLocked() {
	for id, retained := range d.pending {
		if d.now().Sub(retained.sent) >= deliveryLifetime {
			d.endLocked(id, "expired")
		}
	}
}

// Counters is a snapshot; Unacknowledged is what is retained for RESEND.
func (d *DeviceClient) Counters() Counters {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.counts
	out.Unacknowledged = int64(len(d.pending))
	return out
}

// Close ends the link. The pairing stays.
func (d *DeviceClient) Close() { d.CloseWithReason("") }

// CloseWithReason ends the current device link with a fixed link.session close
// word. A caller cancelling Connect's parent context should pass CloseReason
// to its CancelCauseFunc at the point that it cancels the attempt.
func (d *DeviceClient) CloseWithReason(reason string) {
	d.mu.Lock()
	t, stop := d.link, d.stop
	d.mu.Unlock()
	if stop != nil {
		stop(CloseReason(reason))
	}
	if t != nil {
		_ = t.Close(1000, "closed")
	}
}
