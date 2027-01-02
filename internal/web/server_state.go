package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/chats"
	"harness/internal/config"
	"harness/internal/phoneaccess"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"harness/internal/buildinfo"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/modelinstall"
	"harness/internal/permissionpolicy"
	"harness/internal/projection"
	"harness/internal/recorder"
	"harness/internal/tools"
)

func (s *Server) snapshot() map[string]any {
	if s.replay != nil {
		return s.snapshotWithSessions(s.firstScreenSessions(s.replay.Sessions, ""), true)
	}
	if projector, writers := s.projectionView(); projector != nil && writers != nil {
		sessions := s.currentChatList("", "")
		s.decorateChatList(sessions)
		return s.snapshotWithSessions(s.firstScreenSessions(sessions, ""), false)
	}
	return s.snapshotWithSessions(map[string]projection.Snapshot{}, false)
}

const firstScreenEntries = 50
const firstScreenBytes = 512 << 10
const inlineToolBytes = 2 << 10

func cappedToolText(content string) string {
	if len(content) <= inlineToolBytes {
		return content
	}
	end := inlineToolBytes
	for end > 0 && !utf8.RuneStart(content[end]) {
		end--
	}
	return content[:end]
}

func toolResultSummary(result map[string]any) (map[string]any, bool) {
	preview, _ := result["preview"].(string)
	delegate, delegated := result["delegate"].(map[string]any)
	if len(preview) <= inlineToolBytes && !delegated {
		return result, false
	}
	result = maps.Clone(result)
	if len(preview) > inlineToolBytes {
		result["preview"] = cappedToolText(preview)
	}
	if delegated {
		summary := maps.Clone(delegate)
		delete(summary, "transcript")
		delete(summary, "summary")
		result["delegate"] = summary
	}
	return result, true
}

func toolRowSummaries(chat []projection.ChatEntry) []projection.ChatEntry {
	rows := append([]projection.ChatEntry{}, chat...)
	for i := range rows {
		row := &rows[i]
		if row.Type != "tool" {
			continue
		}
		row.Result, row.DetailDeferred = toolResultSummary(row.Result)
		if len(row.Content) > inlineToolBytes {
			row.ContentBytes = len(row.Content)
			row.DetailDeferred = true
			row.Content = ""
		}
	}
	return rows
}

func summarizeToolBodies(session projection.Snapshot) projection.Snapshot {
	session.Chat = toolRowSummaries(session.Chat)
	session.Messages = append([]events.Message(nil), session.Messages...)
	for i := range session.Messages {
		if session.Messages[i].Role == "tool" {
			session.Messages[i].Content = cappedToolText(session.Messages[i].Content)
		}
	}
	session.Timeline = append([]events.Event(nil), session.Timeline...)
	for i := range session.Timeline {
		event := &session.Timeline[i]
		data, _ := event.Data.(map[string]any)
		switch event.Type {
		case events.SessionCreated:
			// Restore seeds carry a second copy of the whole chat and model
			// history. The timeline row needs only the creation metadata.
			copy := maps.Clone(data)
			delete(copy, "chat")
			delete(copy, "session")
			event.Data = copy
		case events.ToolResult:
			if summary, changed := toolResultSummary(data); changed {
				event.Data = summary
			}
		case events.MessageAppended, events.MessageUpdated:
			switch message := data["message"].(type) {
			case events.Message:
				if message.Role == "tool" && len(message.Content) > inlineToolBytes {
					message.Content = cappedToolText(message.Content)
					copy := maps.Clone(data)
					copy["message"] = message
					event.Data = copy
				}
			case map[string]any:
				content, _ := message["content"].(string)
				if message["role"] == "tool" && len(content) > inlineToolBytes {
					copy, row := maps.Clone(data), maps.Clone(message)
					row["content"] = cappedToolText(content)
					copy["message"] = row
					event.Data = copy
				}
			}
		}
	}
	return session
}

func (s *Server) firstScreenSessions(sessions map[string]projection.Snapshot, selected string) map[string]projection.Snapshot {
	return firstScreen(sessions, selected, false)
}

