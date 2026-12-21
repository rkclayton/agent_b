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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"harness/internal/capture"
	"harness/internal/permissionpolicy"
	"harness/internal/projection"
	"harness/internal/skills"
)

type pairedDeviceContextKey struct{}
type pairedSubmitRequestKey struct{}

func pairedDeviceAuthenticated(r *http.Request) bool {
	_, ok := r.Context().Value(pairedDeviceContextKey{}).(string)
	return ok
}

// THE DISPATCHER.
//
// Every route docs/app-message-v1.md names is served by calling THE SAME HANDLER the
// local page calls. There is no second implementation of anything: a unit arrives over
// the broker session, becomes an in-process HTTP request against this server's own mux,
// and its response becomes a unit again. If the desktop's behaviour changes, the phone's
// changes with it, because it is the same code.
//
// THE PHONE'S IDENTITY, not the operator's browser. The request carries the broker-paired
// device's id in its context and no mutation token — the document is explicit that a
// device never learns one.
// Authority on this transport is the pairing, and revoking it ends every request.
//
// A CONTROL-PLANE PATH under this runs in the harness process, and no tool
// process is anywhere near it or the session it answers.

// appMessageRoutes is the closed set. A route name is not a URL path, so a device cannot
// compose a path this desktop never published; anything not in this table is answered
// 501 rather than guessed at.
var appMessageRoutes = map[string]struct {
	method string
	path   string
}{
	"message":                {http.MethodPost, "/api/message"},
	"chat.export":            {http.MethodPost, "/api/message/export"},
	"chat.retry":             {http.MethodPost, "/api/message/retry"},
	"stop":                   {http.MethodPost, "/api/stop"},
	"approve":                {http.MethodPost, "/api/approve"},
	"tool":                   {http.MethodPost, "/api/tools/"},
	"state":                  {http.MethodGet, "/api/state"},
	"resync":                 {http.MethodGet, "/api/state"},
	"chat.create":            {http.MethodPost, "/api/sessions"},
	"chat.move":              {http.MethodPost, "/api/chats/tree"},
	"chat.open":              {http.MethodPost, ""},
	"chat.rename":            {http.MethodPost, "/api/sessions/"},
	"chat.delete":            {http.MethodDelete, "/api/sessions/"},
	"chat.close":             {http.MethodPost, "/api/sessions/"},
	"chat.reopen":            {http.MethodPost, "/api/sessions/"},
	"chat.archive":           {http.MethodPost, "/api/chats/tree"},
	"chat.unarchive":         {http.MethodPost, "/api/chats/tree"},
	"chat.archived":          {http.MethodGet, "/api/chats/tree"},
	"chat.delete.all":        {http.MethodPost, "/api/chats/delete-all"},
	"chat.search":            {http.MethodGet, "/api/chats/search"},
	"notification.target":    {http.MethodGet, "/api/notifications/target"},
	"chat.file":              {http.MethodPost, ""},
	"capture.list":           {http.MethodPost, ""},
	"capture.send":           {http.MethodPost, ""},
	"capture.remove":         {http.MethodPost, ""},
	"capture.flows":          {http.MethodPost, ""},
	"capture.status":         {http.MethodPost, ""},
	"capture.routes":         {http.MethodPost, ""},
	"capture.batch.deliver":  {http.MethodPost, ""},
	"capture.batch.status":   {http.MethodPost, ""},
	"photo.answer":           {http.MethodPost, ""},
	"chat.attachment.upload": {http.MethodPost, "/api/attachments"},
	"chat.history":           {http.MethodGet, "/api/sessions/"},
	"chat.list.page":         {http.MethodPost, ""},
	"chat.permissions":       {http.MethodPost, ""},
	"chat.mirror":            {http.MethodPost, ""},
	"chat.mirror.since":      {http.MethodPost, ""},
	"chat.mirror.take":       {http.MethodPost, ""},
	"skill.author":           {http.MethodPost, ""},
	"model.start":            {http.MethodPost, "/api/model/start"},
	"model.stop":             {http.MethodPost, "/api/model/stop"},
	"phone.access":           {http.MethodPost, ""},
	"phone.setting.set":      {http.MethodPost, ""},
	"phone.folder.list":      {http.MethodPost, ""},
	"phone.file.pull":        {http.MethodPost, ""},
	"phone.file.send":        {http.MethodPost, ""},
}

