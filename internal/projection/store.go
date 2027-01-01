package projection

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"harness/internal/events"
)

type deferredProjection struct {
	load    func() (Snapshot, error)
	pending *deferredChanges
}

// A list row does not own the transcript. Only hold a small tail until the
// journal read finishes. Longer tails are already durable at through.
const deferredTailLimit = 32

type deferredChanges struct {
	records []Record
	through events.LogCursor
}

var ErrMissingHistory = errors.New("chat journal has no transcript for a nonempty chat")

// Store is a discardable live cache over JSONL. It has no persisted state: the first
// snapshot projects through a captured record boundary; later durable records are
// folded once and emitted as versioned projection patches.
type Store struct {
	mu          sync.RWMutex
	recent      recentChanges
	states      map[string]Snapshot
	sources     map[string]events.LogCursor
	initialized map[string]bool
	deferred    map[string]*deferredProjection
	stale       map[string]string
	subscribers map[int]chan Patch
	offers      map[int]func(Patch) bool
	next        int
}

func NewStore() *Store {
	return &Store{
		states: map[string]Snapshot{}, sources: map[string]events.LogCursor{},
		initialized: map[string]bool{}, deferred: map[string]*deferredProjection{}, stale: map[string]string{}, subscribers: map[int]chan Patch{},
	}
}

func (s *Store) SeedChatList(state Snapshot, load func() (Snapshot, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recent.forget(state.ID)
	s.states[state.ID], s.initialized[state.ID] = state, true
	s.deferred[state.ID] = &deferredProjection{load: load}
}

// DeferredLoaded is false while id is a chat whose transcript has not been read yet.
func (s *Store) DeferredLoaded(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry := s.deferred[id]
	return entry == nil || entry.load == nil
}

// OpenDeferred reads one transcript independently of the operational session.
// Deletion or profile replacement wins. Reconcile live appends by cursor.
func (s *Store) OpenDeferred(id string) (Snapshot, bool, error) {
	s.mu.RLock()
	entry := s.deferred[id]
	if entry == nil {
		s.mu.RUnlock()
		return Snapshot{}, false, nil
	}
	load := entry.load
	if load == nil {
		value := SnapshotForRead(s.states[id])
		s.mu.RUnlock()
		return value, true, nil
	}
	s.mu.RUnlock()
	value, err := load()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deferred[id] != entry {
		return Snapshot{}, false, nil
	}
	for entry.load != nil {
		if err != nil {
			return Snapshot{}, false, err
		}
		tail := entry.pending
		if tail != nil && tail.through.Offset > 0 && (tail.through.Generation != value.Cursor.Generation || tail.through.Offset > value.Cursor.Offset) {
			through := tail.through
			s.mu.Unlock()
			value, err = ProjectFileState(through.Path, through.Offset)
			value.LogPath = through.Path
			s.mu.Lock()
			if s.deferred[id] != entry {
				return Snapshot{}, false, nil
			}
			if err == nil && value.Cursor != fromLogCursor(through) {
				return Snapshot{}, false, ErrMissingHistory
			}
			continue
		}
		if value.HistoryTotal > len(value.Chat) || len(value.Chat) == 0 && s.states[id].HistoryTotal > 0 {
			return Snapshot{}, false, ErrMissingHistory
		}
		if tail != nil {
			for _, record := range tail.records {
				if record.Cursor.Generation == value.Cursor.Generation && record.Cursor.Offset <= value.Cursor.Offset {
					continue
				}
				value, err = nextState(value, record, false)
				if err != nil {
					return Snapshot{}, false, err
				}
			}
		}
		s.states[id], entry.load, entry.pending = value, nil, nil
	}
	return SnapshotForRead(s.states[id]), true, nil
}

func (s *Store) DefaultChatID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.defaultChatIDLocked()
}

func (s *Store) defaultChatIDLocked() string {
	selected := ""
	for id, state := range s.states {
		if !s.initialized[id] || state.Closed {
			continue
		}
		current := s.states[selected]
		if selected == "" || state.CreatedAt > current.CreatedAt || (state.CreatedAt == current.CreatedAt && id < selected) {
			selected = id
		}
	}
	return selected
}