func (s *Server) firstScreenDeviceSessions(sessions map[string]projection.Snapshot, selected string) map[string]projection.Snapshot {
	return firstScreen(sessions, selected, true)
}

func firstScreen(sessions map[string]projection.Snapshot, selected string, phone bool) map[string]projection.Snapshot {
	if selected == "" {
		for id, candidate := range sessions {
			current, found := sessions[selected]
			if !candidate.Closed && (!found || candidate.CreatedAt > current.CreatedAt || (candidate.CreatedAt == current.CreatedAt && id < selected)) {
				selected = id
			}
		}
	}
	result := make(map[string]projection.Snapshot, len(sessions))
	var lines []string
	if phone {
		lines = make([]string, 0, len(sessions))
	}
	for id, value := range sessions {
		value.HistoryTotal = max(value.HistoryTotal, len(value.Chat))
		value.HistoryStart = value.HistoryTotal
		value.HistoryEnd = value.HistoryTotal
		if id == selected && value.HistoryTotal == len(value.Chat) {
			value.HistoryStart = max(0, len(value.Chat)-firstScreenEntries)
			value.Chat = value.Chat[value.HistoryStart:]
			if value.Chat == nil {
				value.Chat = []projection.ChatEntry{}
			}
			value.Messages = value.Messages[max(0, len(value.Messages)-firstScreenEntries):]
			value.Timeline = value.Timeline[max(0, len(value.Timeline)-firstScreenEntries):]
		} else {
			value.Chat, value.Messages, value.Timeline = nil, nil, nil
		}
		if phone {
			value = phoneaccess.StatusSnapshot(value)
			lines = append(lines, value.LastSaid)
			value.PhoneLastSaid = &lines[len(lines)-1]
		}
		result[id] = value
	}
	return result
}

func withPhoneLastSaid(value projection.Snapshot) projection.Snapshot {
	line := value.LastSaid
	value.PhoneLastSaid = &line
	return value
}

func (s *Server) openingSnapshot(sessions map[string]projection.Snapshot, replay bool) map[string]any {
	return s.openingSnapshotFor(sessions, replay, "")
}

const desktopSessionPage = 32

func (s *Server) openingSnapshotFor(sessions map[string]projection.Snapshot, replay bool, selected string) map[string]any {
	s.decorateChatList(sessions)
	next := ""
	if !replay {
		sessions, next, _ = deviceChatPage(sessions, selected, "", desktopSessionPage)
	}
	result := s.snapshotWithSessions(s.desktopFirstScreenSessions(sessions, "-"), replay)
	result["incremental"] = true
	if host, ok := s.brokerHost().(*BrokerClient); ok && !replay {
		host.mu.Lock()
		if host.lanAdviceLocked() != "" {
			result["lan_advice"] = true
		}
		host.mu.Unlock()
	}
	if next != "" {
		result["sessions_next"] = next
	}
	return result
}

