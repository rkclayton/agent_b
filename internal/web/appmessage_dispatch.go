package web

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"harness/internal/capture"
	"harness/internal/chats"
	"harness/internal/frame"
	"harness/internal/permissionpolicy"
	"harness/internal/phoneaccess"
	"harness/internal/projection"
	"harness/internal/skills"
)

type pairedDeviceContextKey struct{}

func pairedDeviceAuthenticated(r *http.Request) bool {
	_, ok := r.Context().Value(pairedDeviceContextKey{}).(string)
	return ok
}

// THE DISPATCHER.
//
// Every route docs/app-message-v1.md names is served by calling THE SAME OPERATION the
// local page's handler calls (ops.go). There is no second implementation of anything: a
// unit arrives over the broker session, its body is decoded into the operation's input,
// and the operation's reply becomes a unit. No HTTP request is made up for it. If the
// desktop's behaviour changes, the phone's changes with it, because it is the same code.
//
// THE PHONE'S IDENTITY, not the operator's browser. The caller is the broker-paired
// device, with no browser session and no mutation token — the document is explicit that
// a device never learns one.
// Authority on this transport is the pairing, and revoking it ends every request.
//
// A CONTROL-PLANE PATH under this runs in the harness process, and no tool
// process is anywhere near it or the session it answers.

// appMessageRoutes is the closed set. A route name is not a URL path, so a device cannot
// compose a path this desktop never published; anything not in this table is answered
// 501 rather than guessed at.
var appMessageRoutes = map[string]struct{}{
	"message": {}, "chat.export": {}, "chat.retry": {}, "stop": {}, "approve": {}, "tool": {},
	"state": {}, "resync": {}, "chat.create": {}, "chat.move": {}, "chat.folder.add": {}, "chat.folder.remove": {}, "chat.folder.browse": {}, "chat.open": {}, "chat.rename": {},
	"chat.delete": {}, "chat.close": {}, "chat.reopen": {}, "chat.archive": {}, "chat.unarchive": {},
	"chat.archived": {}, "chat.delete.all": {}, "chat.search": {}, "notification.target": {},
	"files.list": {}, "file.get": {}, "chat.file": {}, "capture.list": {}, "capture.send": {}, "capture.remove": {},
	"capture.flows": {}, "capture.status": {}, "capture.routes": {}, "capture.batch.deliver": {},
	"capture.batch.status": {}, "photo.answer": {}, "chat.attachment.upload": {}, "chat.history": {},
	"capture.review": {}, "capture.review.photo": {},
	"chat.list.page": {}, "chat.permissions": {}, "chat.agent": {}, "chat.mirror": {}, "chat.mirror.since": {},
	"chat.mirror.take": {}, "skill.author": {}, "model.start": {}, "model.stop": {},
	"phone.access": {}, "phone.setting.set": {}, "phone.folder.list": {}, "phone.file.pull": {},
	"phone.file.send": {},
	"pocket.state":    {}, "task.list": {}, "task.save": {}, "task.remove": {}, "task.run": {}, "place.event": {}, "network.answer": {},
	"clipboard.get": {}, "clipboard.set": {}, "screen.look": {}, "screen.watch": {}, "screen.touch": {},
}

type appRequestUnit struct {
	opening *phoneOpening
	V       int             `json:"v"`
	Kind    string          `json:"kind"`
	ID      string          `json:"id"`
	Route   string          `json:"route"`
	Body    json.RawMessage `json:"body"`
}

