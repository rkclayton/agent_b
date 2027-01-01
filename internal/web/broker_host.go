package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"harness/internal/broker"
	"harness/internal/credential"
	"harness/internal/failure"
)

// the running broker client, and the three things Settings
// asks it to do. Nothing here starts unless broker.url is set.
//
// The identity and completed pairing are separate named user-scoped DPAPI blobs under
// the data root. They never enter configuration, events, logs, prompts, or tool results.

const brokerBlobVersion = 1

type storedBrokerIdentity struct {
	Version     int    `json:"version"`
	SigningSeed []byte `json:"signing_seed"`
	Agreement   []byte `json:"agreement"`
}

type storedBrokerPairing struct {
	LANAdvice       string   `json:"lan_advice,omitempty"`
	AccountLinked   bool     `json:"account_linked,omitempty"`
	Version         int      `json:"version"`
	PairingID       []byte   `json:"pairing_id,omitempty"`
	DeviceKeyID     []byte   `json:"device_key_id,omitempty"`
	DeviceSigning   []byte   `json:"device_signing,omitempty"`
	DeviceAgreement []byte   `json:"device_agreement,omitempty"`
	PendingRemovals []string `json:"pending_removals,omitempty"`
}

// BrokerClient is the live host Settings talks to.
type BrokerClient struct {
	account           accountClient
	providers         providerAnswers
	lan               brokerLAN // item 3ct
	accountJoin       chan struct{}
	accountRelayUntil time.Time
	openChat          *phoneStreamState
	install           *broker.InstallSocket
	identity          broker.Identity
	dial              broker.Dialer
	stun              string // item 34d: the broker host's STUN service, host:3478
	client            *broker.Client
	identityStore     *credential.Store
	pairingStore      *credential.Store
	removals          pairingRemovals
	pairingLog        string
	phoneBudget       phoneLogBudget
	logMu             sync.Mutex

	mu             sync.Mutex
	offer          *broker.PairingOffer
	pairing        *broker.Pairing
	step           *pairingStep  // the fingerprints on the card, until he answers them
	ended          string        // why the last pairing ended, for the card
	phoneWait      time.Duration // how long a confirmed pairing waits for the phone
	status         broker.Status
	device         string
	lastRefusal    string
	lastPushAnswer string
	pushAnswer     chan string
	notifyMu       sync.Mutex
	// the pairing runs until it succeeds or the operator cancels. cancel is
	// closed by CancelPairing and is the only thing besides success that ends it.
	cancel     chan struct{}
	hiddenCode chan struct{}
	// the server whose handlers answer the phone, and the paired session's stop.
	server        *Server
	stopSession   context.CancelFunc
	sessionDone   <-chan struct{}
	sessionEpoch  uint64
	mirrorPending map[string]chan appResponseUnit
}

const mirrorTakeTimeout = 15 * time.Second

func (c *BrokerClient) RequestMirrorTake(ctx context.Context, chatID string, afterSeq int) error {
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return err
	}
	id := hex.EncodeToString(idBytes)
	body, _ := json.Marshal(map[string]any{"chat_id": chatID, "after_seq": afterSeq})
	unit, _ := json.Marshal(appRequestUnit{V: 1, Kind: "request", ID: id, Route: "chat.mirror.take", Body: body})
	answer := make(chan appResponseUnit, 1)
	c.mu.Lock()
	if c.client == nil {
		c.mu.Unlock()
		return errors.New("the phone is not connected")
	}
	if c.mirrorPending == nil {
		c.mirrorPending = map[string]chan appResponseUnit{}
	}
	c.mirrorPending[id] = answer
	client := c.client
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.mirrorPending, id); c.mu.Unlock() }()
	if err := client.Deliver(unit); err != nil {
		return err
	}
	return waitForMirrorTake(ctx, answer, mirrorTakeTimeout)
}