func (s *Server) desktopFirstScreenSessions(sessions map[string]projection.Snapshot, selected string) map[string]projection.Snapshot {
	if selected == "" && s.projector != nil {
		selected = s.projector.DefaultChatID()
	}
	for id, value := range sessions {
		if id != selected {
			value.Budget = events.Budget{}
			value.ProjectContent = ""
			value.ProjectFiles = nil
			value.ProjectNotes = nil
			value.MemoryContent = ""
			value.AgentMemoryContent = ""
			value.Tools = nil
		}
		value.LastActivity = chats.LatestActivity(value)
		sessions[id] = value
	}
	return s.firstScreenSessions(sessions, selected)
}
func (s *Server) snapshotWithSessions(sessions any, replay bool) map[string]any {
	folders := []string{}
	if values, ok := sessions.(map[string]projection.Snapshot); ok {
		if !replay && s.registry != nil {
			for id := range values {
				if !s.registry.Has(id) {
					delete(values, id)
				}
			}
		}
		folders = s.decorateChatList(values)
		sessions = values
	}
	masked := s.ConfigSnapshot().Masked()
	describedShell := tools.NewShell(masked.Shell)
	describedShell.Configure(masked)
	shellDescription := describedShell.Description()
	brokerState := any(map[string]any{"state": "not paired"})
	if host := s.brokerHost(); host != nil {
		brokerState = host.Status()
	}
	standingGrants := any([]any{})
	if s.runner != nil {
		standingGrants = s.runner.Gate().StandingGrants()
	}
	state := map[string]any{
		"phone_watching":    s.watch.visible.Load(),
		"permission_policy": permissionState(permissionpolicy.Read()),
		"sessions":          sessions, "folders": folders, "connections": masked.Connections, "config": masked, "replay": replay,
		"chat_root":                filepath.Join(s.profileRoot(), "chats"),
		"profiles":                 s.profileState(),
		"skills":                   s.skillState(),
		"standing_grants":          standingGrants,
		"process_id":               os.Getpid(),
		"server_started_at":        s.startedAt,
		"agent_connection_changes": s.agentConnectionChanges(),
		"build":                    buildinfo.Current(),
		"update":                   s.currentUpdateState(),
		"broker":                   brokerState,
		"connection_health":        s.checks.Snapshot(),
		"model_states":             s.modelStates(),
		"signature":                s.signatureState(),
		"serving_facts":            servingFacts(filepath.Join(s.roots.Application, "SERVING.md")),
		"flow":                     map[string]any{"stages": events.Stages, "edges": [][2]string{{"assemble", "call_model"}, {"call_model", "parse"}, {"parse", "dispatch"}, {"dispatch", "execute"}, {"execute", "append"}, {"append", "assemble"}}},
		"tools": toolInventory(map[string]string{
			"read_file":      "Read numbered local UTF-8 text by byte offset and limit. When more is true, pass returned next_offset as offset to advance. Unlike fetch_url, it reads the filesystem.",
			"list_dir":       "List entries under local directory path to depth. Unlike search, it enumerates contents without a pattern.",
			"write_file":     (&tools.WriteFile{}).Description(),
			"edit_file":      "Replace one exact, unique old_string in path with new_string. Unlike write_file, it avoids reproducing the whole file.",
			"search":         (&tools.Search{}).Description(),
			"shell":          shellDescription,
			"remember":       "Save note as durable folder memory for future sessions. Call recall first to avoid duplicates; unlike recall, remember writes.",
			"recall":         "Read all durable folder notes; takes no arguments. Use before remember to avoid duplicates; unlike recall, remember never writes.",
			"fetch_url":      "Fetch untrusted public HTTP(S) text by byte offset and limit. When more is true, pass returned next_offset as offset to advance. Unlike read_file, it uses the network.",
			"web_search":     (&tools.WebSearch{}).Description(),
			"run_script":     tools.NewRunScript(tools.NewShell(masked.Shell)).Description(),
			"call_service":   tools.NewCallService(masked.Services).Description(),
			"delegate":       (&tools.Delegate{}).Description(),
			"cronjob":        (&tools.Cronjob{}).Description(),
			"image":          (&tools.Image{}).Description(),
			"todo":           (&tools.Todo{}).Description(),
			"ask":            (&tools.Ask{}).Description(),
			"process":        (&tools.Process{}).Description(),
			"code":           (&tools.Code{}).Description(),
			"visualization":  (&tools.Visualization{}).Description(),
			"ask_photo":      tools.NewAskPhoto().Description(),
			"ask_network":    (tools.AskNetwork{}).Description(),
			"agent_skill":    (tools.AgentSkill{}).Description(),
			"screen_picture": tools.NewScreenPicture().Description(),
		}),
	}
	if s.headless {
		state["headless"] = true
		if s.nativeDesktop {
			state["native_desktop"] = true
		}
	}
	return state
}

// toolInventory is state.tools: the toolset's names in its own order, the
// names the tool handler and an agent's toolset use (item 2wt).
func toolInventory(descriptions map[string]string) []map[string]string {
	inventory := make([]map[string]string, 0, len(descriptions))
	for _, name := range config.FullToolset() {
		inventory = append(inventory, map[string]string{"name": name, "description": descriptions[name]})
	}
	return inventory
}

