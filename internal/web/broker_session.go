package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"harness/internal/agent"
	"harness/internal/broker"
	"harness/internal/capturing"
	"harness/internal/chats"
	"harness/internal/events"
	"harness/internal/phoneaccess"
	"harness/internal/projection"
)

// THE ASSEMBLY. 2kq built the session client, the dispatcher and the push
// boxes and wired none of them, so a paired phone's every request timed out. While a
// pairing exists, one authenticated broker session is held with the existing client:
// every request is answered by DispatchAppMessage (the same operations the page calls),
// and the device receives the same snapshot, patches and global events the tailnet
// client does.
//
// restored the three push hooks after the public broker accepted the
// document-conformant four-field frame. Push-provider refusals are non-fatal and do
// not end this session.
//
// It lives as long as the stored pairing does. A restart loads the identity and pairing,
// then attach starts this session after the real server is available; without a pairing
// no connection is opened (2nu, 2ob).

// attach gives the client the server whose handlers answer the phone.
func (c *BrokerClient) attach(server *Server) {
	c.mu.Lock()
	c.server = server
	c.startPhoneRemovalWorkerLocked()
	var pairing *broker.Pairing
	if c.pairing != nil && c.client == nil {
		copy := *c.pairing
		pairing = &copy
	}
	c.mu.Unlock()
	c.account.Lock()
	c.startAccountPollingLocked()
	c.account.Unlock()
	if c.lan.ticketURL != "" {
		go c.watchPlan()
	}
	if pairing != nil {
		c.startSession(*pairing)
	}
}

// startSession runs the paired session until revoke stops it.
func (c *BrokerClient) startSession(pairing broker.Pairing) {
	c.mu.Lock()
	server := c.server
	if server == nil || len(pairing.PairingID) == 16 && (c.pairing == nil || !bytes.Equal(c.pairing.PairingID, pairing.PairingID)) {
		c.mu.Unlock()
		return
	}
	c.stopSessionLocked()
	epoch := c.sessionEpoch
	if c.planExpiredLocked() {
		c.pausedLocked()
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	device := "broker:" + hex.EncodeToString(pairing.PairingID) + ":" + hex.EncodeToString(pairing.DeviceKeyID)
	ctx, stop := context.WithCancel(context.Background())
	var client *broker.Client
	live := newPhoneStreamState()
	live.device = device
	live.journal = newPhoneJournal(c, pairing.PairingID)
	live.trace = func(line string) { c.recordSession(pairing, line) }
	live.pocketPaid = c.pocketPaidPlan
	client = broker.NewClient(c.identity, pairing, c.dialPairedPhone, func(_ []byte, plaintext []byte) []byte {
		if ctx.Err() != nil {
			return nil
		}
		if c.deliverMirrorResponse(plaintext) {
			return nil
		}
		started := time.Now()
		var request appRequestUnit
		_ = json.Unmarshal(plaintext, &request)
		if request.Kind == "phone.log" {
			if live.journal.receive(plaintext, started) {
				live.journal.route(client)
				live.journal.detail("lan state=%s", c.lanStatus())
			}
			return nil
		}
		if request.Route == "chat.open" {
			opening := phoneOpening{source: "cache"}
			answer := server.dispatchMeasured(device, plaintext, live, &opening)
			ready := time.Since(started)
			live.journal.request(request, answer, started)
			route := client.Route()
			result := deliverPhoneAnswer(handlerSink{client}, server, request.ID, answer, live)
			opening.record(server, live.trace, request, answer, result, route, ready, time.Since(started))
			return result
		}
		answer := server.dispatchAppMessage(device, plaintext, live)
		live.journal.request(request, answer, started)
		if request.Route == "capture.review.photo" {
			var reply appResponseUnit
			if json.Unmarshal(answer, &reply) == nil && reply.Status == http.StatusOK {
				parts, err := appSplitBudget(answer, wireBudget(handlerSink{client}), true)
				if err == nil {
					err = live.sendParts(handlerSink{client}, parts)
				}
				if err != nil {
					return server.appProblem(request.ID, http.StatusConflict, broker.DirectRouteRequired)
				}
				return nil
			}
		}
		return deliverPhoneAnswer(handlerSink{client}, server, request.ID, answer, live)
	})
	live.watchLink = func() watchTransport { return client.WatchLink(ctx) }
	client.OnSessionEvent(func(message string) {
		c.recordSession(pairing, message)
		server.app.Link(message) // its shape only
	})
	client.OnWriteSilence(server.app.NoteWriteSilence)
	// item 34d: a phone that says direct.hello is offered a direct route
	client.EnableDirect(c.stun)
	client.OnTelemetry(func(kind string, fields map[string]any) {
		server.queueRunTelemetry(kind, fields)
	})
	// A new session may start while the previous stream is winding down.
	// Scope receipts to this pairing and finish the previous cut before reusing it.
	var streamMu sync.Mutex
	resume := map[string]projection.Snapshot{}
	client.OnConnected(func(connection context.Context) {
		streamMu.Lock()
		defer streamMu.Unlock()
		if connection.Err() != nil {
			return
		}
		live.reset()
		live.journal.route(client)
		c.mu.Lock()
		c.lastRefusal = ""
		c.mu.Unlock()
		server.streamUnitsToDeviceOpening(connection, client, resume, live)
	})
	client.OnRefused(func(code, detail string) {
		if code == "revoked" && detail == broker.PairingReplaced {
			if c.pairingReplaced(pairing) {
				c.keepUnlinked(pairing.DeviceKeyID)
			}
			return
		}
		outcome := "refused by the broker — " + code + ": " + detail
		c.recordPairing("session refusal " + code + ": " + detail)
		c.recordPairing("session outcome " + outcome)
		c.mu.Lock()
		c.lastRefusal = outcome
		if (code == "tombstoned" || code == "revoked") && c.client == client && c.pairing != nil && bytes.Equal(c.pairing.PairingID, pairing.PairingID) {
			_ = c.forgetPhoneLocked(false)
			c.recordPairing("PC removal: saved pairing tombstoned")
		}
		if code == "rate_limited" && detail == "account_over_allowance" {
			c.accountRelayUntil = time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		}
		c.mu.Unlock()
	})
	c.mu.Lock()
	if c.sessionEpoch != epoch || pairing.AccountLinked && (c.pairing == nil || !bytes.Equal(c.pairing.PairingID, pairing.PairingID)) {
		c.mu.Unlock()
		stop()
		return
	}
	server.phone.Access.SetPeer(device)
	previous := c.sessionDone
	done := make(chan struct{})
	c.sessionDone = done
	c.client, c.stopSession, c.openChat = client, stop, live
	c.lan.session = ctx
	c.listenLANLocked()
	c.mu.Unlock()
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		if live.journal != nil {
			writer, cancel := context.WithCancel(context.Background())
			finished := make(chan struct{})
			go func() { defer close(finished); live.journal.run(writer) }()
			defer func() { cancel(); <-finished }()
		}
		if err := client.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("broker: the paired session ended: %v", err)
		}
	}()
}