func waitForMirrorTake(ctx context.Context, answer <-chan appResponseUnit, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case response := <-answer:
		if response.Status != http.StatusOK {
			return fmt.Errorf("phone refused ownership: %s", response.Body)
		}
		return nil
	case <-timer.C:
		return errors.New("the phone did not answer within 15 seconds")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *BrokerClient) deliverMirrorResponse(unit []byte) bool {
	var response appResponseUnit
	if json.Unmarshal(unit, &response) != nil || response.Kind != "response" || response.ID == "" {
		return false
	}
	c.mu.Lock()
	waiting := c.mirrorPending[response.ID]
	c.mu.Unlock()
	if waiting != nil {
		select {
		case waiting <- response:
		default:
		}
	}
	return true
}

// NewBrokerClient loads or creates this install's identity and prepares to dial. The
// optional data root is omitted only by isolated tests that need an ephemeral identity.
func NewBrokerClient(address string, dataRoot ...string) (*BrokerClient, error) {
	client := &BrokerClient{dial: broker.Dial(address), stun: stunAddress(address), status: broker.Status{State: "not paired"}}
	client.account.base = accountBase(address)
	if len(dataRoot) > 1 {
		return nil, errors.New("one broker data root is allowed")
	}
	if len(dataRoot) == 1 {
		client.pairingLog = filepath.Join(dataRoot[0], "logs", "pairing.log")
		identityStore, err := credential.NewPairingStore(dataRoot[0], "broker-identity")
		if err != nil {
			return nil, err
		}
		pairingStore, err := credential.NewPairingStore(dataRoot[0], "broker-pairing")
		if err != nil {
			return nil, err
		}
		client.identityStore, client.pairingStore = identityStore, pairingStore
		identity, err := loadBrokerIdentity(identityStore)
		if err != nil {
			return nil, err
		}
		client.identity = identity
		if err := client.configureDesktopTrust(dataRoot[0]); err != nil {
			return nil, err
		}
		if store, err := credential.NewNamed(dataRoot[0], "broker-account"); err == nil {
			client.account.store = store
			if raw, err := store.Read(); err == nil {
				var session accountSession
				if json.Unmarshal(raw, &session) == nil && session.Origin == client.account.base {
					if session.Token == "" && signOutReasons[session.SignedOut] != "" {
						client.account.session = session
					} else if expires, err := time.Parse(time.RFC3339, session.Expires); err == nil && time.Now().Before(expires) {
						client.account.session = session
					}
				}
			}
		}
		pairing, removals, err := readBrokerPairingState(pairingStore)
		if err != nil && !errors.Is(err, credential.ErrNotStored) {
			return nil, err
		}
		client.removals.pending = removals
		if pairing != nil {
			client.pairing = pairing
			client.device = "phone"
			client.status = broker.Status{State: "broker unreachable"}
		}
		return client, nil
	}

	seed := make([]byte, 32)
	agreement := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	if _, err := rand.Read(agreement); err != nil {
		return nil, err
	}
	client.identity = broker.Identity{SigningSeed: seed, Agreement: agreement}
	return client, nil
}

func loadBrokerIdentity(store *credential.Store) (broker.Identity, error) {
	raw, err := store.Read()
	if errors.Is(err, credential.ErrNotStored) {
		identity := broker.Identity{SigningSeed: make([]byte, 32), Agreement: make([]byte, 32)}
		if _, err = rand.Read(identity.SigningSeed); err != nil {
			return broker.Identity{}, err
		}
		if _, err = rand.Read(identity.Agreement); err != nil {
			return broker.Identity{}, err
		}
		record := storedBrokerIdentity{Version: brokerBlobVersion, SigningSeed: identity.SigningSeed, Agreement: identity.Agreement}
		encoded, marshalErr := json.Marshal(record)
		if marshalErr != nil {
			return broker.Identity{}, marshalErr
		}
		if err = store.Write(encoded); err != nil {
			return broker.Identity{}, fmt.Errorf("store broker identity: %w", err)
		}
		readBack, readErr := store.Read()
		if readErr != nil || !bytes.Equal(readBack, encoded) {
			_ = store.Clear()
			return broker.Identity{}, errors.New("the broker identity did not read back as written")
		}
		return identity, nil
	}
	if err != nil {
		return broker.Identity{}, fmt.Errorf("read broker identity: %w", err)
	}
	return decodeBrokerIdentity(raw)
}