type appResponseUnit struct {
	V      int             `json:"v"`
	Kind   string          `json:"kind"`
	ID     string          `json:"id"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}

const appRequestLimit = 1024
const appRequestBytes = 16 << 20
const appRequestLifetime = 5 * time.Minute

type appRequestKey struct {
	pairing string
	id      [32]byte
}
type appRequestReply struct {
	key    appRequestKey
	at     time.Time
	answer []byte
}
type appRequestCache struct {
	execution sync.RWMutex
	pending   map[appRequestKey]chan struct{}
	mu        sync.Mutex
	entries   map[appRequestKey]*list.Element
	order     list.List
	bytes     int
	now       func() time.Time
}

func (c *appRequestCache) removeOldest() {
	e := c.order.Front()
	r := e.Value.(appRequestReply)
	delete(c.entries, r.key)
	c.bytes -= len(r.answer) + len(r.key.pairing) + 32
	c.order.Remove(e)
}

// Mutations retain their original order. Separate chat reads can overlap,
// including cache misses, but a retry waits for its own original result.
func (c *appRequestCache) run(pairing, id string, execute func() []byte) ([]byte, bool) {
	c.execution.Lock()
	defer c.execution.Unlock()
	return c.lookup(pairing, id, execute)
}

func (c *appRequestCache) open(pairing, id string, execute func() []byte) ([]byte, bool) {
	c.execution.RLock()
	defer c.execution.RUnlock()
	return c.lookup(pairing, id, execute)
}

func (c *appRequestCache) lookup(pairing, id string, execute func() []byte) ([]byte, bool) {
	key := appRequestKey{pairing, sha256.Sum256([]byte(id))}
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		wait := c.pending[key]
		if wait == nil && len(c.pending) < appRequestLimit {
			break
		}
		if wait == nil {
			for _, wait = range c.pending {
				break
			}
		}
		c.mu.Unlock()
		<-wait
		c.mu.Lock()
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	for e := c.order.Front(); e != nil && now.Sub(e.Value.(appRequestReply).at) >= appRequestLifetime; e = c.order.Front() {
		c.removeOldest()
	}
	if e := c.entries[key]; e != nil {
		return append([]byte(nil), e.Value.(appRequestReply).answer...), true
	}
	if c.pending == nil {
		c.pending = make(map[appRequestKey]chan struct{})
	}
	c.pending[key] = make(chan struct{})
	answer := func() []byte {
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			close(c.pending[key])
			delete(c.pending, key)
		}()
		return execute()
	}()
	now = time.Now()
	if c.now != nil {
		now = c.now()
	}
	size := len(answer) + len(pairing) + 32
	if size <= appRequestBytes {
		for len(c.entries) >= appRequestLimit || c.bytes+size > appRequestBytes {
			c.removeOldest()
		}
		if c.entries == nil {
			c.entries = make(map[appRequestKey]*list.Element)
		}
		c.entries[key] = c.order.PushBack(appRequestReply{key, now, append([]byte(nil), answer...)})
		c.bytes += size
	}
	return answer, false
}

// DispatchAppMessage turns one decrypted request unit into one response unit. It never
// returns an error: a refusal is a response with a status, because the phone is owed an
// answer for every id it sent.
func (s *Server) DispatchAppMessage(deviceID string, unit []byte) []byte {
	return s.dispatchAppMessage(deviceID, unit, nil)
}

func phoneCreateNamesFolder(request appRequestUnit) bool {
	if request.Route != "chat.create" {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(request.Body, &fields) != nil {
		return false
	}
	_, found := fields["folder"]
	return found
}

func (s *Server) dispatchAppMessage(deviceID string, unit []byte, live *phoneStreamState) []byte {
	return s.dispatchMeasured(deviceID, unit, live, nil)
}

func (s *Server) dispatchMeasured(deviceID string, unit []byte, live *phoneStreamState, opening *phoneOpening) []byte {
	request := appRequestUnit{opening: opening}
	if err := json.Unmarshal(unit, &request); err != nil {
		s.recordCause("request", "Receive message", "decode", "parse", "parse", err)
		return s.appProblem("", http.StatusBadRequest, "the unit is not valid JSON")
	}
	if request.V != 1 || request.Kind != "request" || request.ID == "" {
		return s.appProblem(request.ID, http.StatusBadRequest, "the unit is not an app-message v1 request")
	}
	if pocketPartForRoute(request.Route) != "" && !s.pocketPlanAllows(live) {
		return s.appProblem(request.ID, http.StatusForbidden, "needs_pro")
	}
	if request.Route == "screen.touch" {
		return s.phoneReply(request.ID, s.screenTouch(deviceID, request, live))
	}
	if request.Route == "screen.watch" {
		return s.phoneReply(request.ID, s.screenWatch(deviceID, request, live))
	}
	if phoneaccess.Route(request.Route) {
		// The pairing is checked on every part, including retries after revocation.
		return responseUnit(request.ID)(s.phone.Access.Scoped(deviceID, phoneaccess.Request{ID: request.ID, Route: request.Route, Body: request.Body}))
	}
	if request.Route == "clipboard.get" || request.Route == "clipboard.set" || request.Route == "screen.look" {
		// Private desktop reads never enter the general response cache, and the
		// current pairing is checked even for a repeated request.
		return s.phoneReply(request.ID, s.pocketDesktop(deviceID, request))
	}
	if (request.Route == "chat.move" || request.Route == "chat.folder.add" || request.Route == "chat.folder.remove" || request.Route == "chat.folder.browse" || phoneCreateNamesFolder(request)) && !s.phone.Access.ChatFolderScope(deviceID) {
		return s.appProblem(request.ID, http.StatusForbidden, "chat_scope_required")
	}
	cacheID := request.ID
	if request.Route == "chat.attachment.upload" {
		var upload struct {
			CaptureID string `json:"capture_id"`
			Photo     string `json:"photo_request"`
		}
		if json.Unmarshal(request.Body, &upload) == nil && upload.CaptureID != "" {
			if upload.Photo == "" && !s.pocketPlanAllows(live) {
				return s.appProblem(request.ID, http.StatusForbidden, "needs_pro")
			}
			digest := sha256.Sum256(request.Body)
			cacheID = fmt.Sprintf("%s:%x", request.ID, digest)
		}
	}
	run := s.appRequests.run
	if request.Route == "chat.open" {
		run = s.appRequests.open
	}
	answer, cached := run(deviceID, cacheID, func() []byte { return s.executeAppMessage(deviceID, request, live) })
	if cached && live != nil && !live.opened() {
		// A failed delivery resets transport subscription state. Re-prime it from
		// the original answer, without running the request or reading new state.
		// An already-open subscription is never overwritten by an old retry.
		var response struct {
			Status int `json:"status"`
			Body   struct {
				SessionID string            `json:"session_id"`
				Cursor    projection.Cursor `json:"cursor"`
				Snapshot  struct {
					Cursor projection.Cursor `json:"cursor"`
				} `json:"snapshot"`
				Sessions map[string]struct {
					Cursor projection.Cursor `json:"cursor"`
				} `json:"sessions"`
			} `json:"body"`
		}
		if json.Unmarshal(answer, &response) == nil && response.Status == http.StatusOK {
			switch request.Route {
			case "chat.open":
				cursor := response.Body.Cursor
				if cursor.Generation == "" {
					cursor = response.Body.Snapshot.Cursor
				}
				live.restorePrepared(response.Body.SessionID, cursor)
			case "resync":
				var asked struct {
					SessionID string `json:"session_id"`
				}
				if json.Unmarshal(request.Body, &asked) == nil && asked.SessionID != "" {
					if snapshot, ok := response.Body.Sessions[asked.SessionID]; ok {
						live.restorePrepared(asked.SessionID, snapshot.Cursor)
					}
				}
			}
		}
	}
	return answer
}

func (s *Server) executeAppMessage(deviceID string, request appRequestUnit, live *phoneStreamState) []byte {
	if strings.HasPrefix(request.Route, "chat.mirror") {
		if _, known := appMessageRoutes[request.Route]; !known {
			return s.appProblem(request.ID, http.StatusNotImplemented, "this desktop does not publish the route "+request.Route)
		}
		return s.dispatchMirror(request)
	}
	if request.Route == "chat.open" {
		return s.dispatchChatOpen(request, live)
	}
	if request.Route == "chat.list.page" {
		return s.dispatchChatListPage(request, live)
	}
	if request.Route == "chat.permissions" {
		// item 3bq: ask or skip for one chat; Contained is never set from a phone
		var asked struct {
			SessionID   string `json:"session_id"`
			Permissions string `json:"permissions"`
		}
		if !decodePhoneFields(request.Body, &asked) || !phoneChatID(asked.SessionID) || asked.Permissions != permissionpolicy.Ask && asked.Permissions != permissionpolicy.Skip {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat.permissions carries session_id and permissions ask or skip")
		}
		status, answer, _ := s.setChatPermissions(context.Background(), asked.SessionID, asked.Permissions)
		if status != http.StatusOK {
			return s.appProblem(request.ID, status, answer)
		}
		return s.appResponse(request.ID, http.StatusOK, map[string]string{"session_id": asked.SessionID, "permissions": answer})
	}
	if _, known := appMessageRoutes[request.Route]; !known {
		// The document's own rule: a route this desktop did not publish is 501, which
		// is what makes adding one compatible.
		return s.appProblem(request.ID, http.StatusNotImplemented, "this desktop does not publish the route "+request.Route)
	}
	switch request.Route {
	case "skill.author":
		return s.dispatchSkillAuthor(request)
	case "capture.list", "capture.remove", "capture.send":
		return s.captureAction(deviceID, request)
	case "capture.flows", "capture.status":
		return s.captureJobRequest(deviceID, request)
	case "capture.review", "capture.review.photo":
		return s.captureReviewPhone(deviceID, request, live)
	case "capture.routes", "capture.batch.deliver", "capture.batch.status":
		return s.captureBatchRequest(deviceID, request)
	case "photo.answer":
		return s.answerPhonePhoto(deviceID, request)
	case "files.list", "file.get":
		return s.phoneFinished(deviceID, request)
	case "chat.file":
		return s.readPhoneDelivery(deviceID, request)
	case "chat.attachment.upload":
		return s.uploadPhoneAttachment(deviceID, request)
	}
	holdEpoch, holdSession := uint64(0), ""
	if request.Route == "resync" && live != nil {
		if holdSession = resyncSession(request.Body); holdSession != "" {
			holdEpoch = live.begin(holdSession)
			defer live.abortUnlessPrepared(holdEpoch)
		}
	}
	answer := s.phoneReply(request.ID, s.phoneRoute(deviceID, request))
	if live != nil && holdSession != "" {
		var response appResponseUnit
		var state struct {
			Sessions map[string]projection.Snapshot `json:"sessions"`
		}
		if json.Unmarshal(answer, &response) == nil && response.Status == http.StatusOK && json.Unmarshal(response.Body, &state) == nil {
			if snapshot, ok := state.Sessions[holdSession]; ok {
				live.prepare(holdEpoch, snapshot.Cursor)
			}
		}
	}
	return answer
}

// resyncSession is the one chat a resync names, or "" for the list.
func resyncSession(body json.RawMessage) string {
	var session struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(body, &session) != nil {
		return ""
	}
	return session.SessionID
}

func problem(status int, detail string) reply {
	return jsonReply(status, map[string]string{"error": detail})
}

// movedReply is what the page's router answers a path naming "." or "..": the
// route's id is a path segment there, so the phone's answer is the same status.
func movedReply() reply { return reply{status: http.StatusTemporaryRedirect, text: "moved"} }

func dotSegment(id string) bool { return id == "." || id == ".." }

// phoneMessage is a phone's "message": the page's submit, with the request id that
// refuses a repeat.
func (s *Server) phoneMessage(deviceID, requestID string, body json.RawMessage) reply {
	return phoneOp(s, phoneCaller(deviceID, requestID), body, func(c caller, in messageInput) reply { return s.submitMessage(c, "", in) })
}

// phoneRoute answers one route by the operation the page's handler for it calls. The
// phone's own checks come first; then, as on the page, a change is refused while a
// replay is shown (the page's replayGuard), and the operation runs.
func (s *Server) phoneRoute(deviceID string, request appRequestUnit) reply {
	c := phoneCaller(deviceID, "")
	body := request.Body
	switch request.Route {
	case "chat.agent":
		return s.phoneChatAgent(c, body)
	case "pocket.state":
		if !decodePhoneFields(body, &struct{}{}) {
			return problem(400, "invalid_body")
		}
		return s.pocketState(deviceID)
	case "network.answer":
		return s.answerPocketNetwork(deviceID, request)
	case "clipboard.get", "clipboard.set", "screen.look":
		return s.pocketDesktop(deviceID, request)
	case "task.list", "task.save", "task.remove", "task.run", "place.event":
		return s.pocketTasks(deviceID, request)
	case "message":
		return s.phoneMessage(deviceID, request.ID, body)
	case "chat.export":
		// The page's export has no replay guard.
		var in exportInput
		if err := phoneDecode(body, &in); err != nil {
			return decodeRefusal(err)
		}
		return s.exportTables(c, in)
	case "chat.retry":
		return phoneOp(s, c, body, s.retry)
	case "stop":
		return phoneOp(s, c, body, s.stopRun)
	case "approve":
		return phoneOp(s, c, body, s.decideCall)
	case "state":
		return s.phoneState(c, "")
	case "resync":
		// One session's state. The route stands for the same read the page makes.
		return s.phoneState(c, resyncSession(body))
	case "chat.close", "chat.reopen", "chat.archive", "chat.unarchive":
		var asked struct {
			SessionID string `json:"session_id"`
		}
		if !decodePhoneFields(body, &asked) || !phoneChatID(asked.SessionID) {
			return problem(http.StatusBadRequest, "a chat action requires only session_id")
		}
		if s.replay != nil {
			return replayReply()
		}
		switch request.Route {
		case "chat.close":
			return s.chatAnswer(s.chats.Close(asked.SessionID))
		case "chat.reopen":
			return s.chatAnswer(s.chats.Reopen(asked.SessionID))
		case "chat.archive":
			return s.chatAnswer(s.chats.Act(c.ctx, chats.TreeInput{Action: "archive", ID: asked.SessionID}, c.paired))
		}
		return s.chatAnswer(s.chats.Act(c.ctx, chats.TreeInput{Action: "restore", ID: asked.SessionID}, c.paired))
	case "chat.folder.add", "chat.folder.remove", "chat.folder.browse":
		return s.phoneFolderRoute(request)
	case "chat.move":
		var asked struct {
			SessionID string  `json:"session_id"`
			Folder    *string `json:"folder"`
			Confirm   bool    `json:"confirm"`
		}
		if !decodePhoneFields(body, &asked) || !phoneChatID(asked.SessionID) {
			return problem(http.StatusBadRequest, "invalid_chat_move")
		}
		if asked.Folder == nil {
			return problem(http.StatusBadRequest, "chat_folder_invalid")
		}
		if s.replay != nil {
			return replayReply()
		}
		return s.chatAnswer(s.chats.Act(c.ctx, chats.TreeInput{Action: "move", ID: asked.SessionID, Folder: *asked.Folder, Confirm: asked.Confirm}, c.paired))
	case "chat.archived":
		if !decodePhoneFields(body, &struct{}{}) {
			return problem(http.StatusBadRequest, "an archived list request carries an empty object")
		}
		return s.chatAnswer(s.chats.Archived())
	case "chat.delete.all":
		var asked chats.DeleteAllInput
		if !decodePhoneFields(body, &asked) || !asked.Confirm {
			return problem(http.StatusBadRequest, "Delete all requires an explicit confirmation")
		}
		if s.replay != nil {
			return replayReply()
		}
		return s.chatAnswer(s.chats.DeleteAll(c.ctx, asked, c.paired))
	case "chat.search":
		var asked struct {
			Query string `json:"query"`
		}
		if !decodePhoneFields(body, &asked) {
			return problem(http.StatusBadRequest, "chat search requires only query")
		}
		return s.chatAnswer(s.chats.Search(asked.Query, c.paired))
	case "notification.target":
		// item 344: a tapped phone asks which response its last alert for a chat
		// was for; the push itself stays {kind, chat_id, notice}.
		var asked struct {
			ChatID string `json:"chat_id"`
		}
		if !decodePhoneFields(body, &asked) || strings.TrimSpace(asked.ChatID) == "" {
			return problem(http.StatusBadRequest, "notification.target requires only chat_id")
		}
		return s.alertTarget(asked.ChatID)
	case "tool":
		// The tool's name arrives as a field for the same reason the route set is
		// closed: a device never composes a path.
		var named struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(body, &named); err != nil || strings.TrimSpace(named.Name) == "" {
			return problem(http.StatusBadRequest, "the tool route needs a name")
		}
		if strings.ContainsAny(named.Name, "/?#%") {
			return problem(http.StatusBadRequest, "a tool name is a name, not a path")
		}
		if dotSegment(named.Name) {
			return movedReply()
		}
		return phoneOp(s, c, body, func(c caller, in toolInput) reply { return s.switchTool(c, named.Name, in) })
	case "chat.create", "model.start", "model.stop":
		// A phone may choose one advertised agent, while released clients may still
		// name a connection and receive the deterministic compatibility mapping.
		if len(body) > 0 && string(body) != "null" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				return problem(http.StatusBadRequest, "the chat.create body is not an object")
			}
			for name := range fields {
				if (request.Route != "chat.create" && name != "connection_id") || (request.Route == "chat.create" && name != "label" && name != "connection_id" && name != "agent_id" && name != "folder") {
					return problem(http.StatusBadRequest, request.Route+" does not carry "+name)
				}
			}
			if raw, found := fields["folder"]; found {
				var folder *string
				if json.Unmarshal(raw, &folder) != nil || folder == nil {
					return problem(http.StatusBadRequest, "chat_folder_invalid")
				}
			}
		}
		if request.Route == "chat.create" {
			return phoneOp(s, c, body, chatOp(s, s.chats.Create))
		}
		start := request.Route == "model.start"
		return phoneOp(s, c, body, func(_ caller, in modelControlInput) reply { return s.startOrStopModel(start, in) })
	case "chat.rename", "chat.delete":
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return problem(http.StatusBadRequest, "the "+request.Route+" body is not an object")
		}
		var sessionID string
		if raw := fields["session_id"]; json.Unmarshal(raw, &sessionID) != nil || strings.TrimSpace(sessionID) == "" || strings.ContainsAny(sessionID, "/\\?#%") {
			return problem(http.StatusBadRequest, request.Route+" needs a session_id")
		}
		var label string
		if request.Route == "chat.rename" {
			if raw := fields["label"]; json.Unmarshal(raw, &label) != nil || strings.TrimSpace(label) == "" {
				return problem(http.StatusBadRequest, "chat.rename needs a label")
			}
		}
		for name := range fields {
			if request.Route == "chat.rename" && name != "session_id" && name != "label" {
				return problem(http.StatusBadRequest, "chat.rename carries session_id and label only; it does not carry "+name)
			}
			if request.Route == "chat.delete" && name != "session_id" {
				return problem(http.StatusBadRequest, "chat.delete carries session_id only; it does not carry "+name)
			}
		}
		if dotSegment(sessionID) {
			return movedReply()
		}
		if s.replay != nil {
			return replayReply()
		}
		if request.Route == "chat.rename" {
			return s.changeChat(c, sessionID, chatChange{Label: &label})
		}
		return s.chatAnswer(s.chats.Remove(sessionID))
	case "chat.history":
		var history struct {
			SessionID string `json:"session_id"`
			Before    *int   `json:"before"`
		}
		if err := json.Unmarshal(body, &history); err != nil || strings.TrimSpace(history.SessionID) == "" || strings.ContainsAny(history.SessionID, "/\\?#%") {
			return problem(http.StatusBadRequest, "chat.history needs a session_id")
		}
		before := ""
		if history.Before != nil {
			if *history.Before < 0 {
				return problem(http.StatusBadRequest, "chat.history before must be non-negative")
			}
			before = strconv.Itoa(*history.Before)
		}
		if dotSegment(history.SessionID) {
			return movedReply()
		}
		return s.chatHistory(c, history.SessionID, "", before)
	}
	return problem(http.StatusNotImplemented, "this desktop does not publish the route "+request.Route)
}

const chatAgentCapability = "chat.agent/1"

// A paired phone can select an advertised agent, but cannot use the
// general session update endpoint or obtain its full local snapshot.
func (s *Server) phoneChatAgent(c caller, body json.RawMessage) reply {
	var asked struct {
		SessionID string `json:"session_id"`
		AgentID   string `json:"agent_id"`
	}
	if !decodePhoneFields(body, &asked) || !phoneChatID(asked.SessionID) || strings.TrimSpace(asked.AgentID) == "" {
		return problem(http.StatusBadRequest, "chat.agent needs session_id and agent_id")
	}
	if s.replay != nil {
		return replayReply()
	}
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	item, ok := s.registry.Get(asked.SessionID)
	if !ok {
		return problem(http.StatusNotFound, "session not found")
	}
	// The PC also accepts historical aliases. Phones receive only stable IDs.
	// Validate before a running chat can queue an invalid replacement.
	agent, ok := s.ConfigSnapshot().Agent(asked.AgentID)
	if !ok || agent.StableID() != asked.AgentID {
		return problem(http.StatusBadRequest, "agent_id: unknown agent "+asked.AgentID)
	}
	if item.IsClosed() {
		return problem(http.StatusConflict, "session is closed")
	}
	out := s.changeChat(c, asked.SessionID, chatChange{AgentID: &asked.AgentID})
	response := map[string]string{"session_id": asked.SessionID, "agent_id": asked.AgentID}
	switch out.status {
	case http.StatusAccepted:
		response["status"] = "pending"
	case http.StatusOK:
	default:
		if message, ok := out.body.(map[string]string); ok {
			switch reason := message["error"]; reason {
			case "session not found", "session is running", "session is closed", "read-only history", "chat changed while selecting its agent or connection. Try again.":
				return problem(out.status, reason)
			}
		}
		return problem(out.status, "The agent could not be selected. Check its connection on the PC.")
	}
	return jsonReply(out.status, response)
}

// phoneState is the page's state read, for a phone: its list, or the one chat it names.
func (s *Server) phoneState(c caller, selected string) reply {
	started := time.Now()
	out := s.stateReply(c, selected)
	if out.raw != nil {
		s.noteState(len(out.raw)+1, started)
	}
	return out
}

func (s *Server) dispatchChatOpen(request appRequestUnit, live *phoneStreamState) []byte {
	s.agentChangeMu.RLock()
	defer s.agentChangeMu.RUnlock()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(request.Body, &fields); err != nil {
		return s.appProblem(request.ID, http.StatusBadRequest, "the chat.open body is not an object")
	}
	for name := range fields {
		if name != "session_id" && name != "have" && name != "accepts" {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat.open carries session_id, have and accepts only; it does not carry "+name)
		}
	}
	// item 3bq: a phone that lists "permissions" in accepts is sent the /permissions patch
	var accepts []string
	if raw, present := fields["accepts"]; present && (json.Unmarshal(raw, &accepts) != nil || len(accepts) > 16) {
		return s.appProblem(request.ID, http.StatusBadRequest, "chat.open accepts is a list of words")
	}
	display := slices.Contains(accepts, frame.DisplayStyle)
	permissions := slices.Contains(accepts, "permissions")
	if live != nil {
		live.setCapabilities(permissions, display)
	}
	var sessionID string
	if json.Unmarshal(fields["session_id"], &sessionID) != nil || strings.ContainsAny(sessionID, "/\\?#%") {
		return s.appProblem(request.ID, http.StatusBadRequest, "chat.open needs a valid session_id")
	}
	epoch := uint64(0)
	if live != nil {
		epoch = live.begin(sessionID)
		defer live.abortUnlessPrepared(epoch)
		if watcher, ok := s.notifications.(interface{ PhoneOpened(string) }); ok {
			defer watcher.PhoneOpened(sessionID)
		}
	}
	answer := map[string]any{"session_id": sessionID}
	var caps []string
	if sessionID != "" && slices.Contains(accepts, chatAgentCapability) {
		caps = append(caps, chatAgentCapability)
	}
	if slices.Contains(accepts, "files.list/1") {
		caps = append(caps, "files.list/1")
	}
	if len(caps) > 0 {
		answer["capabilities"] = caps
	}
	if sessionID == "" {
		answer["patches"], answer["cursor"] = []projection.Patch{}, projection.Cursor{}
		if live != nil {
			live.prepare(epoch, projection.Cursor{})
		}
		return s.appResponse(request.ID, http.StatusOK, answer)
	}
	if s.projector == nil || s.writers == nil {
		return s.appProblem(request.ID, http.StatusNotFound, "chat not found")
	}
	current, _, source, status := s.openProjectedChatFrom(sessionID, phoneOpen)
	if request.opening != nil {
		request.opening.source = source
	}
	if status == "error" {
		return s.appProblem(request.ID, http.StatusInternalServerError, "could not read chat history")
	}
	if status != "ok" {
		return s.appProblem(request.ID, http.StatusNotFound, "chat not found")
	}
	var have *projection.Cursor
	if raw, present := fields["have"]; present && string(raw) != "null" {
		have = &projection.Cursor{}
		var cursorFields map[string]json.RawMessage
		if json.Unmarshal(raw, have) != nil || json.Unmarshal(raw, &cursorFields) != nil || have.Generation == "" || have.Offset < 0 {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat.open have needs generation and offset")
		}
		for name := range cursorFields {
			if name != "generation" && name != "offset" {
				return s.appProblem(request.ID, http.StatusBadRequest, "chat.open have carries generation and offset only")
			}
		}
	}
	// A matching cursor already names the validated current journal boundary.
	// Replaying the entire cold journal a second time cannot add any patches.
	if have != nil && *have == current.Cursor {
		answer["patches"], answer["cursor"] = []projection.Patch{}, current.Cursor
		if live != nil {
			live.prepare(epoch, current.Cursor)
		}
		return s.appResponse(request.ID, http.StatusOK, answer)
	}
	sessions := map[string]projection.Snapshot{sessionID: current}
	s.decorateChatList(sessions)
	s.chats.PlacePhoneChats(sessions)
	bounded := s.firstScreenSessions(map[string]projection.Snapshot{sessionID: sessions[sessionID]}, sessionID)[sessionID]
	bounded = phoneaccess.StatusSnapshot(bounded)
	if display {
		bounded = s.displaySnapshot(sessionID, bounded)
	}
	if have != nil && have.Generation == current.Cursor.Generation && have.Offset <= current.Cursor.Offset {
		snapshotBytes, _ := json.Marshal(bounded)
		var patches []projection.Patch
		if current.Cursor.Offset-have.Offset <= int64(len(snapshotBytes)) {
			patches = s.projector.RecentPatches(sessionID, *have, current.Cursor)
		}
		if len(patches) > 0 {
			for i, patch := range patches {
				patches[i] = phoneaccess.StatusPatch(patch, permissions)
				if display {
					patches[i] = s.displayPatch(patches[i])
				}
			}
			patchBytes, _ := json.Marshal(patches)
			if len(patchBytes) < len(snapshotBytes) {
				answer["patches"], answer["cursor"] = patches, current.Cursor
				if live != nil {
					live.prepare(epoch, current.Cursor)
				}
				return s.appResponse(request.ID, http.StatusOK, answer)
			}
		}
	}
	answer["snapshot"] = bounded
	if live != nil {
		live.prepare(epoch, current.Cursor)
	}
	return s.appResponse(request.ID, http.StatusOK, answer)
}

// dispatchChatListPage answers chat.list.page (item 2wy): the n chats after the
// cursor a list snapshot or page gave, each row as the join sends it.
func (s *Server) dispatchChatListPage(request appRequestUnit, live *phoneStreamState) []byte {
	var asked struct {
		Before string `json:"before"`
		N      int    `json:"n"`
	}
	if json.Unmarshal(request.Body, &asked) != nil || asked.Before == "" {
		return s.appProblem(request.ID, http.StatusBadRequest, "chat.list.page needs before, the next cursor a list snapshot or page gave")
	}
	if asked.N <= 0 || asked.N > deviceListPage {
		asked.N = deviceListPage
	}
	sessions := map[string]projection.Snapshot{}
	if s.projector != nil {
		sessions = s.projector.CurrentList("-")
		s.decorateChatList(sessions)
		s.chats.OmitArchived(sessions)
		s.chats.PlacePhoneChats(sessions)
	}
	page, next, ok := deviceChatPage(sessions, "", asked.Before, asked.N)
	if !ok {
		return s.appProblem(request.ID, http.StatusBadRequest, "chat.list.page before is not a cursor this desktop gave")
	}
	if live != nil {
		for id := range page {
			live.listed.add(id)
		}
	}
	return s.appResponse(request.ID, http.StatusOK, map[string]any{"sessions": s.firstScreenDeviceSessions(page, "-"), "next": listOrNone(next)})
}

var decodePhoneFields = phoneaccess.DecodeFields

func phoneChatID(id string) bool {
	return strings.TrimSpace(id) != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\?#%")
}

const phoneFileLimit = 4 << 20

func (s *Server) uploadPhoneAttachment(deviceID string, request appRequestUnit) []byte {
	var asked struct {
		CaptureID   string  `json:"capture_id,omitempty"`
		Flow        string  `json:"flow,omitempty"`
		Photo       string  `json:"photo_request,omitempty"`
		Instruction string  `json:"instruction,omitempty"`
		SessionID   string  `json:"session_id"`
		Name        string  `json:"name"`
		Content     *string `json:"content"`
		Bytes       *int64  `json:"bytes"`
		Offset      *int64  `json:"offset"`
		Transfer    string  `json:"transfer"`
	}
	if !decodePhoneFields(request.Body, &asked) {
		return s.appProblem(request.ID, 400, "invalid upload")
	}
	isCapture := asked.CaptureID != ""
	if isCapture {
		if !capture.ValidID(asked.CaptureID) || asked.Name != "" || (asked.SessionID != "" && !phoneChatID(asked.SessionID)) || len(asked.Instruction) > 65536 || (asked.SessionID == "" && asked.Instruction != "") ||
			(asked.Flow != "" && (!skills.ValidCaptureFlowName(asked.Flow) || asked.SessionID != "")) ||
			(asked.Photo != "" && (!phoneaccess.ValidPhotoID(asked.Photo) || asked.SessionID == "" || asked.Instruction != "")) {
			return s.appProblem(request.ID, 400, "invalid capture destination")
		}
		s.agentChangeMu.Lock()
		defer s.agentChangeMu.Unlock()
	} else if !phoneChatID(asked.SessionID) || !phoneaccess.FileName(asked.Name) || asked.Instruction != "" || asked.Flow != "" || asked.Photo != "" {
		return s.appProblem(request.ID, http.StatusBadRequest, "attachment upload requires a chat, simple file name and content")
	}
	if asked.Bytes != nil && *asked.Bytes > phoneaccess.TransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Content == nil {
		return s.appProblem(request.ID, http.StatusBadRequest, "attachment content is required")
	}
	size := int64(base64.RawURLEncoding.DecodedLen(len(*asked.Content)))
	if size > phoneaccess.TransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Offset != nil {
		if asked.Bytes == nil || *asked.Bytes < 0 || *asked.Offset < 0 || *asked.Offset > *asked.Bytes || size > *asked.Bytes-*asked.Offset || size > phoneaccess.ChunkSize || (size == 0 && *asked.Bytes != 0) {
			return s.appProblem(request.ID, 400, "invalid file chunk")
		}
		if *asked.Bytes > s.ConfigSnapshot().Tools.Attachments.MaxBytes {
			return s.appProblem(request.ID, 413, "attachment exceeds the upload limit")
		}
		if asked.SessionID != "" && s.registry == nil {
			return s.appProblem(request.ID, 404, "chat not found")
		}
		if asked.SessionID != "" {
			if _, ok := s.registry.Get(asked.SessionID); !ok {
				return s.appProblem(request.ID, 404, "chat not found")
			}
		}
		chunk, err := base64.RawURLEncoding.Strict().DecodeString(*asked.Content)
		if err != nil {
			return s.appProblem(request.ID, 400, "invalid attachment encoding")
		}
		// item 3bx: each upload has its own spool, so captures a phone held while the PC was
		// away and sends together no longer cancel each other
		spool := &s.phone.Uploads
		spool.Mu.Lock()
		defer spool.Mu.Unlock()
		key := phoneaccess.TransferKey{Device: deviceID, Chat: asked.SessionID, Name: asked.Name, Size: *asked.Bytes, Transfer: asked.Transfer}
		if isCapture {
			key.Exchange = s.profileRoot()
			key.Digest = asked.CaptureID
			key.Run = asked.Instruction
			key.Flow = asked.Flow
			key.Photo = asked.Photo
		}
		var t *phoneaccess.Transfer
		if *asked.Offset == 0 {
			if spool.Live(deviceID) >= phoneaccess.UploadsPerPairing {
				return s.appProblem(request.ID, 409, "file transfer busy")
			}
			key.Transfer = request.ID
			t = &phoneaccess.Transfer{}
			t.Mu.Lock()
			defer t.Mu.Unlock()
			if err := t.Begin(key); err != nil {
				return s.appProblem(request.ID, 500, "could not stage file")
			}
			spool.Add(key.Transfer, t)
		} else if t = spool.Open[asked.Transfer]; t != nil {
			t.Mu.Lock()
			defer t.Mu.Unlock()
		}
		if t == nil || t.File == nil || t.Key != key {
			return s.appProblem(request.ID, 409, "file chunk out of sequence")
		}
		if t.Offset != *asked.Offset {
			// item 3bx: say where the PC is, so the phone resumes rather than restarting
			return s.appResponse(request.ID, 409, map[string]any{"error": "file chunk out of sequence", "next": t.Offset, "transfer": key.Transfer})
		}
		if _, err := t.File.Write(chunk); err != nil {
			t.Clear()
			delete(spool.Open, key.Transfer)
			return s.appProblem(request.ID, 500, "could not stage file")
		}
		t.Offset += size
		if t.Offset < key.Size {
			t.Touch()
			return s.appResponse(request.ID, 202, map[string]any{"next": t.Offset, "transfer": key.Transfer})
		}
		defer func() { t.Clear(); delete(spool.Open, key.Transfer) }()
		if isCapture {
			if asked.Photo != "" {
				return s.receivePhonePhoto(deviceID, request, asked.SessionID, asked.Photo, asked.CaptureID, io.NewSectionReader(t.File, 0, t.Offset), t.Offset)
			}
			return s.receiveCapture(deviceID, request, asked.CaptureID, capture.Destination{Chat: asked.SessionID, Instruction: asked.Instruction, Flow: asked.Flow, Pairing: deviceID}, io.NewSectionReader(t.File, 0, t.Offset), t.Offset)
		}
		return s.storePhoneAttachment(deviceID, request, asked.SessionID, asked.Name, io.NewSectionReader(t.File, 0, t.Offset))
	}
	if asked.Bytes != nil && *asked.Bytes != size {
		return s.appProblem(request.ID, http.StatusBadRequest, "attachment byte count mismatch")
	}
	maxBytes := min(int64(phoneFileLimit), s.ConfigSnapshot().Tools.Attachments.MaxBytes)
	if size > maxBytes {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "attachment exceeds the upload limit")
	}
	content, err := base64.RawURLEncoding.Strict().DecodeString(*asked.Content)
	if err != nil {
		return s.appProblem(request.ID, http.StatusBadRequest, "invalid attachment encoding")
	}
	if isCapture {
		if asked.Photo != "" {
			return s.receivePhonePhoto(deviceID, request, asked.SessionID, asked.Photo, asked.CaptureID, bytes.NewReader(content), int64(len(content)))
		}
		return s.receiveCapture(deviceID, request, asked.CaptureID, capture.Destination{Chat: asked.SessionID, Instruction: asked.Instruction, Flow: asked.Flow, Pairing: deviceID}, bytes.NewReader(content), int64(len(content)))
	}
	return s.storePhoneAttachment(deviceID, request, asked.SessionID, asked.Name, bytes.NewReader(content))
}

// storePhoneAttachment is the page's attachment store for a phone's file, with the
// limits the page's form reader applies to its fields.
func (s *Server) storePhoneAttachment(deviceID string, request appRequestUnit, chat, name string, content io.Reader) []byte {
	if s.replay != nil {
		return s.phoneReply(request.ID, replayReply())
	}
	maxBytes := s.ConfigSnapshot().Tools.Attachments.MaxBytes
	if len(chat) > 256 {
		return s.phoneReply(request.ID, errorReply(http.StatusBadRequest, "invalid session_id", "session_id"))
	}
	data, err := io.ReadAll(io.LimitReader(content, maxBytes+1))
	if err != nil {
		return s.phoneReply(request.ID, errorReply(http.StatusBadRequest, "read attachment", "file"))
	}
	if int64(len(data)) > maxBytes {
		return s.phoneReply(request.ID, errorReply(http.StatusRequestEntityTooLarge, fmt.Sprintf("attachment is %d bytes; limit is %d bytes", len(data), maxBytes), "file"))
	}
	return s.phoneReply(request.ID, s.attach(phoneCaller(deviceID, ""), chat, "", name, data))
}

func (s *Server) appProblem(id string, status int, detail string) []byte {
	return s.appResponse(id, status, map[string]string{"error": detail})
}