// stopSessionLocked ends the session; the caller holds c.mu.
func (c *BrokerClient) stopSessionLocked() {
	c.sessionEpoch++
	if c.stopSession != nil {
		c.stopSession()
	}
	c.closeLANLocked()
	c.lan.addresses, c.lan.networks = nil, nil
	c.lan.blockWord, c.lan.scope = "", ""
	c.lan.near, c.lan.local, c.lan.failed = false, false, false
	c.lan.listener, c.lan.state = nil, lanOff
	if c.lan.diagnostic != "" {
		c.recordLANStateLocked("off", "session", time.Now())
	}
	c.client, c.stopSession, c.openChat = nil, nil, nil
}

// deviceStreamTick is how long a device's streamed text may wait to be merged
// with the next tokens (item 2wu): ten frames a second instead of one per
// token, at most one tick behind the PC, whose own stream is not merged.
const deviceStreamTick = 100 * time.Millisecond

// deviceSessionlessEvents is the one list of session-less events a device is
// sent (item 2wt); docs/app-message-v1.md quotes it and a test holds them
// equal. Everything else — config.changed first — stays on the PC.
var deviceSessionlessEvents = []string{
	"pocket.changed",
	events.AgentTools,       // 2ws: an agent's tools after a toggle
	events.ChatDeleted,      // the iOS chat list removes the row
	events.ChatListPatch,    // the iOS chat list's folders
	events.ChatListSnapshot, // the iOS chat list's folders
	"model.state",
}

// deviceListPage is how many chats a device's list is sent at once besides the
// running and waiting ones (item 2wy): a phone's first screen and several scrolls,
// a few hundred rows where a PC keeps thousands; chat.list.page sends the rest.
const deviceListPage = 200

// deviceTailBytes is the most journal a rejoin replays as patches (item 309).
const deviceTailBytes = 256 << 10

type deviceListRow struct {
	id string
	at time.Time
}

// deviceListOrder is the list's order: newest activity first, ties by id.
func deviceListOrder(a, b deviceListRow) int {
	return cmp.Or(b.at.Compare(a.at), strings.Compare(b.id, a.id))
}

// deviceChatPage is one page of a device's chat list. The first (before "") holds
// every running or waiting chat (the phones' Running and Waiting sections), keep,
// and the n newest others; a later one the n others after the cursor before. next
// is the cursor after its last row, "" when none is left; ok is false for a cursor
// this desktop did not give.
func deviceChatPage(sessions map[string]projection.Snapshot, keep, before string, n int) (page map[string]projection.Snapshot, next string, ok bool) {
	var after *deviceListRow
	if before != "" {
		at, id, _ := strings.Cut(before, "|")
		parsed, err := time.Parse(time.RFC3339Nano, at)
		if err != nil || id == "" {
			return nil, "", false
		}
		after = &deviceListRow{id, parsed}
	}
	page = map[string]projection.Snapshot{}
	rows := make([]deviceListRow, 0, len(sessions))
	for id, value := range sessions {
		if phoneLive(value) || id == keep {
			if after == nil {
				page[id] = value
			}
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, cmp.Or(chats.LatestActivity(value), value.CreatedAt))
		rows = append(rows, deviceListRow{id, at})
	}
	slices.SortFunc(rows, deviceListOrder)
	start := 0
	if after != nil {
		at, found := slices.BinarySearchFunc(rows, *after, deviceListOrder)
		start = at
		if found {
			start++
		}
	}
	end := min(len(rows), start+n)
	for _, row := range rows[start:end] {
		page[row.id] = sessions[row.id]
	}
	if end < len(rows) {
		next = rows[end-1].at.UTC().Format(time.RFC3339Nano) + "|" + rows[end-1].id
	}
	return page, next, true
}

// deviceListed is which chats a device's list holds: the join's page, the pages it
// asked for, and each chat an upsert has since sent it (item 2wy).
type deviceListed struct {
	mu       sync.Mutex
	ids      map[string]bool
	rows     map[string][2]string // each chat's folder and last activity as the list last decorated it (2wz)
	archived map[string]bool
}