func decodeBrokerIdentity(raw []byte) (broker.Identity, error) {
	var record storedBrokerIdentity
	if json.Unmarshal(raw, &record) != nil || record.Version != brokerBlobVersion || len(record.SigningSeed) != 32 || len(record.Agreement) != 32 {
		return broker.Identity{}, errors.New("the stored broker identity is invalid")
	}
	return broker.Identity{SigningSeed: record.SigningSeed, Agreement: record.Agreement}, nil
}

// RetireBrokerInstallation uses only existing credentials. An unpaired install
// leaves no new identity behind when its files are removed.
func RetireBrokerInstallation(ctx context.Context, address, dataRoot string) error {
	store, err := credential.NewPairingStore(dataRoot, "broker-pairing")
	if err != nil {
		return err
	}
	pairing, pending, err := readBrokerPairingState(store)
	if err != nil {
		return err
	}
	if pairing == nil && len(pending) == 0 {
		return credential.ErrNotStored
	}
	var localErr error
	if pairing != nil {
		local := BrokerClient{pairingStore: store, removals: pairingRemovals{pending: pending}}
		localErr = local.queuePhoneRemovalLocked(pairing.PairingID)
	}
	identity, err := credential.NewPairingStore(dataRoot, "broker-identity")
	if err != nil {
		return errors.Join(localErr, err)
	}
	raw, err := identity.Read()
	if err != nil {
		return errors.Join(localErr, err)
	}
	keys, err := decodeBrokerIdentity(raw)
	if err != nil {
		return errors.Join(localErr, err)
	}
	if err := broker.Tombstone(ctx, broker.Dial(address), keys, nil); err != nil {
		return errors.Join(localErr, err)
	}
	if err := errors.Join(store.Clear(), identity.Clear()); err != nil {
		log.Print("PC removal: broker confirmed; local credentials could not be cleared")
	}
	return nil
}

func readBrokerPairingState(store *credential.Store) (*broker.Pairing, []string, error) {
	raw, err := store.Read()
	if err != nil {
		return nil, nil, err
	}
	var record storedBrokerPairing
	if len(raw) > maxBrokerPairingRecord || json.Unmarshal(raw, &record) != nil || record.Version != brokerBlobVersion || !validPendingRemovals(record.PendingRemovals) {
		return nil, nil, errors.New("the stored broker pairing is invalid")
	}
	if len(record.PairingID) == 0 && len(record.DeviceKeyID) == 0 && len(record.DeviceSigning) == 0 && len(record.DeviceAgreement) == 0 {
		return nil, record.PendingRemovals, nil
	}
	if len(record.PairingID) != 16 || len(record.DeviceKeyID) != 16 || len(record.DeviceSigning) != 32 || len(record.DeviceAgreement) != 32 {
		return nil, nil, errors.New("the stored broker pairing is invalid")
	}
	return &broker.Pairing{PairingID: record.PairingID, DeviceKeyID: record.DeviceKeyID, DeviceSigning: record.DeviceSigning, DeviceAgreement: record.DeviceAgreement, AccountLinked: record.AccountLinked, LANAdvice: record.LANAdvice}, record.PendingRemovals, nil
}

func (c *BrokerClient) savePairing(pairing broker.Pairing) error {
	return c.writeBrokerPairingState(&pairing)
}

func (c *BrokerClient) writeBrokerPairingState(pairing *broker.Pairing) error {
	if c.pairingStore == nil {
		return nil
	}
	if pairing == nil && len(c.removals.pending) == 0 {
		return c.pairingStore.Clear()
	}
	record := storedBrokerPairing{Version: brokerBlobVersion, PendingRemovals: c.removals.pending}
	if pairing != nil {
		record.LANAdvice = pairing.LANAdvice
		record.PairingID, record.DeviceKeyID, record.DeviceSigning, record.DeviceAgreement, record.AccountLinked =
			pairing.PairingID, pairing.DeviceKeyID, pairing.DeviceSigning, pairing.DeviceAgreement, pairing.AccountLinked
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := c.pairingStore.Write(encoded); err != nil {
		return fmt.Errorf("store broker pairing: %w", err)
	}
	readBack, err := c.pairingStore.Read()
	if err != nil {
		return fmt.Errorf("read back saved pairing: %w", err)
	}
	if !bytes.Equal(readBack, encoded) {
		return errors.New("the broker pairing did not read back as written")
	}
	return nil
}

// IdentityKey is the Ed25519 identity public key the pairing link carries, so the phone
// can compare it with what the broker sends it.
func (c *BrokerClient) IdentityKey() []byte { return c.identity.SigningPublic() }

// Status is what Settings shows.
func (c *BrokerClient) Status() broker.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil {
		status := c.client.Status()
		status.PairedDevice = c.device
		status.LogPath = c.pairingLog
		if status.State == "broker unreachable" && c.lastRefusal != "" {
			status.LastError = c.lastRefusal
		}
		return status
	}
	status := c.status
	status.PairedDevice = c.device
	status.LogPath = c.pairingLog
	return status
}