// deviceStateKeys is the one list of what a paired device's state carries (item
// 2wx): what the phones read and nothing else. docs/app-message-v1.md quotes it and
// a test holds them equal.
var deviceStateKeys = []string{
	"agents",            // the Android settings sheet
	"connections",       // the Android settings sheet
	"folder_paths",      // working folder labels to desktop paths
	"folders",           // the iOS chat list
	"next",              // the cursor chat.list.page takes, null when none is left (2wy)
	"permission_policy", // effective chat permissions available on this PC
	"sessions",          // the iOS chat list: running, waiting and the newest deviceListPage
	"total",             // how many chats the PC keeps (2wy)
}

type chatReadRoute uint8

const (
	desktopRead chatReadRoute = iota
	phoneOpen
	phoneResync
	phoneHistory
)

// Local counts only. The shared intake has no route field for this failure.
func (s *Server) countMissingHistory(route chatReadRoute) {
	name := [...]string{"desktop", "chat.open", "resync", "chat.history"}[route]
	log.Printf("chat history missing route=%s count=%d", name, s.missingHistory[route].Add(1))
}

// openProjectedChat projects only the requested chat when a restart has left
// its operational journal ready but no browser or phone has subscribed yet.
// openChatTimed is openProjectedChat for a person opening a chat, on the PC or a phone: it
// also builds item 3bq's chat.open record (bucketed ms, where it came from, how it ended).
func (s *Server) openChatTimed(id, from string, route chatReadRoute) (projection.Snapshot, events.LogCursor, string) {
	started := time.Now()
	view, cursor, source, status := s.openProjectedChatFrom(id, route)
	s.queueRunTelemetry(events.ChatOpen, chatOpenRecord(time.Since(started), source, status, from))
	return view, cursor, status
}

func chatOpenRecord(took time.Duration, source, status, from string) map[string]any {
	return map[string]any{"ms": recorder.Bucket(took.Milliseconds()), "source": source, "status": status, "from": from}
}

func (s *Server) openProjectedChat(id string) (projection.Snapshot, events.LogCursor, bool) {
	view, cursor, _, status := s.openProjectedChatFrom(id)
	return view, cursor, status == "ok"
}

// openProjectedChatFrom says whether the chat was already held (cache) or read from its
// journal, and ok, not_loaded (no such chat) or error.
func (s *Server) openProjectedChatFrom(id string, routes ...chatReadRoute) (view projection.Snapshot, cursor events.LogCursor, source, status string) {
	route := desktopRead
	if len(routes) > 0 {
		route = routes[0]
	}
	view, cursor, source, ok, failed := s.openProjected(id, route)
	if ok && view.HistoryTotal > len(view.Chat) {
		s.countMissingHistory(route)
		return projection.Snapshot{}, cursor, source, "error"
	}
	switch {
	case ok:
		status = "ok"
	case failed:
		status = "error"
	default:
		status = "not_loaded"
	}
	return view, cursor, source, status
}

func (s *Server) openProjected(id string, route chatReadRoute) (view projection.Snapshot, cursor events.LogCursor, source string, ok, failed bool) {
	source = "cache"
	projector, writers := s.projectionView()
	if projector == nil || writers == nil {
		return projection.Snapshot{}, events.LogCursor{}, source, false, false
	}
	defer func() {
		if active, _ := s.projectionView(); active != projector {
			view, cursor, ok = projection.Snapshot{}, events.LogCursor{}, false
		}
	}()
	if !projector.DeferredLoaded(id) {
		source = "journal"
	}
	if current, found, err := projector.OpenDeferred(id); err != nil {
		if errors.Is(err, projection.ErrMissingHistory) {
			s.countMissingHistory(route)
		}
		s.reportProjectionReadError(err)
		return projection.Snapshot{}, events.LogCursor{}, source, false, true
	} else if found {
		at := events.LogCursor{Generation: current.Cursor.Generation, Offset: current.Cursor.Offset, Path: current.LogPath}
		return current, at, source, true, false
	}
	at, found := writers.SessionCursor(id)
	if !found {
		return projection.Snapshot{}, at, source, false, false
	}
	if current, ok := projector.CurrentChat(id, true); ok {
		return current, at, "cache", true, false
	}
	snapshots, err := projector.Snapshot(map[string]events.LogCursor{id: at})
	if err != nil {
		s.reportProjectionReadError(err)
		return projection.Snapshot{}, at, "journal", false, true
	}
	current, found := snapshots[id]
	return current, at, "journal", found, false
}