func (s *Store) Apply(event events.Event, cursor events.LogCursor) {
	if event.SessionID == "" || cursor.Offset == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sources[event.SessionID] = cursor
	entry := s.deferred[event.SessionID]
	if entry != nil && entry.load == nil {
		delete(s.deferred, event.SessionID)
		entry = nil
	}
	if !s.initialized[event.SessionID] {
		if len(s.subscribers) == 0 {
			s.recent.beforeSubscription(event, fromLogCursor(cursor))
			return
		}
		if event.Type != events.SessionCreated {
			return
		}
		s.states[event.SessionID] = Empty(event.SessionID)
		s.initialized[event.SessionID] = true
	}
	previous := s.states[event.SessionID]
	if previous.Cursor.Generation == cursor.Generation && previous.Cursor.Offset >= cursor.Offset {
		return
	}
	record := Record{Cursor: fromLogCursor(cursor), Event: event}
	if entry != nil {
		if entry.pending == nil {
			entry.pending = &deferredChanges{}
		}
		tail := entry.pending
		if len(tail.records) == deferredTailLimit {
			tail.records = nil
			tail.through = cursor
		} else {
			tail.records = append(tail.records, record)
		}
	}
	next, patch, err := nextLive(previous, record)
	if err != nil {
		s.stale[event.SessionID] = err.Error()
		return
	}
	// An operational restore already carries its complete transcript.
	if entry != nil && event.Type == events.SessionCreated && len(next.Chat) > 0 && len(next.Chat) >= previous.HistoryTotal {
		entry.load, entry.pending = nil, nil
	}
	next.Stale, next.StaleReason = false, ""
	delete(s.stale, event.SessionID)
	s.states[event.SessionID] = next
	if entry == nil {
		s.recent.add(patch)
	}
	s.broadcastLocked(patch)
}

func numericIDSuffix(id string) int64 {
	start := len(id)
	for start > 0 && id[start-1] >= '0' && id[start-1] <= '9' {
		start--
	}
	value, err := strconv.ParseInt(id[start:], 10, 64)
	if err != nil {
		return 0
	}
	return value
}

// ApplyTransient folds live replace-in-place state without advancing a durable
// cursor. A later snapshot reconstructs solely from the journal as before.
func (s *Store) ApplyTransient(event events.Event) {
	if event.SessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.initialized[event.SessionID] {
		return
	}
	previous := s.states[event.SessionID]
	next, patch, err := nextLive(previous, Record{Cursor: previous.Cursor, Event: event})
	if err != nil {
		return
	}
	patch.Transient = true
	s.states[event.SessionID] = next
	s.broadcastLocked(patch)
}

func (s *Store) MarkStale(event events.Event, err error) {
	if event.SessionID == "" || err == nil {
		return
	}
	s.mu.Lock()
	s.stale[event.SessionID] = fmt.Sprintf("event %s was not appended: %v", event.Type, err)
	for id, ch := range s.subscribers {
		delete(s.subscribers, id)
		delete(s.offers, id)
		close(ch)
	}
	s.mu.Unlock()
}