func (c *BrokerClient) NotificationState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pairing == nil {
		return "not paired"
	}
	if c.lastPushAnswer == "accepted" {
		return "ready"
	}
	return "paired, no notification permission"
}

func (c *BrokerClient) Notify(ctx context.Context, kind, chatID, notice string, approval *broker.PushApproval) (string, error) {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	c.mu.Lock()
	client := c.client
	if c.pairing == nil || client == nil {
		c.mu.Unlock()
		return "not paired", nil
	}
	c.pushAnswer = make(chan string, 1)
	waiter := c.pushAnswer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.pushAnswer == waiter {
			c.pushAnswer = nil
		}
		c.mu.Unlock()
	}()
	if err := client.Notify(kind, chatID, notice, approval); err != nil {
		return "refused", err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case answer := <-waiter:
		return answer, nil
	case <-ctx.Done():
		return "refused", ctx.Err()
	case <-timer.C:
		return "refused", errors.New("phone push answer timed out")
	}
}

func (c *BrokerClient) recordPushAnswer(message string) {
	const prefix = "PUSH kind="
	if !strings.HasPrefix(message, prefix) {
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(message, prefix), " answer=", 2)
	if len(parts) != 2 {
		return
	}
	c.mu.Lock()
	c.lastPushAnswer = parts[1]
	if c.pushAnswer != nil {
		select {
		case c.pushAnswer <- parts[1]:
		default:
		}
	}
	c.mu.Unlock()
}

func pairingFrameName(kind byte) string {
	switch kind {
	case broker.FramePairBegin:
		return "PAIR_BEGIN"
	case broker.FramePairWaiting:
		return "PAIR_WAITING"
	case broker.FramePairPeer:
		return "PAIR_PEER"
	case broker.FramePairProof:
		return "PAIR_PROOF"
	case broker.FramePairConfirm:
		return "PAIR_CONFIRM"
	case broker.FramePairComplete:
		return "PAIR_COMPLETE"
	case broker.FrameError:
		return "ERROR"
	default:
		return fmt.Sprintf("0x%02x", kind)
	}
}

func (c *BrokerClient) recordPairing(message string) {
	if c.pairingLog == "" {
		return
	}
	c.logMu.Lock()
	defer c.logMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(c.pairingLog), 0o700); err != nil {
		log.Printf("pairing log directory: %T", err)
		return
	}
	if info, err := os.Stat(c.pairingLog); err == nil && info.Size() >= pairingLogMaxBytes {
		if err := os.Remove(c.pairingLog + ".1"); err != nil && !os.IsNotExist(err) {
			log.Printf("pairing log rotation cleanup: %T", err)
			return
		}
		if err := os.Rename(c.pairingLog, c.pairingLog+".1"); err != nil {
			log.Printf("pairing log rotation: %T", err)
			return
		}
	}
	file, err := os.OpenFile(c.pairingLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("pairing log open: %T", err)
		return
	}
	_, err = fmt.Fprintf(file, "%s %s\n", time.Now().UTC().Format(time.RFC3339Nano), message)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		log.Printf("pairing log append: %T", err)
	}
}

const pairingLogMaxBytes = 256 << 10

func (c *BrokerClient) recordSession(pairing broker.Pairing, message string) {
	c.recordPushAnswer(message)
	id := hex.EncodeToString(pairing.PairingID)
	if len(id) > 8 {
		id = id[:8]
	}
	c.recordPairing("session " + id + " " + message)
}