func (s *Server) reportProjectionReadError(err error) {
	stage, reason := "decode", "invalid_record"
	var pathErr *os.PathError
	if errors.Is(err, os.ErrNotExist) {
		stage, reason = "read", "missing"
	} else if errors.As(err, &pathErr) {
		stage, reason = "read", "unreadable"
	}
	s.queueRunTelemetry(events.ChatRestoreFailed, map[string]any{"stage": stage, "reason": reason})
}

// currentChatList; from is "pc" or "phone" when a person asked for selected by name, and
// only then is the open timed (item 3bq).
func (s *Server) currentChatList(selected, from string) map[string]projection.Snapshot {
	rows, _ := s.readChatList(selected, from)
	return rows
}

func (s *Server) readChatList(selected, from string) (map[string]projection.Snapshot, bool) {
	projector, _ := s.projectionView()
	if projector == nil {
		return map[string]projection.Snapshot{}, false
	}
	if selected == "" {
		selected = projector.DefaultChatID()
	}
	list := projector.CurrentList("-")
	if selected != "" && selected != "-" {
		var chat projection.Snapshot
		var status string
		if from == "" {
			chat, _, _, status = s.openProjectedChatFrom(selected)
		} else {
			route := desktopRead
			if from == "phone" {
				route = phoneResync
			}
			chat, _, status = s.openChatTimed(selected, from, route)
		}
		if status == "ok" {
			list[selected] = chat
		} else if _, exists := list[selected]; exists || status == "error" {
			delete(list, selected)
			return list, false
		}
	}
	if active, _ := s.projectionView(); active != projector {
		return map[string]projection.Snapshot{}, false
	}
	return list, true
}

func (s *Server) currentUpdateState() any {
	if s.updater != nil {
		return s.updater.State()
	}
	return map[string]any{"enabled": false}
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	started := time.Now()
	c := callerOf(r)
	if !c.paired && r.URL.Query().Get("about") == "1" {
		if ready := s.signature.ready; ready != nil {
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"signature": s.signatureState(), "update": s.currentUpdateState()})
		return
	}
	out := s.stateReply(c, r.URL.Query().Get("session"))
	if out.raw == nil {
		writeReply(w, out)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	written, _ := w.Write(append(out.raw, '\n'))
	s.noteState(written, started)
}

func (s *Server) noteState(written int, started time.Time) {
	if s.app != nil {
		s.app.NoteState(int64(written), time.Since(started))
	}
}