type appRequestUnit struct {
	V     int             `json:"v"`
	Kind  string          `json:"kind"`
	ID    string          `json:"id"`
	Route string          `json:"route"`
	Body  json.RawMessage `json:"body"`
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
	mu      sync.Mutex
	entries map[appRequestKey]*list.Element
	order   list.List
	bytes   int
	now     func() time.Time
}

func (c *appRequestCache) removeOldest() {
	e := c.order.Front()
	r := e.Value.(appRequestReply)
	delete(c.entries, r.key)
	c.bytes -= len(r.answer) + len(r.key.pairing) + 32
	c.order.Remove(e)
}

// Execution is serialized with lookup: concurrent duplicates share one result,
// without an unbounded collection of in-flight requests. Each expiry/eviction
// removes one entry; no collection is rebuilt on a request path.
func (c *appRequestCache) run(pairing, id string, execute func() []byte) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	for e := c.order.Front(); e != nil && now.Sub(e.Value.(appRequestReply).at) >= appRequestLifetime; e = c.order.Front() {
		c.removeOldest()
	}
	key := appRequestKey{pairing, sha256.Sum256([]byte(id))}
	if e := c.entries[key]; e != nil {
		return append([]byte(nil), e.Value.(appRequestReply).answer...), true
	}
	answer := execute()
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
	var request appRequestUnit
	if err := json.Unmarshal(unit, &request); err != nil {
		return s.appProblem("", http.StatusBadRequest, "the unit is not valid JSON")
	}
	if request.V != 1 || request.Kind != "request" || request.ID == "" {
		return s.appProblem(request.ID, http.StatusBadRequest, "the unit is not an app-message v1 request")
	}
	if phoneAccessRoute(request.Route) {
		// The scope is checked on every part, including retries after revocation.
		return s.scopedPhoneAccess(deviceID, request)
	}
	if (request.Route == "chat.move" || phoneCreateNamesFolder(request)) && !s.phoneChatFolderScope(deviceID) {
		return s.appProblem(request.ID, http.StatusForbidden, "chat_scope_required")
	}
	cacheID := request.ID
	if request.Route == "chat.attachment.upload" {
		var upload struct {
			CaptureID string `json:"capture_id"`
		}
		if json.Unmarshal(request.Body, &upload) == nil && upload.CaptureID != "" {
			digest := sha256.Sum256(request.Body)
			cacheID = fmt.Sprintf("%s:%x", request.ID, digest)
		}
	}
	answer, cached := s.appRequests.run(deviceID, cacheID, func() []byte { return s.executeAppMessage(deviceID, request, live) })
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
	route, known := appMessageRoutes[request.Route]
	if !known {
		// The document's own rule: a route this desktop did not publish is 501, which
		// is what makes adding one compatible.
		return s.appProblem(request.ID, http.StatusNotImplemented, "this desktop does not publish the route "+request.Route)
	}
	if request.Route == "skill.author" {
		return s.dispatchSkillAuthor(request)
	}

	body := request.Body
	path := route.path
	holdEpoch, holdSession := uint64(0), ""
	switch request.Route {
	case "chat.close", "chat.reopen", "chat.archive", "chat.unarchive":
		var asked struct {
			SessionID string `json:"session_id"`
		}
		if !decodePhoneFields(body, &asked) || !phoneChatID(asked.SessionID) {
			return s.appProblem(request.ID, http.StatusBadRequest, "a chat action requires only session_id")
		}
		switch request.Route {
		case "chat.close", "chat.reopen":
			path += url.PathEscape(asked.SessionID) + "/" + strings.TrimPrefix(request.Route, "chat.")
			body = nil
		case "chat.archive", "chat.unarchive":
			action := "archive"
			if request.Route == "chat.unarchive" {
				action = "restore"
			}
			body, _ = json.Marshal(map[string]string{"action": action, "id": asked.SessionID})
		}
	case "chat.move":
		var asked struct {
			SessionID string  `json:"session_id"`
			Folder    *string `json:"folder"`
		}
		if !decodePhoneFields(body, &asked) || !phoneChatID(asked.SessionID) {
			return s.appProblem(request.ID, http.StatusBadRequest, "invalid_chat_move")
		}
		if asked.Folder == nil {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat_folder_invalid")
		}
		body, _ = json.Marshal(map[string]string{"action": "move", "id": asked.SessionID, "folder": *asked.Folder})
	case "chat.archived":
		if !decodePhoneFields(body, &struct{}{}) {
			return s.appProblem(request.ID, http.StatusBadRequest, "an archived list request carries an empty object")
		}
		body = nil
	case "chat.delete.all":
		var asked struct {
			Confirm bool `json:"confirm"`
		}
		if !decodePhoneFields(body, &asked) || !asked.Confirm {
			return s.appProblem(request.ID, http.StatusBadRequest, "Delete all requires an explicit confirmation")
		}
	case "chat.search":
		var asked struct {
			Query string `json:"query"`
		}
		if !decodePhoneFields(body, &asked) {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat search requires only query")
		}
		path += "?q=" + url.QueryEscape(asked.Query)
		body = nil
	case "notification.target":
		// item 344: a tapped phone asks which response its last alert for a chat
		// was for; the push itself stays {kind, chat_id, notice}.
		var asked struct {
			ChatID string `json:"chat_id"`
		}
		if !decodePhoneFields(body, &asked) || strings.TrimSpace(asked.ChatID) == "" {
			return s.appProblem(request.ID, http.StatusBadRequest, "notification.target requires only chat_id")
		}
		path += "?chat_id=" + url.QueryEscape(asked.ChatID)
		body = nil
	case "capture.list", "capture.remove", "capture.send":
		return s.captureAction(deviceID, request)
	case "capture.flows", "capture.status":
		return s.captureJobRequest(deviceID, request)
	case "capture.routes", "capture.batch.deliver", "capture.batch.status":
		return s.captureBatchRequest(deviceID, request)
	case "photo.answer":
		return s.answerPhonePhoto(deviceID, request)
	case "chat.file":
		return s.readPhoneDelivery(deviceID, request)
	case "chat.attachment.upload":
		return s.uploadPhoneAttachment(deviceID, request, path)
	case "tool":
		// The path segment arrives as a field for the same reason the route set is
		// closed: a device never composes a path.
		var named struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(body, &named); err != nil || strings.TrimSpace(named.Name) == "" {
			return s.appProblem(request.ID, http.StatusBadRequest, "the tool route needs a name")
		}
		if strings.ContainsAny(named.Name, "/?#%") {
			return s.appProblem(request.ID, http.StatusBadRequest, "a tool name is a name, not a path")
		}
		path += named.Name
	case "chat.create":
		fallthrough
	case "model.start", "model.stop":
		// A phone may choose one advertised agent, while released clients may still
		// name a connection and receive the deterministic compatibility mapping.
		if len(body) > 0 && string(body) != "null" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				return s.appProblem(request.ID, http.StatusBadRequest, "the chat.create body is not an object")
			}
			for name := range fields {
				if (request.Route != "chat.create" && name != "connection_id") || (request.Route == "chat.create" && name != "label" && name != "connection_id" && name != "agent_id" && name != "folder") {
					return s.appProblem(request.ID, http.StatusBadRequest, request.Route+" does not carry "+name)
				}
			}
			if raw, found := fields["folder"]; found {
				var folder *string
				if json.Unmarshal(raw, &folder) != nil || folder == nil {
					return s.appProblem(request.ID, http.StatusBadRequest, "chat_folder_invalid")
				}
			}
		}
	case "chat.rename", "chat.delete":
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return s.appProblem(request.ID, http.StatusBadRequest, "the "+request.Route+" body is not an object")
		}
		var sessionID string
		if raw := fields["session_id"]; json.Unmarshal(raw, &sessionID) != nil || strings.TrimSpace(sessionID) == "" || strings.ContainsAny(sessionID, "/\\?#%") {
			return s.appProblem(request.ID, http.StatusBadRequest, request.Route+" needs a session_id")
		}
		path += url.PathEscape(sessionID)
		if request.Route == "chat.rename" {
			var label string
			if raw := fields["label"]; json.Unmarshal(raw, &label) != nil || strings.TrimSpace(label) == "" {
				return s.appProblem(request.ID, http.StatusBadRequest, "chat.rename needs a label")
			}
			for name := range fields {
				if name != "session_id" && name != "label" {
					return s.appProblem(request.ID, http.StatusBadRequest, "chat.rename carries session_id and label only; it does not carry "+name)
				}
			}
			body, _ = json.Marshal(map[string]string{"label": label})
		} else {
			for name := range fields {
				if name != "session_id" {
					return s.appProblem(request.ID, http.StatusBadRequest, "chat.delete carries session_id only; it does not carry "+name)
				}
			}
			body = nil
		}
	case "chat.history":
		var history struct {
			SessionID string `json:"session_id"`
			Before    *int   `json:"before"`
		}
		if err := json.Unmarshal(body, &history); err != nil || strings.TrimSpace(history.SessionID) == "" || strings.ContainsAny(history.SessionID, "/\\?#%") {
			return s.appProblem(request.ID, http.StatusBadRequest, "chat.history needs a session_id")
		}
		path += url.PathEscape(history.SessionID) + "/history"
		if history.Before != nil {
			if *history.Before < 0 {
				return s.appProblem(request.ID, http.StatusBadRequest, "chat.history before must be non-negative")
			}
			path += fmt.Sprintf("?before=%d", *history.Before)
		}
		body = nil
	case "resync":
		// One session's state. The route stands for the same GET the page makes.
		var session struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(body, &session); err == nil && session.SessionID != "" {
			path += "?session=" + url.QueryEscape(session.SessionID)
			if live != nil {
				holdSession, holdEpoch = session.SessionID, live.begin(session.SessionID)
				defer live.abortUnlessPrepared(holdEpoch)
			}
		}
		body = nil
	case "state":
		body = nil
	}

	request.Body = body
	answer := s.serveAsPhone(deviceID, request, route.method, path, body)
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