func (l *deviceListed) setArchived(ids map[string]bool) { l.mu.Lock(); l.archived = ids; l.mu.Unlock() }
func (l *deviceListed) isArchived(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.archived[id]
}

// know keeps every decorated chat's folder and last activity for its upsert row.
func (l *deviceListed) know(sessions map[string]projection.Snapshot) {
	l.mu.Lock()
	l.rows = make(map[string][2]string, len(sessions))
	for id, value := range sessions {
		l.rows[id] = [2]string{value.Folder, value.LastActivity}
	}
	l.mu.Unlock()
}

// place is id's folder and last activity, found once with find for a chat the
// list never decorated (one created since the join).
func (l *deviceListed) place(id string, find func() [2]string) [2]string {
	l.mu.Lock()
	row, known := l.rows[id]
	l.mu.Unlock()
	if !known {
		row = find()
		l.mu.Lock()
		if l.rows == nil {
			l.rows = map[string][2]string{}
		}
		l.rows[id] = row
		l.mu.Unlock()
	}
	return row
}

// follow keeps the rows true to a move, a folder rename or a deletion on the PC.
func (l *deviceListed) follow(event events.Event) {
	change, _ := event.Data.(map[string]any)
	id, _ := change["session_id"].(string)
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case event.Type == events.ChatDeleted:
		delete(l.rows, id)
		delete(l.ids, id)
	case event.Type == events.ChatListPatch && change["operation"] == "archive":
		if l.archived == nil {
			l.archived = map[string]bool{}
		}
		l.archived[id] = true
		delete(l.rows, id)
		delete(l.ids, id)
	case event.Type == events.ChatListPatch && change["operation"] == "restore":
		delete(l.archived, id)
	case event.Type == events.ChatListPatch && change["operation"] == "move":
		if row, ok := l.rows[id]; ok {
			row[0], _ = change["folder"].(string)
			l.rows[id] = row
		}
	case event.Type == events.ChatListPatch && change["operation"] == "rename":
		from, _ := change["path"].(string)
		to, _ := change["value"].(string)
		for id, row := range l.rows {
			if from != "" && (row[0] == from || strings.HasPrefix(row[0], from+"/")) {
				row[0] = to + strings.TrimPrefix(row[0], from)
				l.rows[id] = row
			}
		}
	}
}

// deviceListRow is current with the folder and last activity its list row carries.
func (s *Server) deviceListRow(listed *deviceListed, current projection.Snapshot) projection.Snapshot {
	row := listed.place(current.ID, func() (row [2]string) {
		if store := s.chats.Store(); store != nil {
			if entry, found, _ := store.Find(current.ID); found {
				decorated := s.chats.DecorateRow(current, entry)
				row = [2]string{decorated.Folder, decorated.LastActivity}
			}
		}
		row[0] = s.chats.PhoneRowFolder(current.ID, row[0])
		return row
	})
	current.Folder, current.LastActivity = row[0], cmp.Or(chats.LatestActivity(current), row[1])
	return s.decorateSchedule(current)
}

func (l *deviceListed) set(page map[string]projection.Snapshot) {
	l.mu.Lock()
	l.ids = make(map[string]bool, len(page))
	for id := range page {
		l.ids[id] = true
	}
	l.mu.Unlock()
}

// add lists id and says whether the device lacked it.
func (l *deviceListed) add(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ids == nil {
		l.ids = map[string]bool{}
	}
	lacked := !l.ids[id]
	l.ids[id] = true
	return lacked
}

func (l *deviceListed) has(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ids[id] && !l.archived[id]
}

func listOrNone(next string) any {
	if next == "" {
		return nil
	}
	return next
}

// deviceActivity is the /activity each chat last sent a device, with its run, so
// a frame repeats it only when it changed (item 2x3). A streamed token rewrites the
// stream's counters and clocks in /activity every frame and neither phone reads
// them, so they are left out of the comparison; the stream's key, has_chunk and
// done stay in it. A value that is sent goes whole.
type deviceActivity map[string][2]string

func activityCompared(raw json.RawMessage) string {
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) != nil {
		return string(raw)
	}
	if stream, ok := value["stream"]; ok {
		var state struct {
			Key      string `json:"key"`
			HasChunk bool   `json:"has_chunk"`
			Done     bool   `json:"done"`
		}
		_ = json.Unmarshal(stream, &state)
		value["stream"], _ = json.Marshal(state)
	}
	compared, _ := json.Marshal(value)
	return string(compared)
}

func (sent deviceActivity) filter(patch projection.Patch, runID string) projection.Patch {
	for at, operation := range patch.Operations {
		if operation.Op != "replace" || operation.Path != "/activity" {
			continue
		}
		last := [2]string{runID, activityCompared(operation.Value)}
		if sent[patch.SessionID] == last {
			patch.Operations = slices.Delete(slices.Clone(patch.Operations), at, at+1)
		} else {
			sent[patch.SessionID] = last
		}
		return patch
	}
	return patch
}

// deviceTextPatch says a patch is one streamed token: text appended to one
// chat entry, with only the stream's running state beside it.
func deviceTextPatch(patch projection.Patch) bool {
	text := false
	for _, operation := range patch.Operations {
		switch {
		case operation.Op == "append" && strings.HasPrefix(operation.Path, "/chat/") && (strings.HasSuffix(operation.Path, "/text") || strings.HasSuffix(operation.Path, "/reasoning")):
			text = true
		case operation.Op == "append" && (operation.Path == "/run/partial" || operation.Path == "/timeline"):
		case operation.Op == "replace" && operation.Path == "/activity":
		default:
			return false
		}
	}
	return text && !patch.Transient
}