func refusalText(err error) string {
	var problem *broker.Problem
	if errors.As(err, &problem) {
		return "refused by the broker — " + problem.Code + ": " + problem.Detail
	}
	return err.Error()
}

type pairingTraceTransport struct {
	broker.Transport
	record func(string)
}

func (t pairingTraceTransport) Send(raw []byte) error {
	err := t.Transport.Send(raw)
	if frame, decodeErr := broker.Decode(raw); err == nil && decodeErr == nil {
		t.record("sent " + pairingFrameName(frame.Type))
	}
	return err
}

// PairingOffer is the live offer, if there is one. the QR exists only
// while this returns true.
func (c *BrokerClient) PairingOffer() (broker.PairingOffer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offer == nil {
		return broker.PairingOffer{}, false
	}
	return *c.offer, true
}

// BeginPairing starts a pairing and KEEPS IT UP. a code the broker expires
// is replaced in place — a fresh code, a fresh QR, no blank moment and no click — because
// the operator asked that the square not disappear under him while he was reaching for
// his phone. Two things end it: the pairing completing, and his own Cancel.
//
// The first offer is returned synchronously, so the page has something to draw at once.
func (c *BrokerClient) BeginPairing() (broker.PairingOffer, error) {
	c.mu.Lock()
	if c.cancel != nil && c.cancel == c.hiddenCode && c.offer == nil {
		close(c.cancel)
		c.cancel = nil
	}
	c.hiddenCode = nil
	if c.cancel != nil {
		select {
		case <-c.cancel:
		default:
			c.mu.Unlock()
			return broker.PairingOffer{}, errors.New("a pairing is already under way")
		}
	}
	cancel := make(chan struct{})
	c.cancel, c.ended = cancel, ""
	c.mu.Unlock()

	offer, err := c.beginOnce(cancel)
	if err != nil {
		c.recordPairing("outcome " + refusalText(err))
		c.mu.Lock()
		if c.cancel == cancel {
			c.offer, c.cancel = nil, nil
		}
		c.mu.Unlock()
		return broker.PairingOffer{}, err
	}
	return offer, nil
}