func (s *Server) dispatchChatOpen(request appRequestUnit, live *phoneStreamState) []byte {
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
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
	permissions := slices.Contains(accepts, "permissions")
	if live != nil {
		live.setPermissions(permissions)
	}
	var sessionID string
	if json.Unmarshal(fields["session_id"], &sessionID) != nil || strings.ContainsAny(sessionID, "/\\?#%") {
		return s.appProblem(request.ID, http.StatusBadRequest, "chat.open needs a valid session_id")
	}
	epoch := uint64(0)
	if live != nil {
		epoch = live.begin(sessionID)
		defer live.abortUnlessPrepared(epoch)
	}
	answer := map[string]any{"session_id": sessionID}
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
	current, source, found := s.openChatTimed(sessionID, "phone")
	if !found {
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
	bounded := s.firstScreenSessions(map[string]projection.Snapshot{sessionID: sessions[sessionID]}, sessionID)[sessionID]
	bounded = phoneStatusSnapshot(bounded)
	if have != nil && have.Generation == current.Cursor.Generation && have.Offset <= current.Cursor.Offset {
		base, err := projection.ProjectFileState(source.Path, have.Offset)
		if err == nil && base.Cursor == *have {
			end, patches, tailErr := projection.ProjectTailPatches(source.Path, have.Offset, base)
			for i, patch := range patches {
				patches[i] = phoneStatusPatch(patch, permissions)
			}
			patchBytes, _ := json.Marshal(patches)
			snapshotBytes, _ := json.Marshal(bounded)
			if tailErr == nil && end.Cursor == current.Cursor && len(patchBytes) < len(snapshotBytes) {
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
		s.omitArchivedChats(sessions)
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

func (s *Server) serveAsPhone(deviceID string, request appRequestUnit, method, path string, body json.RawMessage) []byte {
	reader := strings.NewReader("")
	if len(body) > 0 && method != http.MethodGet {
		reader = strings.NewReader(string(body))
	}
	httpRequest := httptest.NewRequest(method, path, reader)
	httpRequest.Header.Set("Content-Type", "application/json")
	return s.servePhoneRequest(deviceID, request, httpRequest)
}

func decodePhoneFields(body json.RawMessage, value any) bool {
	if strings.TrimSpace(string(body)) == "null" {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value) == nil
}

func phoneChatID(id string) bool {
	return strings.TrimSpace(id) != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\?#%")
}

const phoneFileLimit = 4 << 20
const phoneTransferLimit = 500_000_000

func phoneFileName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\:\x00\r\n")
}

func (s *Server) uploadPhoneAttachment(deviceID string, request appRequestUnit, path string) []byte {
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
			(asked.Photo != "" && (!validPhotoID(asked.Photo) || asked.SessionID == "" || asked.Instruction != "")) {
			return s.appProblem(request.ID, 400, "invalid capture destination")
		}
		s.agentChangeMu.Lock()
		defer s.agentChangeMu.Unlock()
	} else if !phoneChatID(asked.SessionID) || !phoneFileName(asked.Name) || asked.Instruction != "" || asked.Flow != "" || asked.Photo != "" {
		return s.appProblem(request.ID, http.StatusBadRequest, "attachment upload requires a chat, simple file name and content")
	}
	if asked.Bytes != nil && *asked.Bytes > phoneTransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Content == nil {
		return s.appProblem(request.ID, http.StatusBadRequest, "attachment content is required")
	}
	size := int64(base64.RawURLEncoding.DecodedLen(len(*asked.Content)))
	if size > phoneTransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Offset != nil {
		if asked.Bytes == nil || *asked.Bytes < 0 || *asked.Offset < 0 || *asked.Offset > *asked.Bytes || size > *asked.Bytes-*asked.Offset || size > phoneChunkSize || (size == 0 && *asked.Bytes != 0) {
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
		spool := &s.phoneUploads
		spool.mu.Lock()
		defer spool.mu.Unlock()
		key := phoneTransferKey{device: deviceID, chat: asked.SessionID, name: asked.Name, size: *asked.Bytes, transfer: asked.Transfer}
		if isCapture {
			key.exchange = s.profileRoot()
			key.digest = asked.CaptureID
			key.run = asked.Instruction
			key.flow = asked.Flow
			key.photo = asked.Photo
		}
		var t *phoneTransfer
		if *asked.Offset == 0 {
			if spool.live(deviceID) >= phoneUploadsPerPairing {
				return s.appProblem(request.ID, 409, "file transfer busy")
			}
			key.transfer = request.ID
			t = &phoneTransfer{}
			t.mu.Lock()
			defer t.mu.Unlock()
			if err := t.begin(key); err != nil {
				return s.appProblem(request.ID, 500, "could not stage file")
			}
			spool.add(key.transfer, t)
		} else if t = spool.open[asked.Transfer]; t != nil {
			t.mu.Lock()
			defer t.mu.Unlock()
		}
		if t == nil || t.file == nil || t.key != key {
			return s.appProblem(request.ID, 409, "file chunk out of sequence")
		}
		if t.offset != *asked.Offset {
			// item 3bx: say where the PC is, so the phone resumes rather than restarting
			return s.appResponse(request.ID, 409, map[string]any{"error": "file chunk out of sequence", "next": t.offset, "transfer": key.transfer})
		}
		if _, err := t.file.Write(chunk); err != nil {
			t.clear()
			delete(spool.open, key.transfer)
			return s.appProblem(request.ID, 500, "could not stage file")
		}
		t.offset += size
		if t.offset < key.size {
			t.touch()
			return s.appResponse(request.ID, 202, map[string]any{"next": t.offset, "transfer": key.transfer})
		}
		defer func() { t.clear(); delete(spool.open, key.transfer) }()
		if isCapture {
			if asked.Photo != "" {
				return s.receivePhonePhoto(deviceID, request, asked.SessionID, asked.Photo, asked.CaptureID, io.NewSectionReader(t.file, 0, t.offset), t.offset)
			}
			return s.receiveCapture(deviceID, request, asked.CaptureID, capture.Destination{Chat: asked.SessionID, Instruction: asked.Instruction, Flow: asked.Flow, Pairing: deviceID}, io.NewSectionReader(t.file, 0, t.offset), t.offset)
		}
		return s.storePhoneAttachment(deviceID, request, path, asked.SessionID, asked.Name, io.NewSectionReader(t.file, 0, t.offset))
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
	return s.storePhoneAttachment(deviceID, request, path, asked.SessionID, asked.Name, bytes.NewReader(content))
}

const phoneChunkSize = 512 << 10

type phoneTransferKey struct {
	device, chat, name, run, digest, transfer, exchange string
	outputID, mime                                      string
	flow, photo                                         string
	index                                               int
	size                                                int64
}

// Each direction holds one private spool. Expiry and Close release interrupted transfers.
type phoneTransfer struct {
	mu      sync.Mutex
	key     phoneTransferKey
	file    *os.File
	offset  int64
	timer   *time.Timer
	expires time.Time
}

func (t *phoneTransfer) begin(key phoneTransferKey) error {
	t.clear()
	file, err := temporaryPhoneFile()
	if err != nil {
		return err
	}
	t.key, t.file = key, file
	t.touch()
	return nil
}

func (t *phoneTransfer) touch() {
	t.expires = time.Now().Add(appRequestLifetime)
	if t.timer != nil {
		t.timer.Reset(appRequestLifetime)
		return
	}
	t.timer = time.AfterFunc(appRequestLifetime, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if !time.Now().Before(t.expires) {
			t.clear()
		}
	})
}

func (t *phoneTransfer) clear() {
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	if t.file != nil {
		t.file.Close()
		t.file = nil
	}
	t.offset = 0
}

// phoneUploadsPerPairing is how many uploads one pairing may have open at once; each idles
// out after appRequestLifetime (item 3bx; it was one for every phone together).
const phoneUploadsPerPairing = 4

type phoneUploadSpool struct {
	mu   sync.Mutex
	open map[string]*phoneTransfer // by transfer id
}

// live counts device's open uploads and forgets those that idled out. Called with mu held.
func (s *phoneUploadSpool) live(device string) int {
	count := 0
	for id, t := range s.open {
		t.mu.Lock()
		gone, mine := t.file == nil, t.key.device == device
		t.mu.Unlock()
		if gone {
			delete(s.open, id)
		} else if mine {
			count++
		}
	}
	return count
}

func (s *phoneUploadSpool) add(id string, t *phoneTransfer) {
	if s.open == nil {
		s.open = map[string]*phoneTransfer{}
	}
	s.open[id] = t
}

func (s *phoneUploadSpool) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.open {
		t.close()
		delete(s.open, id)
	}
}

func (t *phoneTransfer) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
}

func (s *Server) storePhoneAttachment(deviceID string, request appRequestUnit, path, chat, name string, content io.Reader) []byte {
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	contentType := form.FormDataContentType()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := form.WriteField("session_id", chat)
		if err == nil {
			var file io.Writer
			if file, err = form.CreateFormFile("file", name); err == nil {
				_, err = io.Copy(file, content)
			}
		}
		if err == nil {
			err = form.Close()
		}
		writer.CloseWithError(err)
	}()
	httpRequest := httptest.NewRequest(http.MethodPost, path, reader)
	httpRequest.Header.Set("Content-Type", contentType)
	answer := s.servePhoneRequest(deviceID, request, httpRequest)
	reader.Close()
	<-done
	return answer
}

func (s *Server) servePhoneRequest(deviceID string, request appRequestUnit, httpRequest *http.Request) []byte {
	// The broker-paired phone's identity. No mutation token: a device never learns one.
	httpRequest = httpRequest.WithContext(context.WithValue(httpRequest.Context(), pairedDeviceContextKey{}, deviceID))
	if request.Route == "message" {
		httpRequest = httpRequest.WithContext(context.WithValue(httpRequest.Context(), pairedSubmitRequestKey{}, request.ID))
	}
	recorder := httptest.NewRecorder()
	s.appMessageHandler().ServeHTTP(recorder, httpRequest)

	response := appResponseUnit{V: 1, Kind: "response", ID: request.ID, Status: recorder.Code}
	if payload := recorder.Body.Bytes(); len(payload) > 0 && json.Valid(payload) {
		response.Body = payload
	}
	out, err := json.Marshal(response)
	if err != nil {
		return s.appProblem(request.ID, http.StatusInternalServerError, "the response could not be encoded")
	}
	return out
}

// appMessageHandler is the mux WITHOUT the browser and mutation guards: those two are
// about a browser page's CSRF and session cookie, and this transport has neither. The
// authority here is the pairing, which the caller has already established and which
// revocation ends.
func (s *Server) appMessageHandler() http.Handler {
	return s.routes()
}

func (s *Server) appProblem(id string, status int, detail string) []byte {
	return s.appResponse(id, status, map[string]string{"error": detail})
}