// deviceTextBatch merges consecutive token patches into one patch of the same
// shape: string appends joined, /activity's last value, other /timeline appends kept.
// A token's own model.delta timeline entry is left out: neither phone reads one, and
// they were most of a streamed reply's bytes (item 2wv).
type deviceTextBatch struct {
	patch projection.Patch
	runID string
	text  map[int]*strings.Builder
	index map[string]int
}

func (b *deviceTextBatch) empty() bool { return b.patch.SessionID == "" }

func (b *deviceTextBatch) add(patch projection.Patch, runID string) bool {
	if b.empty() {
		b.patch = projection.Patch{SchemaVersion: patch.SchemaVersion, SessionID: patch.SessionID, PreviousCursor: patch.PreviousCursor}
		b.runID, b.text, b.index = runID, map[int]*strings.Builder{}, map[string]int{}
	} else if patch.SessionID != b.patch.SessionID || patch.PreviousCursor != b.patch.Cursor {
		return false
	}
	for _, operation := range patch.Operations {
		at, merged := b.index[operation.Path]
		switch {
		case operation.Path == "/timeline":
			var entry struct{ Type string }
			if json.Unmarshal(operation.Value, &entry) == nil && entry.Type == events.ModelDelta {
				continue
			}
			b.patch.Operations = append(b.patch.Operations, operation)
		case merged && operation.Op == "replace":
			b.patch.Operations[at].Value = operation.Value
		case operation.Op == "replace":
			b.index[operation.Path] = len(b.patch.Operations)
			b.patch.Operations = append(b.patch.Operations, operation)
		default:
			var value string
			_ = json.Unmarshal(operation.Value, &value)
			if !merged {
				at = len(b.patch.Operations)
				b.index[operation.Path], b.text[at] = at, &strings.Builder{}
				b.patch.Operations = append(b.patch.Operations, projection.Operation{Op: "append", Path: operation.Path})
			}
			b.text[at].WriteString(value)
		}
	}
	b.patch.Cursor = patch.Cursor
	return true
}

func (b *deviceTextBatch) take() projection.Patch {
	patch := b.patch
	for at, text := range b.text {
		patch.Operations[at].Value, _ = json.Marshal(text.String())
	}
	*b = deviceTextBatch{}
	return patch
}

// streamToDevice sends the bounded join, global events, and either the legacy
// all-chat patch stream or the chat.open selection. A gap resyncs by cursor.
type deviceSink interface {
	Deliver(plaintext []byte) error
}

// handlerSink sends an answer's parts from the handler without waiting for an ACK (item 2wq).
type handlerSink struct{ client *broker.Client }

func (s handlerSink) Deliver(plaintext []byte) error { return s.client.DeliverNow(plaintext) }

func (s handlerSink) UnitBudget(waits bool) int { return s.client.UnitBudget(waits) }

// whenDirectSink sends a unit that may wait for a direct route (item 352): a mirrored
// chat's append is held on the relay and goes by itself when a direct route is pinned.
type whenDirectSink struct {
	client interface{ DeliverWhenDirect([]byte) error }
}

func (s whenDirectSink) Deliver(plaintext []byte) error { return s.client.DeliverWhenDirect(plaintext) }

// UnitBudget is the client's, for a unit that waits for a direct route.
func (s whenDirectSink) UnitBudget(bool) int {
	if budget, ok := s.client.(budgeted); ok {
		return budget.UnitBudget(true)
	}
	return 0
}

// budgeted is a sink that knows the largest unit the phone takes in one message (item 35s).
type budgeted interface{ UnitBudget(waits bool) int }

// wireBudget is the largest unit or part to send to sink as one message: appWireMax, or
// less when the phone on the direct route takes less (item 35s).
func wireBudget(sink deviceSink) int {
	if budget, ok := sink.(budgeted); ok {
		if limit := budget.UnitBudget(false); limit > 0 && limit < appWireMax {
			return limit
		}
	}
	return appWireMax
}

// mirrorSink is the holding send for a mirrored chat's append and client for anything else.
func mirrorSink(client deviceSink, unit map[string]any) deviceSink {
	if holding, ok := client.(interface{ DeliverWhenDirect([]byte) error }); ok && unit["route"] == "chat.mirror" {
		return whenDirectSink{holding}
	}
	return client
}

// appWireMax is what one PC unit or part may be on the wire: a 90-second broker read
// deadline is then met on a slow uplink. The document's split rule takes any budget.
const appWireMax = 1 << 20

// sendParts sends one unit's parts with no other unit's parts between them: a phone holds
// one incomplete unit and resyncs on a gap (item 309).
func (p *phoneStreamState) sendParts(client deviceSink, parts [][]byte) error {
	if p != nil {
		p.units.Lock()
		defer p.units.Unlock()
	}
	for _, part := range parts {
		if err := client.Deliver(part); err != nil {
			return err
		}
	}
	return nil
}

func deliverPhoneAnswer(client deviceSink, server *Server, requestID string, answer []byte, live *phoneStreamState) []byte {
	prepared := live.preparedAnswer()
	parts, err := appSplit(answer, wireBudget(client))
	if err != nil {
		if prepared {
			live.cancelPrepared()
		}
		return answer
	}
	if len(parts) == 1 && !prepared {
		return answer
	}
	if err = live.sendParts(client, parts); err != nil {
		if prepared {
			live.cancelPrepared()
		}
		if errors.Is(err, broker.ErrDirectRouteRequired) {
			// item 352: an answer in parts waits for a direct route (§ 7.1)
			return server.appProblem(requestID, http.StatusConflict, broker.DirectRouteRequired)
		}
		log.Printf("broker: request %q response delivery failed: %v", requestID, err)
		return server.appProblem(requestID, 503, "response delivery failed: "+err.Error())
	}
	if prepared {
		live.activate()
	}
	return nil
}