// beginOnce asks the broker for one code, publishes it, and runs the pairing in the
// background; when that attempt ends without success it asks for the next one, unless the
// operator has cancelled.
func (c *BrokerClient) beginOnce(cancel chan struct{}) (broker.PairingOffer, error) {
	code, _, err := broker.NewPairingCode()
	if err != nil {
		return broker.PairingOffer{}, err
	}
	c.recordPairing("started")
	if err := c.waitPhoneRemovalDial(context.Background()); err != nil {
		return broker.PairingOffer{}, err
	}
	transport, err := c.dial(context.Background())
	if err != nil {
		return broker.PairingOffer{}, err
	}
	started := time.Now()
	c.mu.Lock()
	// REPLACED IN PLACE: the new offer is written over the old one, so there is never a
	// moment when the page would find nothing to draw.
	if c.cancel != cancel || c.hiddenCode == cancel {
		if c.cancel == cancel {
			c.cancel = nil
		}
		c.mu.Unlock()
		_ = transport.Close(1000, "cancelled")
		return broker.PairingOffer{}, context.Canceled
	}
	scan := broker.NewScanSecret()
	c.offer = &broker.PairingOffer{Code: code, Scan: scan}
	c.step = nil
	published := *c.offer
	c.mu.Unlock()

	go func() {
		// over closes when the broker ends the attempt, so that nobody is asked to compare
		// fingerprints for it; finished stops the watch below.
		var receiveFailure error // published by closing raw
		raw, over, finished := make(chan []byte, 16), make(chan struct{}), make(chan struct{})
		go func() {
			ended := false
			for {
				message, receiveErr := transport.Receive(context.Background())
				if frame, err := broker.Decode(message); !ended && (receiveErr != nil || err == nil && frame.Type == broker.FrameError && !broker.IsLegacyScan(frame)) {
					ended = true
					close(over)
				}
				if receiveErr != nil {
					receiveFailure = receiveErr
					close(raw)
					return
				}
				select {
				case raw <- message:
				case <-finished:
					return
				}
			}
		}()
		confirmed, phoneLeft := make(chan struct{}), make(chan struct{})
		go func() {
			var limit <-chan time.Time
			for answered := confirmed; ; {
				select {
				case <-finished:
					return
				case <-answered:
					answered, limit = nil, time.After(cmp.Or(c.phoneWait, phoneFinishLimit))
					continue
				case <-limit:
					close(phoneLeft)
				case <-cancel:
				}
				_ = transport.Close(1000, "pairing ended")
				return
			}
		}()
		receive := func() (broker.Frame, error) {
			message, ok := <-raw
			if !ok {
				return broker.Frame{}, fmt.Errorf("%w: %w", errPairingEnded, receiveFailure)
			}
			frame, decodeErr := broker.Decode(message)
			if decodeErr == nil {
				line := "received " + pairingFrameName(frame.Type)
				if frame.Type == broker.FrameError {
					var problem struct {
						Code   string `json:"code"`
						Detail string `json:"detail"`
					}
					if json.Unmarshal(frame.Payload, &problem) == nil {
						line += " " + problem.Code + ": " + problem.Detail
					}
				}
				c.recordPairing(line)
			}
			return frame, decodeErr
		}
		var shown broker.PairingOffer
		var refused error
		pairing, pairErr := broker.BeginScanPairing(pairingTraceTransport{Transport: transport, record: c.recordPairing}, c.identity, code, scan, receive, func(offer broker.PairingOffer) bool {
			if shown.PairingID != "" {
				return false // one code, one phone
			}
			shown = offer
			step := &pairingStep{pairingID: offer.PairingID, pressed: make(chan struct{})}
			c.mu.Lock()
			select {
			case <-cancel:
				c.mu.Unlock()
				return false
			default:
			}
			if offer.ScanVerified {
				offer.Confirmed = true
				c.offer, c.step, c.ended = &offer, nil, ""
				c.mu.Unlock()
				refused = c.askTicket(offer.DeviceKeyID)
				close(confirmed)
				return refused == nil
			}
			c.offer, c.step, c.ended = &offer, step, ""
			c.mu.Unlock()
			select {
			case <-step.pressed:
				refused = c.askTicket(offer.DeviceKeyID)
				close(confirmed)
				return refused == nil
			case <-over:
				for refused == nil {
					var last broker.Frame
					if last, refused = receive(); refused == nil && last.Type == broker.FrameError {
						problem := &broker.Problem{Code: "refused"}
						_ = json.Unmarshal(last.Payload, problem)
						refused = problem
					}
				}
				return false
			case <-cancel:
				return false
			}
		})
		close(finished)
		_ = transport.Close(1000, "pairing ended")
		if refused != nil {
			pairErr = refused
		}
		select {
		case <-phoneLeft:
			if pairErr != nil {
				pairErr = errPhoneLeft
			}
		default:
		}
		// The fingerprints of an attempt that is over are not shown while the next begins.
		if pairErr != nil && shown.PairingID != "" {
			c.mu.Lock()
			if c.offer != nil && c.offer.PairingID == shown.PairingID {
				c.offer, c.step = &broker.PairingOffer{Code: code}, nil
			}
			c.mu.Unlock()
		}
		if pairErr == nil {
			if refused := c.acceptPairing(pairing); refused != nil {
				c.mu.Lock()
				c.offer, c.cancel, c.ended = nil, nil, refused.Error()
				if c.pairing == nil {
					c.status = broker.Status{State: "not paired", LastError: refused.Error()}
				}
				c.mu.Unlock()
				c.recordPairing("outcome refused: " + refused.Error())
				return
			}
		}

		if pairErr == nil {
			// one step under the lock: the old pairing's end must not clear the new one's file
			c.mu.Lock()
			if c.cancel != cancel { // his Cancel came first
				_ = c.queuePhoneRemovalLocked(pairing.PairingID)
				c.mu.Unlock()
				c.recordPairing("outcome cancelled")
				return
			}
			if c.lan.rules != nil {
				pairing.LANAdvice = "new"
			}
			if storeErr := c.savePairing(pairing); storeErr != nil {
				c.offer, c.ended = nil, failure.Lookup(failure.Code(storeErr)).Message("Save pairing", storeErr)
				c.cancel = nil
				c.status = broker.Status{State: "not paired", LastError: storeErr.Error()}
				_ = c.queuePhoneRemovalLocked(pairing.PairingID)
				c.mu.Unlock()
				c.recordPairing("outcome failed: " + storeErr.Error())
				return
			}
			c.offer = nil
			c.pairing = &pairing
			c.device = "phone"
			c.status = broker.Status{State: "broker unreachable"}
			c.cancel = nil
			c.mu.Unlock()
			c.recordPairing("outcome paired")
			c.startSession(pairing)
			if shown.ScanVerified {
				if err := c.approveScannedPhone(context.Background(), pairing); err != nil {
					c.recordPairing("account approval failed")
					c.mu.Lock()
					if c.pairing != nil && bytes.Equal(c.pairing.PairingID, pairing.PairingID) {
						c.ended = "Phone paired. Account approval failed. Check your account."
					}
					c.mu.Unlock()
				}
			}
			return
		}
		if errors.Is(pairErr, broker.ErrScanProof) {
			c.mu.Lock()
			if c.cancel == cancel {
				c.offer, c.cancel, c.step = nil, nil, nil
				c.ended = "Scan verification failed. Pair the phone again."
			}
			c.mu.Unlock()
			c.recordPairing("outcome refused: scan proof failed")
			return
		}
		c.mu.Lock()
		if c.hiddenCode == cancel {
			if c.cancel == cancel {
				c.cancel, c.offer, c.step = nil, nil, nil
			}
			c.mu.Unlock()
			c.recordPairing("hidden code ended")
			return
		}
		c.mu.Unlock()
		outcome := refusalText(pairErr)
		word, text := pairingEnd(pairErr, shown)
		c.recordPairing("outcome " + outcome + " reason=" + word)
		c.mu.Lock()
		if c.cancel == cancel {
			// A phone that is still paired keeps its own state.
			if c.pairing == nil {
				c.status = broker.Status{State: "not paired", LastError: outcome}
			}
			if text != "" {
				c.ended = text
			}
		}
		c.mu.Unlock()
		select {
		case <-cancel:
			// His Cancel: the offer is already gone, and nothing is asked for again.
			return
		default:
		}
		// The attempt ended without pairing — an expired code, a dropped connection, a
		// broker that said no. Ask for another one. A pause only when the attempt failed
		// immediately, so a broker that refuses is not hammered.
		if time.Since(started) < time.Second {
			select {
			case <-cancel:
				return
			case <-time.After(2 * time.Second):
			}
		}
		if _, retryErr := c.beginOnce(cancel); retryErr != nil {
			c.recordPairing("outcome " + refusalText(retryErr))
			c.mu.Lock()
			if c.cancel == cancel {
				c.offer = nil
				c.cancel = nil
				c.ended = endedConnection
				if c.pairing == nil {
					c.status = broker.Status{State: "not paired", LastError: refusalText(retryErr)}
				}
			}
			c.mu.Unlock()
		}
	}()

	return published, nil
}