// stateReply is the opening state: the page's, or a phone's list (or one chat it names).
func (s *Server) stateReply(c caller, selected string) reply {
	phone := c.paired
	// A phone's default state is its list. Only an explicit resync selects
	// transcript content; choosing the newest chat here can copy a large history.
	if phone && selected == "" {
		selected = "-"
	}
	var snapshot map[string]any
	total, next := 0, ""
	if s.replay != nil {
		snapshot = s.snapshotWithSessions(firstScreen(s.replay.Sessions, selected, phone), true)
	} else if projector, writers := s.projectionView(); projector != nil && writers != nil {
		from := ""
		if selected != "" && selected != "-" {
			from = map[bool]string{false: "pc", true: "phone"}[phone]
		}
		if selected == "" {
			selected = projector.DefaultChatID()
		}
		sessions, readOK := s.readChatList(selected, from)
		if !readOK {
			return errorReply(http.StatusInternalServerError, "could not read chat history", "session_id")
		}
		total = len(sessions)
		if phone {
			s.decorateChatList(sessions)
			s.chats.OmitArchived(sessions)
			folders := s.chats.PlacePhoneChats(sessions)
			total = len(sessions)
			sessions, next, _ = deviceChatPage(sessions, selected, "", deviceListPage)
			snapshot = s.snapshotWithSessions(s.firstScreenDeviceSessions(sessions, selected), false)
			values := snapshot["sessions"].(map[string]projection.Snapshot)
			for id, row := range values {
				row.Folder = sessions[id].Folder
				values[id] = row
			}
			snapshot["folders"] = folders.Names
			snapshot["folder_paths"] = folders.Paths
		} else {
			page, cursor, _ := deviceChatPage(sessions, selected, "", desktopSessionPage)
			snapshot = s.snapshotWithSessions(s.desktopFirstScreenSessions(page, selected), false)
			if cursor != "" {
				snapshot["sessions_next"] = cursor
				snapshot["incremental"] = true
			}
		}
	} else {
		snapshot = s.snapshotWithSessions(map[string]projection.Snapshot{}, false)
	}
	if phone {
		// a stolen paired phone can choose between connections, but it
		// receives only working folder paths, never credentials or local config.
		if _, ok := snapshot["folder_paths"]; !ok {
			snapshot["folder_paths"] = map[string]string{}
		}
		snapshot["connections"] = s.phoneConnections()
		snapshot["agents"] = s.phoneAgents()
		snapshot["total"], snapshot["next"] = total, listOrNone(next)
		device := make(map[string]any, len(deviceStateKeys))
		for _, key := range deviceStateKeys {
			if value, ok := snapshot[key]; ok {
				device[key] = value
			}
		}
		snapshot = device
	}
	if !phone {
		if sessions, ok := snapshot["sessions"].(map[string]projection.Snapshot); ok {
			for id, session := range sessions {
				if len(session.Chat)+len(session.Messages)+len(session.Timeline) > 0 {
					sessions[id] = summarizeToolBodies(session)
				}
			}
		}
	}
	body, err := json.Marshal(snapshot)
	for err == nil && len(body)+1 > firstScreenBytes && trimStateHistory(snapshot) {
		body, err = json.Marshal(snapshot)
	}
	if err != nil {
		return errorReply(http.StatusInternalServerError, "could not encode state", "state")
	}
	if len(body)+1 > firstScreenBytes {
		return errorReply(http.StatusRequestEntityTooLarge, "state metadata exceeds 512 KiB", "state")
	}
	return reply{status: http.StatusOK, raw: body}
}

func trimStateHistory(snapshot map[string]any) bool {
	sessions, _ := snapshot["sessions"].(map[string]projection.Snapshot)
	for id, session := range sessions {
		if len(session.Chat)+len(session.Messages)+len(session.Timeline) == 0 {
			continue
		}
		removed := min((len(session.Chat)+1)/2, max(0, len(session.Chat)-1))
		if removed == 0 && len(session.Messages)+len(session.Timeline) == 0 {
			continue
		}
		session.HistoryStart += removed
		session.Chat = session.Chat[removed:]
		session.Messages = session.Messages[(len(session.Messages)+1)/2:]
		session.Timeline = session.Timeline[(len(session.Timeline)+1)/2:]
		sessions[id] = session
		return true
	}
	return false
}

func (s *Server) phoneAgents() []map[string]any {
	cfg := s.ConfigSnapshot()
	result := make([]map[string]any, 0, len(cfg.Agents))
	for _, agent := range cfg.Agents {
		result = append(result, phoneAgent(cfg, agent))
	}
	return result
}

// phoneAgent is one agents row a device reads: the PROFILES page's tools for
// that agent, in the toolset's own order, without the two it offers no
// control for, and read_only where the toggles are disabled.
func phoneAgent(cfg config.Config, agent config.Agent) map[string]any {
	id := agent.StableID()

	enabled := map[string]bool{}
	for _, tool := range agent.Toolset {
		enabled[tool] = true
	}
	tools := []map[string]any{}
	for _, name := range config.FullToolset() {
		if name != "web_search" && name != "delegate" {
			tools = append(tools, map[string]any{"name": name, "enabled": enabled[name]})
		}
	}
	row := map[string]any{"id": id, "name": agent.Name, "tools": tools}
	if id == "agent_b" {
		row["read_only"] = true
	}
	return row
}