type phoneStreamState struct {
	watchLink  func() watchTransport
	journal    *phoneJournal
	mu         sync.Mutex
	units      sync.Mutex // held across one unit's parts
	epoch      uint64
	mode       byte // zero: released phone; one: answer in progress; two: one live chat
	session    string
	cursor     projection.Cursor
	prepared   bool
	held       []projection.Patch
	changed    chan struct{}
	listed     deviceListed
	device     string
	pocketPaid func() bool
	trace      func(string)
	// permissions: the phone's last chat.open listed "permissions" in accepts (item 3bq)
	permissions   bool
	frameV2       bool
	captureReview bool
}

func (l *phoneStreamState) setCaptureReview() {
	l.mu.Lock()
	l.captureReview = true
	l.mu.Unlock()
}

func (l *phoneStreamState) acceptsCaptureReview() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.captureReview
}

func (l *phoneStreamState) setCapabilities(on, display bool) {
	l.mu.Lock()
	l.frameV2 = display
	l.permissions = on
	l.mu.Unlock()
}

func (l *phoneStreamState) displaysFrames() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.frameV2
}
func (l *phoneStreamState) acceptsPermissions() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.permissions
}

func newPhoneStreamState() *phoneStreamState {
	return &phoneStreamState{changed: make(chan struct{}, 1)}
}
func (p *phoneStreamState) reset() {
	p.mu.Lock()
	p.epoch++
	p.mode, p.session, p.cursor, p.prepared, p.held = 0, "", projection.Cursor{}, false, nil
	p.captureReview = false
	p.wake()
	p.mu.Unlock()
}
func (p *phoneStreamState) begin(session string) uint64 {
	p.mu.Lock()
	p.epoch++
	p.mode, p.session, p.cursor, p.prepared, p.held = 1, session, projection.Cursor{}, false, nil
	epoch := p.epoch
	p.mu.Unlock()
	return epoch
}
func (p *phoneStreamState) prepare(epoch uint64, cursor projection.Cursor) {
	p.mu.Lock()
	if p.epoch == epoch && p.mode == 1 {
		p.cursor, p.prepared = cursor, true
	}
	p.mu.Unlock()
}

// A replay may restore a reset transport, but cannot replace a newer selection.
func (p *phoneStreamState) restorePrepared(session string, cursor projection.Cursor) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode == 0 {
		p.epoch++
		p.mode, p.session, p.cursor, p.prepared, p.held = 1, session, cursor, true, nil
	}
}
func (p *phoneStreamState) abortUnlessPrepared(epoch uint64) {
	p.mu.Lock()
	if p.epoch == epoch && !p.prepared {
		p.mode, p.held = 0, nil
		p.wake()
	}
	p.mu.Unlock()
}
func (p *phoneStreamState) preparedAnswer() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.prepared && p.mode == 1
}
func (p *phoneStreamState) openSession() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.session
}
func (p *phoneStreamState) opened() bool    { p.mu.Lock(); defer p.mu.Unlock(); return p.mode != 0 }
func (p *phoneStreamState) cancelPrepared() { p.reset() }
func (p *phoneStreamState) wake() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// While an answer is in flight, keep later patches in the bounded queue.
// activate releases the first held patch before consuming another.
func (p *phoneStreamState) waiting() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.held) != 0
}

func (p *phoneStreamState) activate() {
	p.mu.Lock()
	if p.prepared && p.mode == 1 {
		p.mode, p.prepared = 2, false
		p.wake()
	}
	p.mu.Unlock()
}
func (p *phoneStreamState) accept(patch projection.Patch) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode == 0 {
		return true
	}
	if patch.SessionID != p.session || p.session == "" {
		return false
	}
	if p.mode == 1 || len(p.held) > 0 {
		p.held = append(p.held, patch)
		return false
	}
	if !patch.Transient && patch.Cursor.Generation == p.cursor.Generation && patch.Cursor.Offset <= p.cursor.Offset {
		return false
	}
	p.cursor = patch.Cursor
	return true
}
func (p *phoneStreamState) release() []projection.Patch {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mode != 2 || len(p.held) == 0 {
		return nil
	}
	ready := make([]projection.Patch, 0, len(p.held))
	for _, patch := range p.held {
		if !patch.Transient && patch.Cursor.Generation == p.cursor.Generation && patch.Cursor.Offset <= p.cursor.Offset {
			continue
		}
		p.cursor, ready = patch.Cursor, append(ready, patch)
	}
	p.held = nil
	return ready
}

func (s *Server) streamToDevice(ctx context.Context, client deviceSink) {
	s.streamToDeviceWithPushes(ctx, client, nil, nil)
}

func (s *Server) streamUnitsToDevice(ctx context.Context, client deviceSink) {
	s.streamToDeviceWithPushes(ctx, client, nil, nil)
}

func (s *Server) streamUnitsToDeviceResuming(ctx context.Context, client deviceSink, resume map[string]projection.Snapshot) {
	s.streamToDeviceWithPushes(ctx, client, resume, nil)
}

func (s *Server) streamUnitsToDeviceOpening(ctx context.Context, client deviceSink, resume map[string]projection.Snapshot, live *phoneStreamState) {
	// item 3cq: sends wait while a direct route is set up, and the bounded queues overflow
	// behind them. The stream starts again on the same link, each chat from where it was;
	// returning would close the link.
	for s.streamToDeviceWithPushes(ctx, client, resume, live) && ctx.Err() == nil {
	}
}