// A tap opens another app. Hide the QR and suppress renewal, but let
// that app finish the exchange before the broker's original expiry.
func (c *BrokerClient) hideCode() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil && c.offer != nil {
		c.hiddenCode = c.cancel
		if c.offer.Scan != nil {
			c.offer = nil
		}
	}
}

// CancelPairing is the operator taking the square away. it and success are
// the only two things that do.
func (c *BrokerClient) CancelPairing() error {
	c.mu.Lock()
	cancel := c.cancel
	if cancel == nil {
		c.mu.Unlock()
		return errors.New("no pairing is under way")
	}
	select {
	case <-cancel:
	default:
		close(cancel)
	}
	c.offer, c.step, c.ended = nil, nil, ""
	c.cancel = nil
	c.accountJoin = nil
	if c.pairing == nil {
		c.status = broker.Status{State: "not paired"}
	}
	c.mu.Unlock()
	return nil
}

// ConfirmPairing carries the operator's judgement that the two fingerprints match, for the
// offer whose fingerprints his page shows and once. At any other time it does nothing and
// keeps nothing: a stored press would confirm a phone he never compared (item 3dg).
func (c *BrokerClient) ConfirmPairing(pairingID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.step == nil || c.offer == nil || pairingID == "" || c.step.pairingID != pairingID {
		return false
	}
	close(c.step.pressed)
	c.step = nil
	offer := *c.offer
	offer.Confirmed = true
	c.offer = &offer
	return true
}