func (s *Server) phoneConnections() []map[string]any {
	cfg := s.ConfigSnapshot()
	connections := make([]map[string]any, 0, len(cfg.Connections))
	for _, connection := range cfg.Connections {
		host := ""
		if parsed, err := url.Parse(connection.BaseURL); err == nil {
			host = parsed.Host
		}
		ctx := connection.Context.NCtx
		if ctx == 0 {
			ctx = connection.Capabilities.NCtx
		}
		connections = append(connections, map[string]any{
			"id": connection.ID, "label": connection.Label, "model": connection.Model,
			"host": host, "vision": connection.Capabilities.Vision,
			"docs": connection.NativeDocumentInput(), "tools": connection.Capabilities.ToolCalls,
			"ctx": ctx,
		})
	}
	return connections
}
func (s *Server) sse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	if s.replay != nil {
		s.replaySSE(w, r, flusher)
		return
	}
	if s.projector != nil && s.writers != nil {
		s.projectionSSE(w, r, flusher)
		return
	}
	ch, unsubscribe := s.bus.Subscribe()
	defer unsubscribe()
	s.writeFrame(w, events.New(events.Snapshot, "", "", s.snapshot()))
	flusher.Flush()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case event, ok := <-ch:
			if !ok {
				return
			}
			if event.SessionID != "" {
				continue
			}
			s.writeFrame(w, event)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) projectionSSE(w http.ResponseWriter, r *http.Request, flusher http.Flusher) {
	started := time.Now()
	raw, unsubscribeRaw := s.bus.Subscribe()
	defer unsubscribeRaw()
	sessions, patches, unsubscribeProjection, err := s.projector.SubscribeList(s.projector.Sources())
	if err != nil {
		s.writeFrame(w, events.New(events.Error, "", "", map[string]any{"where": "projection", "message": s.operationFailure("projection", "Receive messages", "read chat", err)}))
		flusher.Flush()
		return
	}
	defer unsubscribeProjection()
	opening := s.openingSnapshotFor(sessions, false, r.URL.Query().Get("session"))
	activities := make(map[string]string, len(sessions))
	for id, snapshot := range sessions {
		activities[id] = snapshot.LastActivity
	}
	written := s.writeFrame(w, events.New(events.Snapshot, "", "", opening))
	log.Printf("chat list fetched: ms=%d bytes=%d chats=%d", time.Since(started).Milliseconds(), written, len(sessions))
	flusher.Flush()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case patch, ok := <-patches:
			if !ok {
				return
			}
			s.writeFrame(w, events.New(events.ProjectionPatch, patch.SessionID, "", patch))
			if current, found := s.projector.CurrentChat(patch.SessionID, false); found {
				activity := chats.LatestTurnActivityPatch(current, patch)
				if activity != "" && activity != activities[patch.SessionID] {
					s.writeFrame(w, events.New(events.ChatListPatch, "", "", map[string]any{"operation": "activity", "session_id": patch.SessionID, "last_activity": activity}))
					activities[patch.SessionID] = activity
				}
			}
			flusher.Flush()
		case event, ok := <-raw:
			if !ok {
				return
			}
			if event.SessionID != "" {
				continue
			}
			s.writeFrame(w, event)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) replaySSE(w http.ResponseWriter, r *http.Request, flusher http.Flusher) {
	// Replay patches are recorded against the tape's complete initial
	// projection. The live metadata-only opening frame is not valid here: it
	// removes arrays that later nested patches update, forcing a resync to the
	// tape's final state and skipping the intervening frames.
	s.writeFrame(w, events.New(events.Snapshot, "", "", s.snapshotWithSessions(s.replay.Initial, true)))
	flusher.Flush()
	instant := r.URL.Query().Get("instant") == "1"
	for _, recorded := range s.replay.Patches {
		if !instant {
			timer := time.NewTimer(20 * time.Millisecond)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return
			}
		}
		s.writeFrame(w, events.New(events.ProjectionPatch, recorded.Patch.SessionID, "", recorded.Patch))
		flusher.Flush()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
func (s *Server) writeFrame(w http.ResponseWriter, event events.Event) int {
	event.Body = nil
	event.Raw = nil
	data, _ := json.Marshal(event)
	if event.Type == events.ProjectionPatch || event.Type == events.Snapshot {
		written, _ := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data)
		return written
	}
	written, _ := fmt.Fprintf(w, "event: %s\ndata: %s\nid: %d\n\n", event.Type, data, event.Seq)
	return written
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	s.instrumentDocument(w, r, s.pageContent)
}