func (s *Server) streamToDeviceWithPushes(ctx context.Context, client deviceSink, resume map[string]projection.Snapshot, live *phoneStreamState) (overflowed bool) {
	// the chat already open on this link, when the stream starts again on it (item 3cq)
	open := live.openSession()
	queue := newPhoneQueue(live)
	dropped, unsubscribeRaw := s.bus.OfferMatchingUntilDrop("phone", s.phoneEvent, queue.offerEvent)
	restart := func(reason string) bool {
		if ctx.Err() != nil {
			return false
		}
		if live != nil && live.trace != nil {
			live.journal.detail("gap action=rejoin reason=%s", reason)
			live.trace("stream restart same_link " + reason)
		}
		return true
	}
	defer unsubscribeRaw()
	receipts := phoneReceipts{}
	defer receipts.finish(resume)
	var sent, list, snapshots, joinPatches int64
	joining := true
	deliver := func(unit map[string]any) int {
		if patch, ok := unit["data"].(projection.Patch); ok {
			patch = phoneaccess.StatusPatch(patch, live.acceptsPermissions())
			if live.displaysFrames() {
				patch = s.displayPatch(patch)
			}
			unit["data"] = patch
		}
		encoded, err := appCanonical(unit)
		sink := mirrorSink(client, unit)
		receipt := receipts.forUnit(unit)
		if err == nil {
			var parts [][]byte
			if parts, err = appSplit(encoded, wireBudget(sink)); err == nil {
				err = live.sendParts(phonePartSink{ctx, sink, receipt}, parts)
			}
		}
		if err != nil {
			if receipt != nil {
				receipt.pending.Add(1)
			}
			log.Printf("broker: a %v unit was not sent: %v", unit["kind"], err)
		} else if joining {
			if live != nil && live.journal.active() {
				switch data := unit["data"].(type) {
				case projection.Snapshot:
					live.journal.join("snapshot", data.ID, data.Cursor)
				case projection.Patch:
					live.journal.join("patch", data.SessionID, data.Cursor)
				}
			}
			size := int64(len(encoded))
			sent += size
			switch unit["kind"] {
			case "event":
				list += size
			case "snapshot":
				snapshots += size
			case "patch":
				joinPatches += size
			}
		}
		return len(encoded)
	}
	// Streamed text waits at most one tick to be merged with the tokens after
	// it; anything else sent flushes it first, so nothing reorders (item 2wu).
	var batch deviceTextBatch
	var batchSize int
	sentActivity := deviceActivity{}
	var tick *time.Timer
	var ticked <-chan time.Time
	flush := func() {
		if batch.empty() {
			return
		}
		runID := batch.runID
		patch := sentActivity.filter(batch.take(), runID)
		batchSize = 0
		s.phone.Stream.Note(patch.SessionID, runID, 0, deliver(map[string]any{"v": 1, "kind": "patch", "data": patch}))
		tick.Stop()
		ticked = nil
		if resume != nil {
			if current, ok := s.projector.CurrentChat(patch.SessionID, false); ok {
				current.Cursor = patch.Cursor
				receipts.remember(s.firstScreenSessions(map[string]projection.Snapshot{patch.SessionID: current}, "-")[patch.SessionID])
			}
		}
	}
	send := func(unit map[string]any) {
		flush()
		deliver(unit)
	}
	pcName, _ := os.Hostname()
	if pcName == "" {
		pcName = "PC"
	}
	sendPhoto := func(event events.Event, request agent.PhotoRequest) {
		if live == nil || live.device == "" || live.device != request.Pairing {
			return
		}
		data := map[string]any{"session_id": request.SessionID, "call_id": request.ID}
		if event.Type == agent.PhotoRequested {
			data["question"], data["chat_name"], data["pc_name"], data["expires_at"] = request.Question, request.ChatName, pcName, request.Expires
		}
		event.Data = data
		send(map[string]any{"v": 1, "kind": "event", "data": event})
	}
	sendNetwork := func(event events.Event, request agent.NetworkRequest) {
		if live == nil || live.device == "" || live.device != request.Pairing {
			return
		}
		data := map[string]any{"session_id": request.SessionID, "call_id": request.CallID}
		if event.Type == agent.NetworkRequested {
			data["question"], data["chat_name"], data["pc_name"], data["expires_at"] = request.Question, request.ChatName, pcName, request.Expires
		}
		event.Data = data
		send(map[string]any{"v": 1, "kind": "event", "data": event})
	}
	var patches <-chan projection.Patch
	var liveChanged <-chan struct{}
	if live != nil {
		liveChanged = live.changed
	}
	activities := map[string]string{}
	listed := &deviceListed{}
	if live != nil {
		listed = &live.listed
	}
	if s.projector != nil && s.writers != nil {
		cursors := s.writers.SessionCursors()
		sessions, subscribed, unsubscribe, err := s.projector.SubscribeListTo(cursors, queue.offerPatch)
		if err != nil {
			log.Printf("broker: the projection could not be subscribed: %v", err)
			return false
		}
		defer unsubscribe()
		s.decorateChatList(sessions)
		listed.setArchived(s.chats.ArchivedIDs())
		s.chats.OmitArchived(sessions)
		folders := s.chats.PlacePhoneChats(sessions)
		page, next, _ := deviceChatPage(sessions, "", "", deviceListPage)
		listed.set(page)
		listed.know(sessions)
		if resume != nil {
			for id := range page {
				receipts.track(id)
			}
			if open != "" {
				receipts.track(open)
			}
		}
		send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListSnapshot, "", "", phoneListSnapshot(sessions, folders.Names, folders.Paths, next))})
		activities = make(map[string]string, len(page))
		// A join's snapshot has no transcript, so the open chat is told where it now is: a
		// phone behind that asks for what it missed, and one that is not passes it over.
		if snapshot, found := sessions[open]; found && open != "" {
			at := projection.Patch{SchemaVersion: snapshot.SchemaVersion, SessionID: open, PreviousCursor: snapshot.Cursor, Cursor: snapshot.Cursor, Operations: []projection.Operation{}}
			if live.accept(at) {
				send(map[string]any{"v": 1, "kind": "patch", "data": at})
			}
		}
		for id, snapshot := range page {
			activities[id] = snapshot.LastActivity
			if id == open {
				continue
			}
			bounded := s.firstScreenSessions(map[string]projection.Snapshot{id: snapshot}, "-")[id]
			previous, reconnect := resume[id]
			// a tail longer than deviceTailBytes of journal is sent as the bounded snapshot (item 309).
			if reconnect && previous.Cursor.Generation == bounded.Cursor.Generation && previous.Cursor.Offset <= bounded.Cursor.Offset && bounded.Cursor.Offset-previous.Cursor.Offset > deviceTailBytes {
				reconnect = false
			}
			if open != "" && reconnect {
				if previous.Cursor != bounded.Cursor {
					if live != nil {
						live.journal.join("row", id, bounded.Cursor)
					}
					row := phoneChatListPatch(bounded, projection.Patch{}, true)
					send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", row)})
				}
				receipts.remember(bounded)
				continue
			}
			if reconnect && previous.Cursor.Generation == bounded.Cursor.Generation && previous.Cursor.Offset <= bounded.Cursor.Offset {
				if current, missed, tailErr := projection.ProjectTailPatches(cursors[id].Path, previous.Cursor.Offset, previous); tailErr == nil {
					for _, patch := range missed {
						send(map[string]any{"v": 1, "kind": "patch", "data": patch})
					}
					bounded.Cursor, previous.Cursor = current.Cursor, current.Cursor
				} else {
					reconnect = false
				}
			}
			if !reconnect {
				bounded = phoneaccess.StatusSnapshot(bounded)
				if live.displaysFrames() {
					bounded = s.displaySnapshot(id, bounded)
				}
				send(map[string]any{"v": 1, "kind": "snapshot", "session_id": id, "data": withPhoneLastSaid(bounded)})
			} else if previous.LastSaid != bounded.LastSaid {
				if live != nil {
					live.journal.join("row", id, bounded.Cursor)
				}
				row := phoneChatListPatch(bounded, projection.Patch{}, true)
				send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", row)})
			}
			if resume != nil {
				receipts.remember(bounded)
			}
		}
		if live != nil {
			live.journal.detail("join bytes=%d list=%d snapshots=%d patches=%d", sent, list, snapshots, joinPatches)
		}
		// what one phone join sent (2pv measured 35.1 MB).
		if s.app != nil {
			s.app.NoteJoin(sent, list, snapshots, joinPatches)
		}
		patches = subscribed
	}
	joining = false
	if live != nil && live.device != "" && s.runner != nil {
		for _, request := range s.runner.Gate().PendingPhotos(live.device) {
			sendPhoto(events.New(agent.PhotoRequested, "", "", nil), request)
		}
		for _, request := range s.runner.Gate().PendingNetworks(live.device) {
			sendNetwork(events.New(agent.NetworkRequested, "", "", nil), request)
		}
	}
	for _, state := range s.modelStates() {
		send(map[string]any{"v": 1, "kind": "event", "data": events.New("model.state", "", "", state)})
	}
	for {
		ready := queue.ready
		if live.waiting() {
			ready = nil
		}
		select {
		case <-liveChanged:
			for _, patch := range live.release() {
				send(map[string]any{"v": 1, "kind": "patch", "data": patch})
			}
		case <-dropped:
			flush()
			return restart("queue=events reason=overflow")
		case <-patches:
			flush()
			return restart(queue.patchFailure())
		case <-ticked:
			ticked = nil
			flush()
		case <-ready:
			change := queue.take()
			if change.event == nil {
				patch := change.patch
				current, found := s.projector.CurrentChat(patch.SessionID, false)
				// a chat the device's list lacks arrives as a row before its patch.
				if found && !listed.isArchived(patch.SessionID) {
					lacked := listed.add(patch.SessionID)
					if lacked || patch.LastSaidChanged || live != nil && live.opened() {
						if row := phoneChatListPatch(current, patch, lacked); row != nil {
							placed, session := s.deviceListRow(listed, current), row["session"].(map[string]any)
							session["folder"], session["last_activity"] = placed.Folder, placed.LastActivity
							send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", row)})
						}
					}
				}
				s.phone.Stream.Note(patch.SessionID, current.Run.RunID, int64(change.count), 0)
				batched := false
				accepted := live == nil || live.accept(patch)
				if accepted {
					if batched = deviceTextPatch(patch); batched {
						if batchSize+change.size > phoneMergeBytes || !batch.add(patch, current.Run.RunID) {
							flush()
							batch.add(patch, current.Run.RunID)
						}
						batchSize += change.size
						if ticked == nil {
							if tick == nil {
								tick = time.NewTimer(deviceStreamTick)
							} else {
								tick.Reset(deviceStreamTick)
							}
							ticked = tick.C
						}
					} else {
						flush()
						s.phone.Stream.Note(patch.SessionID, current.Run.RunID, 0, deliver(map[string]any{"v": 1, "kind": "patch", "data": sentActivity.filter(patch, current.Run.RunID)}))
					}

					if change.checkpoint && live != nil && live.openSession() == patch.SessionID {
						at := projection.Patch{SchemaVersion: patch.SchemaVersion, SessionID: patch.SessionID, PreviousCursor: patch.Cursor, Cursor: patch.Cursor, Operations: []projection.Operation{}}
						send(map[string]any{"v": 1, "kind": "patch", "data": at})
					}
				}
				if found {
					activity := chats.LatestTurnActivityPatch(current, patch)
					if activity != "" && activity != activities[patch.SessionID] {
						send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", map[string]any{"operation": "activity", "session_id": patch.SessionID, "last_activity": activity})})
						activities[patch.SessionID] = activity
					}
				}
				if resume != nil && !batched {
					if !accepted {
						// A list-only update is not a transcript acknowledgement.
						delete(receipts, patch.SessionID)
					} else if found {
						current.Cursor = patch.Cursor
						receipts.remember(s.firstScreenSessions(map[string]projection.Snapshot{patch.SessionID: current}, "-")[patch.SessionID])
					}
				}
				continue
			}
			event := *change.event
			if event.Type == agent.PhotoRequested || event.Type == agent.PhotoClosed {
				if request, ok := event.Data.(agent.PhotoRequest); ok {
					sendPhoto(event, request)
				}
				continue
			}
			if event.Type == agent.NetworkRequested || event.Type == agent.NetworkClosed {
				if request, ok := event.Data.(agent.NetworkRequest); ok {
					sendNetwork(event, request)
				}
				continue
			}
			if event.Type == capturing.JobEvent {
				notice, valid := event.Data.(capturing.Notice)
				if valid && live != nil && live.device != "" && live.device == notice.Pairing {
					event.Data = notice.View
					send(map[string]any{"v": 1, "kind": "event", "data": event})
				}
				continue
			}
			if event.Type == capturing.CaptureReviewEvent {
				notice, valid := event.Data.(capturing.CaptureReviewNotice)
				if valid && live.acceptsCaptureReview() && live.device == notice.Pairing {
					send(map[string]any{"v": 1, "kind": "event", "data": event})
				}
				continue
			}
			listed.follow(event)
			if event.Type == events.SchedulesChanged && s.schedules != nil {
				rows := map[string]projection.Snapshot{}
				for _, job := range s.schedules.Views() {
					if job.Owner != nil && listed.has(job.Owner.ID) {
						if current, found := s.projector.CurrentChat(job.Owner.ID, false); found {
							rows[job.Owner.ID] = current
						}
					}
				}
				s.decorateSchedules(rows)
				summaries := map[string]*projection.ScheduleSummary{}
				for id, row := range rows {
					if row.Schedule != nil {
						summaries[id] = row.Schedule
					}
				}
				send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", map[string]any{"operation": "schedules", "summaries": summaries})})
				continue
			}
			if change, _ := event.Data.(map[string]any); event.Type == events.ChatListPatch && change["operation"] == "archive" {
				send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatDeleted, "", "", map[string]any{"session_id": change["session_id"]})})
				continue
			} else if event.Type == events.ChatListPatch && change["operation"] == "restore" {
				id, _ := change["session_id"].(string)
				if current, found := s.projector.CurrentChat(id, false); found {
					placed := s.deviceListRow(listed, current)
					row := phoneChatListPatch(placed, projection.Patch{}, true)
					send(map[string]any{"v": 1, "kind": "event", "data": events.New(events.ChatListPatch, "", "", row)})
					listed.add(id)
				}
				continue
			}
			if event.SessionID != "" {
				if unit, mirrored := s.outboundMirror(event); mirrored {
					send(unit)
				}
			}
			if event.SessionID == "" && slices.Contains(deviceSessionlessEvents, event.Type) {
				send(map[string]any{"v": 1, "kind": "event", "data": event})
			} else if event.SessionID == "" {
				s.phone.Stream.NoteDropped(event.Type)
			}
		case <-ctx.Done():
			return false
		}
	}
}