func (s *Store) Snapshot(sources map[string]events.LogCursor) (map[string]Snapshot, error) {
	s.mu.RLock()
	if s.snapshotCurrentLocked(sources) {
		result := s.snapshotValuesLocked(sources)
		s.mu.RUnlock()
		return result, nil
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(sources, false)
}

// Sources returns the last durably appended boundary already folded into the
// store. A live reader uses this cut rather than contending with the journal
// writer for a boundary which has not reached projection yet.
func (s *Store) Sources() map[string]events.LogCursor {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make(map[string]events.LogCursor, len(s.sources))
	for id, source := range s.sources {
		result[id] = source
	}
	return result
}

// CurrentSnapshot takes the already-folded live cut in one read section. Each
// member of that cut came from a completed durable append; a concurrently
// appended event appears wholly in this answer or wholly in the next one.
func (s *Store) CurrentSnapshot() map[string]Snapshot {
	return s.currentSnapshot("", false)
}

// CurrentList copies chat bodies only for the selected chat. An empty selection
// opens the newest active chat, and "-" requests list rows alone.
func (s *Store) CurrentList(selected string) map[string]Snapshot {
	return s.currentSnapshot(selected, true)
}

func (s *Store) currentSnapshot(selected string, list bool) map[string]Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if list && selected == "" {
		selected = s.defaultChatIDLocked()
	}
	result := make(map[string]Snapshot, len(s.states))
	for id, state := range s.states {
		if !s.initialized[id] {
			continue
		}
		if reason := s.stale[id]; reason != "" {
			state.Stale, state.StaleReason = true, reason
		}
		if list && id != selected {
			result[id] = listSnapshot(state)
		} else {
			result[id] = SnapshotForRead(state)
		}
	}
	return result
}

// CurrentChat takes one current projection, with or without its chat bodies.
func (s *Store) CurrentChat(id string, history bool) (Snapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state := s.states[id]
	if !s.initialized[id] || (history && s.deferred[id] != nil && s.deferred[id].load != nil) {
		return Snapshot{}, false
	}
	if reason := s.stale[id]; reason != "" {
		state.Stale, state.StaleReason = true, reason
	}
	if history {
		return SnapshotForRead(state), true
	}
	return listSnapshot(state), true
}

func listSnapshot(state Snapshot) Snapshot {
	state.HistoryTotal = max(state.HistoryTotal, len(state.Chat))
	state.Chat, state.Messages = nil, nil
	// The immutable timeline remains available to derive last activity.
	return state
}

func (s *Store) ToolResult(sessionID, key string) (ChatEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return FindToolResult(s.states[sessionID].Chat, key)
}

// Read just the last attempt. Do not copy the transcript on a hover.
func (s *Store) RetryRecord(id, run string) (string, map[string]int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state := s.states[id]
	if run == "" || state.Run.LastRunID != run || state.Run.Status != "idle" || state.Run.LastStopReason != "done" {
		return "", nil
	}
	calls := map[string]int{}
	for i := len(state.Timeline) - 1; i >= 0; i-- {
		e := state.Timeline[i]
		if e.RunID != run {
			continue
		}
		switch e.Type {
		case events.RunStopped:
			if boolValue(eventMap(e.Data)["notification_suppressed"]) {
				return "", nil
			}
		case events.ToolCallEvent:
			calls[stringValue(eventMap(e.Data)["name"])]++
		case events.RunStarted:
			return stringValue(eventMap(e.Data)["user_message_id"]), calls
		}
	}
	return "", nil
}

func (s *Store) FeedbackAnswer(sessionID, key string, index int) (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chat := s.states[sessionID].Chat
	if index < 0 || index >= len(chat) || chat[index].Key != key {
		return "", ""
	}
	item := chat[index]
	if item.Type == "tool" {
		v, _ := item.Result["visualization"].(map[string]any)
		text, _ := v["text"].(string)
		return item.RunID, text
	}
	return item.RunID, item.Text
}

// FeedbackQuestion is the person's message above an answer: the last one before it.
func (s *Store) FeedbackQuestion(sessionID, key string, index int) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	chat := s.states[sessionID].Chat
	if index < 0 || index >= len(chat) || chat[index].Key != key {
		return ""
	}
	for index--; index >= 0; index-- {
		if chat[index].Type == "user" {
			return chat[index].Text
		}
	}
	return ""
}

// FeedbackEntry checks the visible history position supplied by the client.
// A stale position is refused without loading or searching another page.
func (s *Store) FeedbackEntry(sessionID, key string, index int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state := s.states[sessionID]
	if key == "" || index < 0 || index >= len(state.Chat) {
		return false
	}
	item := state.Chat[index]
	if item.Key != key {
		return false
	}
	if item.RunID != "" && item.RunID == state.Run.RunID {
		switch state.Run.Status {
		case "running", "queued", "paused", "stopping", "held":
			return false
		}
	}
	return item.Type == "agent" && item.Done && item.Text != "" ||
		item.Type == "tool" && item.Result["ok"] == true && (item.Result["visualization"] != nil || item.Name == "image")
}