func (s *Server) dismissSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	if err := os.WriteFile(filepath.Join(s.profileRoot(), ".setup-dismissed"), []byte("1"), 0600); err != nil {
		writeError(w, 500, s.operationFailure("config", "Save setup dismissal", "write", err), "setup")
		return
	}
	writeJSON(w, 200, true)
}

type installModelDraft struct {
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key,omitempty"`
}

func installModelStore(root string) *credential.Store {
	store, _ := credential.NewNamed(filepath.Join(root, "setup"), "model-draft")
	return store
}

// StageInstallModel keeps the one-time setup draft encrypted under the installing user.
func StageInstallModel(root, baseURL, key string) error {
	draft, _ := json.Marshal(installModelDraft{BaseURL: baseURL, APIKey: key})
	return installModelStore(root).Write(draft)
}

func (s *Server) takeInstallModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	s.installModelMu.Lock()
	defer s.installModelMu.Unlock()
	store := installModelStore(s.roots.Data)
	raw, err := store.Read()
	var draft installModelDraft
	w.Header().Set("Cache-Control", "no-store")
	if errors.Is(err, credential.ErrNotStored) {
		writeJSON(w, 200, draft)
		return
	}
	if store.Clear() != nil {
		writeError(w, 500, "Could not claim the model setup draft.", "setup")
		return
	}
	if err != nil || json.Unmarshal(raw, &draft) != nil {
		writeError(w, 500, "Could not read the model setup draft.", "setup")
		return
	}
	writeJSON(w, 200, draft)
}

func (s *Server) pageContent(w http.ResponseWriter, r *http.Request) {
	name := "index.html"
	if r.URL.Path == "/setup" {
		name = "setup.html"
	} else if r.URL.Path == "/chat" {
		name = "index.html"

	} else if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path != "/setup" && s.replay == nil && r.URL.Query().Get("setup") != "skip" {
		if installModelStore(s.roots.Data).Status().Stored {
			http.Redirect(w, r, "/setup", http.StatusTemporaryRedirect)
			return
		}
	}
	path := filepath.Join(s.webDir, name)
	w.Header().Set("Cache-Control", "no-store")
	if data, err := os.ReadFile(path); err == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		stamped := stampDocument(data, pageBuildID())
		cookie, cookieErr := r.Cookie(browserSessionCookie)
		credentialed := cookieErr == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.browserSession)) == 1
		if !credentialed && s.operatorRequestAvailable() {
			credentialed = s.operatorOwnedRequest(r) == nil
		}
		if credentialed {
			http.SetCookie(w, &http.Cookie{Name: browserSessionCookie, Value: s.browserSession, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			bootstrap := []byte(`<meta name="agentb-mutation-token" content="` + s.mutationToken + `">`)
			stamped = bytes.Replace(stamped, []byte("</head>"), append(bootstrap, []byte("</head>")...), 1)
		}
		_, _ = w.Write(stamped)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, "<!doctype html><title>agent_b</title><p>agent_b API is running.</p>")
}

func (s *Server) localDetection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	if s.detectLocal == nil {
		writeError(w, http.StatusNotImplemented, "local detection is unavailable", "detection")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	report, err := s.detectLocal(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "detection")
		return
	}
	if r.URL.Query().Get("models") == "1" {
		encoded, _ := json.Marshal(report)
		fields := map[string]any{}
		if json.Unmarshal(encoded, &fields) == nil && fields != nil {
			fields["installed_models"] = modelinstall.LocalModels(ctx)
			report = fields
		}
	}
	writeJSON(w, http.StatusOK, report)
}