func phoneChatListPatch(current projection.Snapshot, patch projection.Patch, listChange bool) map[string]any {
	listChange = listChange || patch.LastSaidChanged
	for _, operation := range patch.Operations {
		switch operation.Path {
		case "/agent_job", "/complete", "/id", "/label", "/agent_id", "/connection_id", "/agent_name", "/b_connection", "/role", "/created_at", "/run", "/queued_messages", "/runnable", "/not_runnable_reason", "/closed":
			listChange = true
		}
	}
	if !listChange {
		return nil
	}
	run, _ := phoneaccess.RunView(current.Run)
	run.Partial = ""
	row := map[string]any{
		"id": current.ID, "label": current.Label, "agent_id": current.AgentID,
		"connection_id": current.ConnectionID, "agent_name": current.AgentName,
		"b_connection": current.BConnection, "role": current.Role, "created_at": current.CreatedAt,
		"run": run, "queued_messages": current.QueuedMessages, "runnable": current.Runnable,
		"not_runnable_reason": current.NotRunnableReason, "closed": current.Closed,
		"folder": current.Folder, "last_activity": current.LastActivity, "last_said": current.LastSaid,
	}
	if current.AgentJob != nil {
		row["agent_job"] = current.AgentJob
	}
	return map[string]any{"operation": "upsert", "session": row}
}

func (c *BrokerClient) phoneHasChat(id string) bool { return id != "" && c.OpenChat() == id }

// OpenChat is the chat the linked phone has open, or "" (item 3cm).
func (c *BrokerClient) OpenChat() string {
	c.mu.Lock()
	live := c.openChat
	c.mu.Unlock()
	if live == nil {
		return ""
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.mode == 0 {
		return ""
	}
	return live.session
}