func (s *Store) HasChatKey(sessionID, key string) bool {
	s.seed(sessionID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	chat := s.states[sessionID].Chat
	for index := len(chat) - 1; index >= 0; index-- {
		if chat[index].Key == key {
			return true
		}
	}
	return false
}

// RecentToolResult bounds in-run presentation lookup to the recent transcript.
func (s *Store) RecentToolResult(sessionID, key string) (ChatEntry, bool) {
	s.mu.RLock()
	seeded := s.initialized[sessionID]
	if !seeded {
		s.mu.RUnlock()
		s.seed(sessionID)
		s.mu.RLock()
	}
	defer s.mu.RUnlock()
	chat := s.states[sessionID].Chat
	return FindToolResult(chat[max(0, len(chat)-512):], key)
}

// seed projects a chat nobody has subscribed to from its journal, through the
// boundary already folded, once; Apply folds it from then on. Item 351: a chat
// started with no page open (a scheduled or phone-started run) was never projected,
// so its tool results could not be found and a chart was refused its source.
func (s *Store) seed(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	source, known := s.sources[sessionID]
	if s.initialized[sessionID] || !known || source.Path == "" {
		return
	}
	_, _ = s.snapshotLocked(map[string]events.LogCursor{sessionID: source}, false)
}

func FindToolResult(chat []ChatEntry, key string) (ChatEntry, bool) {
	if key != "" {
		for i := len(chat) - 1; i >= 0; i-- {
			entry := chat[i]
			if entry.Key == key && entry.Type == "tool" && entry.Result != nil {
				return entry, true
			}
		}
	}
	return ChatEntry{}, false
}

func (s *Store) snapshotCurrentLocked(sources map[string]events.LogCursor) bool {
	for id, source := range sources {
		state, ok := s.states[id]
		if !ok || !s.initialized[id] || state.Cursor.Generation != source.Generation || state.Cursor.Offset < source.Offset {
			return false
		}
	}
	return true
}

func (s *Store) snapshotValuesLocked(sources map[string]events.LogCursor) map[string]Snapshot {
	result := make(map[string]Snapshot, len(sources))
	for id := range sources {
		state := s.states[id]
		if reason := s.stale[id]; reason != "" {
			state.Stale, state.StaleReason = true, reason
		}
		result[id] = SnapshotForRead(state)
	}
	return result
}

func (s *Store) Delete(sessionID string) {
	s.mu.Lock()
	s.recent.forget(sessionID)
	delete(s.states, sessionID)
	delete(s.sources, sessionID)
	delete(s.initialized, sessionID)
	delete(s.deferred, sessionID)
	delete(s.stale, sessionID)
	s.mu.Unlock()
}

// SubscribeSnapshot establishes one atomic cut: the subscriber is registered while
// the captured durable offsets are projected. Apply blocks until the snapshot is ready,
// so every later patch is strictly after its cursor.
func (s *Store) SubscribeSnapshot(sources map[string]events.LogCursor) (map[string]Snapshot, <-chan Patch, func(), error) {
	return s.subscribeSnapshot(sources, false, nil)
}

// SubscribeList captures the same patch boundary as SubscribeSnapshot.
func (s *Store) SubscribeList(sources map[string]events.LogCursor) (map[string]Snapshot, <-chan Patch, func(), error) {
	return s.subscribeSnapshot(sources, true, nil)
}

// SubscribeListTo takes the same atomic cut as SubscribeList. The caller's
// queue takes each patch under the store lock, without waiting for readers or
// calling back into the store. A full queue or stale projection closes done.
func (s *Store) SubscribeListTo(sources map[string]events.LogCursor, offer func(Patch) bool) (map[string]Snapshot, <-chan Patch, func(), error) {
	return s.subscribeSnapshot(sources, true, offer)
}

func (s *Store) subscribeSnapshot(sources map[string]events.LogCursor, list bool, offer func(Patch) bool) (map[string]Snapshot, <-chan Patch, func(), error) {
	s.mu.Lock()
	id := s.next
	s.next++
	var ch chan Patch
	if offer == nil {
		ch = make(chan Patch, 128)
	} else {
		ch = make(chan Patch)
		if s.offers == nil {
			s.offers = map[int]func(Patch) bool{}
		}
		s.offers[id] = offer
	}
	s.subscribers[id] = ch
	values, err := s.snapshotLocked(sources, list)
	if err != nil {
		delete(s.subscribers, id)
		delete(s.offers, id)
		close(ch)
		s.mu.Unlock()
		return nil, nil, func() {}, err
	}
	s.mu.Unlock()
	var once sync.Once
	return values, ch, func() {
		once.Do(func() {
			s.mu.Lock()
			if current, ok := s.subscribers[id]; ok {
				delete(s.subscribers, id)
				delete(s.offers, id)
				close(current)
			}
			s.mu.Unlock()
		})
	}, nil
}

func (s *Store) snapshotLocked(sources map[string]events.LogCursor, list bool) (map[string]Snapshot, error) {
	for id, source := range sources {
		known := s.sources[id]
		if known.Generation != source.Generation || known.Offset < source.Offset {
			s.sources[id] = source
		}
	}
	result := map[string]Snapshot{}
	if list {
		for id := range s.deferred {
			result[id] = listSnapshot(s.states[id])
		}
	}
	ids := make([]string, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		source := s.sources[id]
		state := s.states[id]
		pending := s.deferred[id] != nil && s.deferred[id].load != nil
		if pending && list {
			continue
		}
		if pending || !s.initialized[id] || state.Cursor.Generation != source.Generation || state.Cursor.Offset != source.Offset {
			projected, err := ProjectFileState(source.Path, source.Offset)
			if err != nil {
				return nil, fmt.Errorf("project session %s: %w", id, err)
			}
			// A snapshot never advances the broadcast cursor. It may seed a session
			// nobody has been sent yet; once one has been, only Apply moves it, so a
			// record appended but not yet folded still reaches every subscriber as a
			// patch. A client holding this snapshot resyncs on the cursor mismatch.
			if !s.initialized[id] {
				s.states[id] = projected
				s.initialized[id] = true
			}
			state = projected
		}
		if reason := s.stale[id]; reason != "" {
			state.Stale, state.StaleReason = true, reason
			if s.states[id].Cursor == state.Cursor {
				s.states[id] = state
			}
		}
		if list {
			result[id] = listSnapshot(state)
		} else {
			result[id] = SnapshotForRead(state)
		}
	}
	return result, nil
}

func (s *Store) broadcastLocked(patch Patch) {
	for id, ch := range s.subscribers {
		if offer := s.offers[id]; offer != nil {
			if offer(patch) {
				continue
			}
		} else {
			select {
			case ch <- patch:
				continue
			default:
			}
		}

		// A dropped patch would make the client silently wrong. Closing forces
		// EventSource to reconnect and receive a fresh atomic snapshot.
		delete(s.subscribers, id)
		delete(s.offers, id)
		close(ch)
	}
}

func fromLogCursor(value events.LogCursor) Cursor {
	return Cursor{Generation: value.Generation, Offset: value.Offset}
}

// SnapshotForRead isolates the only live-mutable projection collection while
// retaining immutable history by reference.
func SnapshotForRead(value Snapshot) Snapshot {
	// Timeline events are immutable once appended. Sharing that backing storage
	// makes a read independent of retained history; an append can only write
	// beyond this slice's length. Chat is the one live-owned collection whose
	// current entry is updated in place while tokens stream, so isolate it.
	value.Chat = cloneChat(value.Chat)
	return value
}