func (c *BrokerClient) pairingEnded() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ended
}

// pairingStep is the one moment a Confirm is accepted: fingerprints shown, unanswered.
type pairingStep struct {
	pairingID string
	pressed   chan struct{}
}

// phoneFinishLimit is how long a pairing he confirmed waits for the phone. The broker says
// nothing when a phone leaves, so without it the card waited out the code's ten minutes.
const phoneFinishLimit = time.Minute

var (
	errPhoneLeft    = errors.New("the phone did not finish the pairing")
	errPairingEnded = errors.New("the pairing connection ended")
)

// What the card says of a pairing that ended.
const (
	endedPlanLimit  = "Free holds one phone and one PC. Remove the other pairing, or get Pro."
	endedPhoneLeft  = "The phone did not finish pairing. Scan the new code."
	endedExpired    = "The code expired. Scan the new one."
	endedConnection = "The connection ended before the phone was paired. Try again."
	endedOther      = "Too many pairing attempts. Wait a moment and scan a new code."
)

// pairingEnd is the fixed word for the record and the sentence for the card. A code that
// expires before a phone used it is replaced quietly, as before, and has no sentence.
func pairingEnd(err error, shown broker.PairingOffer) (string, string) {
	var problem *broker.Problem
	expires, _ := time.Parse(time.RFC3339, shown.ExpiresAt)
	switch {
	case errors.As(err, &problem) && problem.Code == "free_plan_limit":
		return "plan_limit", endedPlanLimit
	case errors.As(err, &problem) && problem.Code == "rate_limited":
		return "rate_limited", endedOther
	case errors.As(err, &problem) && problem.Code == "clock_skew":
		return "clock_skew", "The device clocks disagree. Turn on automatic time on both devices and scan again."
	case errors.As(err, &problem):
		return "refused", refusalText(err) + ". Scan a new code."
	case errors.Is(err, errPhoneLeft):
		return "phone_left", endedPhoneLeft
	case shown.PairingID == "":
		return "code_ended", ""
	case !expires.IsZero() && !time.Now().Before(expires):
		return "expired", endedExpired
	default:
		return "connection_ended", endedConnection
	}
}

// RevokePairing ends the pairing from this side.
func (c *BrokerClient) RevokePairing() error {
	c.mu.Lock()
	if c.pairing == nil {
		c.mu.Unlock()
		return errors.New("nothing is paired")
	}
	pairing := c.pairing
	err := c.forgetPhoneLocked(true)
	c.mu.Unlock()
	if pairing.AccountLinked {
		c.keepUnlinked(pairing.DeviceKeyID)
	}
	return err
}

func (c *BrokerClient) removePhone(ctx context.Context, pairingID []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	started := time.Now()
	err := broker.Tombstone(ctx, c.dial, c.identity, pairingID)
	var refusal *broker.Problem
	if errors.As(err, &refusal) && !refusal.Fatal && refusal.Code == "not_paired" && refusal.Detail == "pairing unavailable" {
		c.recordPairing("PC removal step=notify result=already_absent elapsed_ms=" + fmt.Sprint(time.Since(started).Milliseconds()))
		return nil
	}
	c.recordPairing("PC removal step=notify result=" + pcRemovalOutcome(err) + " elapsed_ms=" + fmt.Sprint(time.Since(started).Milliseconds()))
	return err
}

func pcRemovalOutcome(err error) string {
	switch {
	case err == nil:
		return "confirmed"
	case errors.Is(err, credential.ErrNotStored):
		return "unpaired"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		var refusal *broker.Problem
		if errors.As(err, &refusal) {
			return "refused"
		}
		return "unavailable"
	}
}

// stunAddress is the STUN service on the broker's host, UDP 3478
// (docs/direct-transport-v1.md § 5); empty when the address has no host.
func stunAddress(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	return net.JoinHostPort(parsed.Hostname(), "3478")
}
