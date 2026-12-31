package events

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Writers struct {
	mu                  sync.Mutex
	dir, chatDir, start string
	global              *os.File
	sessions            map[string]*os.File
	chats               map[string]*os.File
	pending             map[string]*os.File
	paths               map[string]string
	sizes               map[string]int64
	history             map[string]*historyIndex
	results             *RetainedResults
	bases               map[string]*requestBase // item 386: each session's last logged request
}

// LogCursor identifies a complete record boundary in one JSONL generation.
type LogCursor struct {
	Generation string `json:"generation"`
	Offset     int64  `json:"offset"`
	Path       string `json:"-"`
}

type MemoryWrite struct {
	Path    string `json:"path"`
	Note    string `json:"note"`
	Target  string `json:"target"`
	AgentID string `json:"agent_id,omitempty"`
}

type SessionInventory struct {
	Events       int           `json:"events"`
	JSONLFiles   int           `json:"jsonl_files"`
	JSONLBytes   int64         `json:"jsonl_bytes"`
	MemoryWrites []MemoryWrite `json:"memory_writes"`
	Paths        []string      `json:"-"`
}

type ChatHistoryResult struct {
	Entries         []Message `json:"entries"`
	Total           int       `json:"total"`
	ScannedBytes    int64     `json:"scanned_bytes"`
	PeakRecordBytes int       `json:"peak_record_bytes"`
}

func NewWriters(dir string) (*Writers, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := retainLogs(dir, time.Now(), 1); err != nil {
		return nil, err
	}
	chatDir := filepath.Join(filepath.Dir(dir), "chats")
	if err := os.MkdirAll(chatDir, 0o700); err != nil {
		return nil, err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000Z")
	file, err := os.OpenFile(filepath.Join(dir, "Agent_b-"+stamp+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Writers{dir: dir, chatDir: chatDir, start: stamp, global: file, sessions: map[string]*os.File{}, chats: map[string]*os.File{}, pending: map[string]*os.File{}, paths: map[string]string{}, sizes: map[string]int64{}, history: map[string]*historyIndex{}, bases: map[string]*requestBase{}, results: NewRetainedResults(filepath.Dir(dir))}, nil
}

const retainedLogCount = 128
const retainedLogAge = 30 * 24 * time.Hour

// retainLogs bounds only disposable top-level logs. Retained chat journals live
// in chats/ and are never candidates; the newest file of every log kind survives.
func retainLogs(dir string, now time.Time, reserve int) error {
	type item struct {
		path, kind string
		mod        time.Time
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	items := make([]item, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		name := entry.Name()
		lower, kind := strings.ToLower(name), strings.ToLower(filepath.Ext(name))
		for _, fixed := range []string{"launcher.log", "launcher-errors.log", "crash-stderr.log", "pairing.log"} {
			if lower == fixed {
				kind = fixed
				break
			}
		}
		for _, prefix := range []string{"agent_b-", "installer-", "startup-", "crash-", "pairing-"} {
			if strings.HasPrefix(lower, prefix) {
				kind = prefix
				break
			}
		}
		items = append(items, item{filepath.Join(dir, name), kind, info.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].mod.Equal(items[j].mod) {
			return items[i].path > items[j].path
		}
		return items[i].mod.After(items[j].mod)
	})
	limit := retainedLogCount - reserve
	if limit < 0 {
		limit = 0
	}
	keep, kinds := map[string]bool{}, map[string]bool{}
	for _, value := range items {
		if !kinds[value.kind] {
			keep[value.path], kinds[value.kind] = true, true
		}
	}
	for _, value := range items {
		if len(keep) >= limit {
			break
		}
		if now.Sub(value.mod) <= retainedLogAge {
			keep[value.path] = true
		}
	}
	for _, value := range items {
		if !keep[value.path] {
			if err := os.Remove(value.path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// ProjectionCacheDir is where the projected chat states are kept: beside
// the data root's other machine state, and NEVER inside chats/, which this product
// does not rewrite. It is a cache in the strict sense — deleting it costs one slow
// launch and nothing else.
func (w *Writers) ProjectionCacheDir() string {
	w.mu.Lock()
	dir := w.dir
	w.mu.Unlock()
	return filepath.Join(filepath.Dir(dir), "cache", "projection")
}
func (w *Writers) FeedbackPaths(id string) (journal, chat, app string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return filepath.Join(w.chatDir, id+".jsonl"), w.paths[id], w.global.Name()
}

func (w *Writers) ChatDir() string { w.mu.Lock(); defer w.mu.Unlock(); return w.chatDir }

// SetRetainedResults connects profile writers to one installation quota before
// the writer is handed to a registry.
func (w *Writers) SetRetainedResults(results *RetainedResults) { w.results = results }
func (w *Writers) RetainedResults() *RetainedResults {
	if w == nil {
		return nil
	}
	return w.results
}

func (w *Writers) ToolResultDirectory(id string) string {
	if w == nil || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return ""
	}
	return filepath.Join(w.ChatDir(), "tool-results", id)
}
func PendingChatPath(chatDir, id string) string {
	return filepath.Join(filepath.Dir(chatDir), ".chat-flight-"+id+".jsonl")
}

// DurableChatPaths returns the retained chat journals. Unlike the operational
// tapes in logs, these files are not subject to log retention.
func (w *Writers) DurableChatPaths() ([]string, error) {
	w.mu.Lock()
	dir := w.chatDir
	w.mu.Unlock()
	paths, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	return paths, nil
}

// ReadChatHistory searches or reads message entries without ever loading the
// append-only journal as a whole. Offset is zero-based among matching entries.
func (w *Writers) ReadChatHistory(sessionID, query string, offset, limit int) (ChatHistoryResult, error) {
	if filepath.Base(sessionID) != sessionID || sessionID == "." || sessionID == "" {
		return ChatHistoryResult{}, fmt.Errorf("invalid session id %q", sessionID)
	}
	if offset < 0 {
		return ChatHistoryResult{}, fmt.Errorf("offset must be at least zero")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	w.mu.Lock()
	path := filepath.Join(w.chatDir, sessionID+".jsonl")
	w.mu.Unlock()
	file, err := os.Open(path)
	if err != nil {
		return ChatHistoryResult{}, err
	}
	defer file.Close()
	result := ChatHistoryResult{Entries: []Message{}}
	rawNeedle := strings.TrimSpace(query)
	needle := strings.ToLower(rawNeedle)
	exactNeedle := []byte(rawNeedle)
	encodedNeedle := needle
	exactEncodedNeedle := exactNeedle
	if encoded, marshalErr := json.Marshal(rawNeedle); marshalErr == nil && len(encoded) >= 2 {
		exactEncodedNeedle = encoded[1 : len(encoded)-1]
		encodedNeedle = strings.ToLower(string(exactEncodedNeedle))
	}
	reader := bufio.NewReaderSize(file, 64*1024)
	matched := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		result.ScannedBytes += int64(len(line))
		if len(line) > result.PeakRecordBytes {
			result.PeakRecordBytes = len(line)
		}
		matchesQuery := needle == ""
		if len(line) > 0 && !matchesQuery {
			matchesQuery = bytes.Contains(line, exactNeedle) || bytes.Contains(line, exactEncodedNeedle)
			if !matchesQuery {
				lowerLine := strings.ToLower(string(line))
				matchesQuery = strings.Contains(lowerLine, needle) || strings.Contains(lowerLine, encodedNeedle)
			}
		}
		if len(line) > 0 && matchesQuery {
			var event Event
			if err := json.Unmarshal(line, &event); err != nil {
				return ChatHistoryResult{}, fmt.Errorf("read chat history: %w", err)
			}
			if event.SessionID == sessionID && event.Type == MessageAppended {
				var wrapper MessageAppendData
				if err := decodeValue(event.Data, &wrapper); err != nil {
					return ChatHistoryResult{}, err
				}
				for _, message := range [2]*Message{&wrapper.Message, wrapper.Reply} {
					if message == nil || (wrapper.Reply != nil && needle != "" && !strings.Contains(strings.ToLower(message.Content), needle)) {
						continue
					}
					if matched >= offset && len(result.Entries) < limit {
						result.Entries = append(result.Entries, *message)
					}
					matched++
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return ChatHistoryResult{}, readErr
		}
	}
	result.Total = matched
	return result, nil
}

func (w *Writers) ReadScheduledText(sessionID, messageID string) (string, error) {
	if !filepath.IsLocal(sessionID) || filepath.Base(sessionID) != sessionID || messageID == "" {
		return "", os.ErrNotExist
	}
	file, err := os.Open(filepath.Join(w.ChatDir(), sessionID+".jsonl"))
	if err != nil {
		return "", err
	}
	defer file.Close()
	quotedID, _ := json.Marshal(messageID)
	needle := append([]byte(`"id":`), quotedID...)
	reader := bufio.NewReaderSize(file, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if bytes.Contains(line, needle) {
			var event Event
			if json.Unmarshal(line, &event) == nil && event.SessionID == sessionID && event.RunID != "" {
				text, ok := event.Body.(string)
				if ok && text != "" && scheduledTextMessage(event) == messageID {
					return text, nil
				}
			}
		}
		if err == io.EOF {
			return "", os.ErrNotExist
		}
		if err != nil {
			return "", err
		}
	}
}

func scheduledTextMessage(event Event) string {
	if event.Type == MessageAppended {
		var pair MessageAppendData
		if decodeValue(event.Data, &pair) == nil && pair.Reply != nil {
			return pair.Message.ID
		}
	}
	if event.Type == MessageUpdated {
		if data, ok := event.Data.(map[string]any); ok {
			id, _ := data["id"].(string)
			return id
		}
	}
	return ""
}

type ChatMessageMatch struct {
	Message
	RunID         string
	EmbeddedReply bool
	EntryKey      string
	RetainedRow   bool
}

// SearchChatMessage streams one journal and returns its first user or assistant
// message containing query. Tool material, reasoning and attachments are never
// candidates, even when their encoded event record contains the same bytes.
func (w *Writers) SearchChatMessage(sessionID, query string) (ChatMessageMatch, bool, error) {
	if filepath.Base(sessionID) != sessionID || sessionID == "." || sessionID == "" {
		return ChatMessageMatch{}, false, fmt.Errorf("invalid session id %q", sessionID)
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if len([]rune(needle)) < 2 {
		return ChatMessageMatch{}, false, nil
	}
	w.mu.Lock()
	path := filepath.Join(w.chatDir, sessionID+".jsonl")
	w.mu.Unlock()
	file, err := os.Open(path)
	if err != nil {
		return ChatMessageMatch{}, false, err
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 64*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(bytes.ToLower(line), []byte(needle)) {
			var event Event
			if err := json.Unmarshal(line, &event); err != nil {
				return ChatMessageMatch{}, false, fmt.Errorf("search chat: %w", err)
			}
			if event.SessionID == sessionID {
				switch event.Type {
				case SessionCreated:
					var saved struct {
						Chat []struct{ Type, Key, Text string }
					}
					if err := decodeValue(event.Data, &saved); err != nil {
						return ChatMessageMatch{}, false, err
					}
					for _, row := range saved.Chat {
						if (row.Type == "agent" || row.Type == "user") && row.Key != "" && strings.Contains(strings.ToLower(row.Text), needle) {
							return ChatMessageMatch{Message: Message{Content: row.Text}, EntryKey: row.Key, RetainedRow: true}, true, nil
						}
					}
				case RunAborted:
					var interrupted struct {
						Turn    int
						Partial struct{ Content string } `json:"partial_output"`
					}
					if err := decodeValue(event.Data, &interrupted); err != nil {
						return ChatMessageMatch{}, false, err
					}
					if event.RunID != "" && strings.Contains(strings.ToLower(interrupted.Partial.Content), needle) {
						return ChatMessageMatch{Message: Message{Role: "assistant", Content: interrupted.Partial.Content, Turn: interrupted.Turn}, RunID: event.RunID, RetainedRow: true}, true, nil
					}
				}
			}
			if event.SessionID == sessionID && event.Type == MessageAppended {
				var wrapper MessageAppendData
				if err := decodeValue(event.Data, &wrapper); err != nil {
					return ChatMessageMatch{}, false, err
				}
				for _, message := range [2]*Message{&wrapper.Message, wrapper.Reply} {
					if message != nil && (message.Role == "user" || message.Role == "assistant") && strings.Contains(strings.ToLower(message.Content), needle) {
						return ChatMessageMatch{Message: *message, RunID: event.RunID, EmbeddedReply: message == wrapper.Reply}, true, nil
					}
				}
			}
		}
		if readErr == io.EOF {
			return ChatMessageMatch{}, false, nil
		}
		if readErr != nil {
			return ChatMessageMatch{}, false, readErr
		}
	}
}

// LatestOperationalSessionPaths supports the one-time upgrade from releases
// that had only launch tapes. It selects the newest generation for each
// recorded session ID; once retained journals exist startup no longer uses it.
func (w *Writers) LatestOperationalSessionPaths() ([]string, error) {
	w.mu.Lock()
	dir := w.dir
	w.mu.Unlock()
	paths, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	latest := map[string]string{}
	for _, path := range paths {
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil, openErr
		}
		decoder := json.NewDecoder(file)
		var event Event
		decodeErr := decoder.Decode(&event)
		closeErr := file.Close()
		if decodeErr == io.EOF || event.SessionID == "" {
			continue
		}
		if decodeErr != nil {
			return nil, fmt.Errorf("inspect legacy chat %s: %w", path, decodeErr)
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if previous := latest[event.SessionID]; previous == "" || filepath.Base(path) > filepath.Base(previous) {
			latest[event.SessionID] = path
		}
	}
	result := make([]string, 0, len(latest))
	for _, path := range latest {
		result = append(result, path)
	}
	sort.Strings(result)
	return result, nil
}

// durableChatLocked creates a journal only for the record that creates its chat.
// A late event for a deleted or never-created chat used to start a journal with
// no session.created, which no launch could restore (item 30u); it now stays on
// the operational tape alone.
func (w *Writers) durableChatLocked(id string, create bool) (*os.File, error) {
	if filepath.Base(id) != id || id == "." || id == "" {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	if file := w.chats[id]; file != nil {
		return file, nil
	}
	flags := os.O_APPEND | os.O_WRONLY
	if create {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(filepath.Join(w.chatDir, id+".jsonl"), flags, 0o600)
	if !create && os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	w.chats[id] = file
	return file, nil
}
func (w *Writers) OpenSession(id string) (string, error) {
	path, _, err := w.RotateSession(id)
	return path, err
}

// RotateSession opens a new generation and returns the durable end of its predecessor.
// An empty predecessor is meaningful for a session's first generation.
func (w *Writers) RotateSession(id string) (string, LogCursor, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	predecessor := LogCursor{Generation: filepath.Base(w.paths[id]), Offset: w.sizes[id], Path: w.paths[id]}
	if old := w.sessions[id]; old != nil {
		if err := old.Sync(); err != nil {
			return "", LogCursor{}, err
		}
		if err := old.Close(); err != nil {
			return "", LogCursor{}, err
		}
	}
	stamp := time.Now().UTC()
	var path string
	var file *os.File
	var err error
	for {
		path = filepath.Join(w.dir, fmt.Sprintf("%s-%s.jsonl", id, stamp.Format("20060102T150405.000000000Z")))
		file, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return "", LogCursor{}, err
		}
		stamp = stamp.Add(time.Nanosecond)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return "", LogCursor{}, err
	}
	w.sessions[id] = file
	w.paths[id] = path
	w.sizes[id] = info.Size()
	delete(w.bases, id) // a request's base is always in its own file
	if w.history[id] == nil {
		w.history[id] = newHistoryIndex()
	}
	return path, predecessor, nil
}
func (w *Writers) CloseSession(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	file := w.sessions[id]
	if file == nil {
		return nil
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if closeErr == nil {
		delete(w.sessions, id)
		delete(w.paths, id)
		delete(w.sizes, id)
		delete(w.history, id)
		delete(w.bases, id)
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func (w *Writers) SessionInventory(id string) (SessionInventory, error) {
	w.mu.Lock()
	if file := w.sessions[id]; file != nil {
		if err := file.Sync(); err != nil {
			w.mu.Unlock()
			return SessionInventory{}, err
		}
	}
	dir := w.dir
	w.mu.Unlock()
	matches, err := filepath.Glob(filepath.Join(dir, id+"-*.jsonl"))
	if err != nil {
		return SessionInventory{}, err
	}
	result := SessionInventory{Paths: []string{}, MemoryWrites: []MemoryWrite{}}
	for _, path := range matches {
		info, statErr := os.Stat(path)
		if statErr != nil {
			return SessionInventory{}, statErr
		}
		if !info.Mode().IsRegular() {
			continue
		}
		result.Paths = append(result.Paths, path)
		result.JSONLFiles++
		result.JSONLBytes += info.Size()
		file, openErr := os.Open(path)
		if openErr != nil {
			return SessionInventory{}, openErr
		}
		decoder := json.NewDecoder(file)
		for {
			var event Event
			decodeErr := decoder.Decode(&event)
			if decodeErr == io.EOF {
				break
			}
			if decodeErr != nil {
				_ = file.Close()
				return SessionInventory{}, fmt.Errorf("inventory %s: %w", path, decodeErr)
			}
			if event.SessionID == id && event.Type == MemoryNoted {
				data := valueMap(event.Data)
				result.MemoryWrites = append(result.MemoryWrites, MemoryWrite{Path: valueString(data["path"]), Note: valueString(data["note"]), Target: valueString(data["target"]), AgentID: valueString(data["agent_id"])})
			}
			if event.SessionID == id {
				result.Events++
			}
		}
		if closeErr := file.Close(); closeErr != nil {
			return SessionInventory{}, closeErr
		}
	}
	sort.Strings(result.Paths)
	return result, nil
}

func (w *Writers) DeleteSession(id string) (SessionInventory, error) {
	inventory, err := w.SessionInventory(id)
	if err != nil {
		return SessionInventory{}, err
	}
	if err := w.CloseSession(id); err != nil {
		return SessionInventory{}, err
	}
	if _, err := DeleteOperationalPaths(inventory.Paths); err != nil {
		return SessionInventory{}, err
	}
	if w.results != nil {
		if err := w.results.DeleteChat(w.ChatDir(), id); err != nil {
			return SessionInventory{}, err
		}
	}
	if path := w.ToolResultDirectory(id); path != "" {
		if err := os.RemoveAll(path); err != nil {
			return SessionInventory{}, err
		}
	}
	w.mu.Lock()
	chat := w.chats[id]
	pending := w.pending[id]
	delete(w.chats, id)
	delete(w.pending, id)
	chatPath := filepath.Join(w.chatDir, id+".jsonl")
	w.mu.Unlock()
	if chat != nil {
		if err := chat.Close(); err != nil {
			return SessionInventory{}, err
		}
	}
	if err := os.Remove(chatPath); err != nil && !os.IsNotExist(err) {
		return SessionInventory{}, err
	}
	if pending != nil {
		_ = pending.Close()
	}
	_ = os.Remove(PendingChatPath(w.chatDir, id))
	return inventory, nil
}

// DeleteOperationalPaths is the one removal primitive shared by retention and
// permanent chat deletion. Callers remain responsible for selecting only
// operational JSONL paths; retained chat journals are deliberately separate.
func DeleteOperationalPaths(paths []string) ([]string, error) {
	removed := []string{}
	for _, path := range paths {
		if err := os.Remove(path); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, err
		}
		removed = append(removed, path)
	}
	return removed, nil
}
func (w *Writers) Write(event Event) error {
	_, err := w.WriteRecord(event)
	return err
}

// WriteRecord returns a cursor only after a complete JSONL record was appended.
func (w *Writers) WriteRecord(event Event) (LogCursor, error) {
	return w.writeRecord(event, event)
}

func (w *Writers) WriteRetainedRecord(event, retained Event) (LogCursor, error) {
	return w.writeRecord(event, retained)
}

func (w *Writers) writeRecord(event, retained Event) (LogCursor, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	file := w.global
	path := ""
	if event.SessionID != "" && w.sessions[event.SessionID] != nil {
		file = w.sessions[event.SessionID]
		path = w.paths[event.SessionID]
	}
	logged := event
	if event.SessionID != "" && file != nil && file == w.sessions[event.SessionID] {
		logged = w.logShape(event)
	}
	data, err := json.Marshal(logged)
	if err != nil {
		return LogCursor{}, err
	}
	line := append(data, '\n')
	pair, _ := event.Data.(MessageAppendData)
	scheduledTurn := event.Type == MessageAppended && (pair.Reply != nil || pair.Message.ScheduledReport != "")
	var chat *os.File
	if event.SessionID != "" && retained.Type != "" && event.Type != SessionRestoreFailed {
		chat, err = w.durableChatLocked(event.SessionID, event.Type == SessionCreated)
		if err != nil {
			return LogCursor{}, err
		}
	}
	if scheduledTurn && chat == nil {
		return LogCursor{}, fmt.Errorf("scheduled turn has no retained chat")
	}
	offset := w.sizes[event.SessionID]
	written, err := appendRecord(file, line)
	if err != nil {
		return LogCursor{}, err
	}
	if event.Type == ModelDelta && retained.Type == "" {
		pendingPath := PendingChatPath(w.chatDir, event.SessionID)
		if w.pending[event.SessionID] == nil {
			w.pending[event.SessionID], err = os.OpenFile(pendingPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		}
		if err == nil {
			_, err = appendRecord(w.pending[event.SessionID], line)
		}
	} else if chat != nil {
		chatLine, marshalErr := json.Marshal(retained)
		if marshalErr != nil {
			return LogCursor{}, marshalErr
		}
		chatLine = append(chatLine, '\n')
		_, err = appendRecord(chat, chatLine)
	}
	if err != nil {
		return LogCursor{}, err
	}
	if data, ok := event.Data.(map[string]any); event.Type == ModelResponse || event.Type == RunStopped || (event.Type == ModelRetry && ok && data["reason"] == "model_connection") {
		w.closePending(event.SessionID)
	}
	if event.SessionID != "" && file == w.sessions[event.SessionID] {
		w.sizes[event.SessionID] += int64(written)
	}
	if index := w.history[event.SessionID]; index != nil {
		index.record(event, historyLocation{path: w.paths[event.SessionID], offset: offset, length: written})
	}
	if event.Type == RunStopped || scheduledTurn {
		if err := file.Sync(); err != nil {
			return LogCursor{}, err
		}
		if chat != nil {
			if err := chat.Sync(); err != nil {
				return LogCursor{}, err
			}
		}
	}
	if event.SessionID == "" || path == "" {
		return LogCursor{}, nil
	}
	return LogCursor{Generation: filepath.Base(path), Offset: offset + int64(written), Path: path}, nil
}

func appendRecord(file *os.File, line []byte) (int, error) {
	written, err := file.Write(line)
	if err == nil && written != len(line) {
		err = io.ErrShortWrite
	}
	return written, err
}

func (w *Writers) closePending(id string) {
	if file := w.pending[id]; file != nil {
		_ = file.Close()
	}
	delete(w.pending, id)
	_ = os.Remove(PendingChatPath(w.chatDir, id))
}

func (w *Writers) SessionCursor(id string) (LogCursor, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	path, found := w.paths[id]
	return LogCursor{Generation: filepath.Base(path), Offset: w.sizes[id], Path: path}, found
}

func (w *Writers) SessionCursors() map[string]LogCursor {
	w.mu.Lock()
	defer w.mu.Unlock()
	result := make(map[string]LogCursor, len(w.paths))
	for id, path := range w.paths {
		result[id] = LogCursor{Generation: filepath.Base(path), Offset: w.sizes[id], Path: path}
	}
	return result
}

func (w *Writers) FiledResult(sessionID, id, name string) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h := w.history[sessionID]; h != nil {
		m := h.records[id].meta
		if m.Name == name && m.Role == "tool" {
			return m.Filed, m.UserAttachmentRead && m.Name == "read_file"
		}
	}
	return "", false
}

func (w *Writers) ResolveHistory(sessionID, ref string) (HistoryLookup, error) {
	w.mu.Lock()
	index := w.history[sessionID]
	if index == nil {
		w.mu.Unlock()
		return HistoryLookup{}, fmt.Errorf("history is not available for this session")
	}
	lookup, err := index.resolve(ref, func(record historyRecord) (Message, error) {
		return Message{}, nil
	})
	if err != nil || lookup.Kind == "manifest" {
		w.mu.Unlock()
		return lookup, err
	}
	record := index.records[ref]
	w.mu.Unlock()
	message, err := readHistoryMessage(record.location)
	if err != nil {
		return HistoryLookup{}, err
	}
	if message.ID != ref {
		return HistoryLookup{}, fmt.Errorf("recorded history ref mismatch: got %q, want %q", message.ID, ref)
	}
	lookup.Message = message
	return lookup, nil
}

func (h *historyIndex) record(event Event, location historyLocation) {
	data := valueMap(event.Data)
	switch event.Type {
	case MessageAppended:
		var wrapper MessageAppendData
		if decodeValue(event.Data, &wrapper) == nil {
			h.append(wrapper.Message, location, false)
			if wrapper.Reply != nil {
				location.reply = true
				h.append(*wrapper.Reply, location, false)
			}
		}
	case MessageUpdated:
		h.update(valueString(data["id"]), valueMap(data["patch"]))
	case MessageRemoved:
		h.remove(valueString(data["id"]))
	case Compaction:
		if kind := valueString(data["kind"]); kind == "summarize" || kind == "fresh" || kind == "prune+fresh" || kind == "merge" {
			h.compact(valueString(data["summary_message_id"]), valueStrings(data["affected_ids"]))
		}
	}
}

func readHistoryMessage(location historyLocation) (Message, error) {
	file, err := os.Open(location.path)
	if err != nil {
		return Message{}, err
	}
	defer file.Close()
	data := make([]byte, location.length)
	if _, err := file.ReadAt(data, location.offset); err != nil && err != io.EOF {
		return Message{}, err
	}
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		return Message{}, err
	}
	if event.Type != MessageAppended {
		return Message{}, fmt.Errorf("recorded history location is %q, not %q", event.Type, MessageAppended)
	}
	var wrapper MessageAppendData
	if err := decodeValue(event.Data, &wrapper); err != nil {
		return Message{}, err
	}
	if location.reply && wrapper.Reply != nil {
		return *wrapper.Reply, nil
	}
	return wrapper.Message, nil
}
func (w *Writers) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var first error
	files := append([]*os.File{w.global}, mapFiles(w.sessions)...)
	files = append(files, mapFiles(w.chats)...)
	files = append(files, mapFiles(w.pending)...)
	for _, file := range files {
		if file == nil {
			continue
		}
		if err := file.Sync(); err != nil && first == nil {
			first = err
		}
		if err := file.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
func mapFiles(values map[string]*os.File) []*os.File {
	out := make([]*os.File, 0, len(values))
	for _, file := range values {
		out = append(out, file)
	}
	return out
}

// SubmittedRequest recovers historical phone request IDs on the first lookup.
func (w *Writers) SubmittedRequest(sessionID, requestID string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	index := w.history[sessionID]
	if index == nil {
		return false, nil
	}
	key := requestHistoryKey(requestID)
	if _, ok := index.records[key]; !ok && !index.requestsLoaded {
		file, err := os.Open(filepath.Join(w.chatDir, sessionID+".jsonl"))
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if file != nil {
			defer file.Close()
			decoder := json.NewDecoder(bufio.NewReader(file))
			for {
				var record struct {
					Type string
					Data json.RawMessage
				}
				if err := decoder.Decode(&record); err != nil {
					if err == io.EOF {
						break
					}
					return false, err
				}
				if record.Type != MessageAppended {
					continue
				}
				var data struct {
					Message struct {
						ID, Role  string
						RequestID string `json:"request_id"`
					}
				}
				if err := json.Unmarshal(record.Data, &data); err != nil {
					return false, err
				}
				msg := data.Message
				if msg.Role == "user" && msg.RequestID != "" {
					index.records[requestHistoryKey(msg.RequestID)] = historyRecord{meta: Message{ID: msg.ID, RequestID: msg.RequestID}}
				}
			}
		}
		index.requestsLoaded = true
	}
	record, ok := index.records[key]
	return ok && record.meta.RequestID == requestID, nil
}

// SubmittedPocketRun recovers a receipt interrupted between the durable user
// message and recording its run ID. The place always creates a fresh chat.
// This reads the journal only during recovery of an incomplete receipt.
func (w *Writers) SubmittedPocketRun(sessionID, requestID string) (bool, string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	file, err := os.Open(filepath.Join(w.chatDir, sessionID+".jsonl"))
	if os.IsNotExist(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	defer file.Close()
	decoder := json.NewDecoder(bufio.NewReader(file))
	var messageID string
	for {
		var record struct {
			Type  string
			RunID string `json:"run_id"`
			Data  json.RawMessage
		}
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				return messageID != "", "", nil
			}
			return false, "", err
		}
		if record.Type == MessageAppended && messageID == "" {
			var data struct{ Message Message }
			if json.Unmarshal(record.Data, &data) == nil && data.Message.Role == "user" && data.Message.RequestID == requestID {
				messageID = data.Message.ID
			}
		}
		if messageID != "" && (record.Type == RunStarted || record.Type == RunQueued) {
			var data struct {
				UserMessageID string `json:"user_message_id"`
			}
			if json.Unmarshal(record.Data, &data) == nil && (data.UserMessageID == messageID || record.Type == RunQueued && data.UserMessageID == "") {
				return true, record.RunID, nil
			}
		}
	}
}

// Item 386 (operator 2026-12-14: "thats way too large of a logfile"): a long chat's run log
// grew by the whole request on every model call -- 152 MB of 168 MB was request bodies that
// repeated the one before. The run log now writes a request as what changed since the run's
// previous request.
// The first request of a run, of a log file and after a compaction is written whole, and
// RebuildRequests gives every request back byte for byte. The bus, the chat journal, the
// pending-turn file and every other record are unchanged.

// requestBase is the last request logged for a session, held so the next can be written as a
// change. One per open session, freed when its run stops.
type requestBase struct {
	run      string
	seq      int64
	sum      string
	fields   map[string]json.RawMessage // every top-level field but messages
	messages []json.RawMessage
}

// RequestDelta is a model.request body in the run log that names its base.
type RequestDelta struct {
	DeltaOf    int64                      `json:"delta_of"`
	BaseSHA256 string                     `json:"base_sha256"`
	Keep       int                        `json:"keep"`
	Messages   []json.RawMessage          `json:"messages"`
	Set        map[string]json.RawMessage `json:"set,omitempty"`
	Unset      []string                   `json:"unset,omitempty"`
}

// logShape is what the run log writes for one event: a request as its change from the run's
// previous one; everything else as it is. Streamed chunks stay one record each, because the run
// log is what the chat view is projected from while a turn streams.
func (w *Writers) logShape(event Event) Event {
	switch event.Type {
	case ModelRequest:
		return w.requestShape(event)
	case Compaction, RunStopped, RunAborted:
		delete(w.bases, event.SessionID)
	}
	return event
}

func (w *Writers) requestShape(event Event) Event {
	id := event.SessionID
	base := w.bases[id]
	delete(w.bases, id)
	if event.Body == nil {
		return event
	}
	body, err := json.Marshal(event.Body)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(body, &fields) != nil {
		return event
	}
	var messages []json.RawMessage
	if raw, ok := fields["messages"]; !ok || json.Unmarshal(raw, &messages) != nil {
		return event
	}
	delete(fields, "messages")
	sum := sha256.Sum256(body)
	w.bases[id] = &requestBase{run: event.RunID, seq: event.Seq, sum: hex.EncodeToString(sum[:]), fields: fields, messages: messages}
	if base == nil || base.run != event.RunID {
		return event
	}
	keep := 0
	for keep < len(base.messages) && keep < len(messages) && bytes.Equal(base.messages[keep], messages[keep]) {
		keep++
	}
	if keep == 0 {
		return event
	}
	delta := RequestDelta{DeltaOf: base.seq, BaseSHA256: base.sum, Keep: keep, Messages: messages[keep:]}
	for key, value := range fields {
		if !bytes.Equal(base.fields[key], value) {
			if delta.Set == nil {
				delta.Set = map[string]json.RawMessage{}
			}
			delta.Set[key] = value
		}
	}
	for key := range base.fields {
		if _, ok := fields[key]; !ok {
			delta.Unset = append(delta.Unset, key)
		}
	}
	sort.Strings(delta.Unset)
	event.Body = delta
	return event
}

// RebuiltRequest is one model request as it was sent, rebuilt from a run log.
type RebuiltRequest struct {
	SessionID string
	RunID     string
	Seq       int64
	Body      []byte
}

// RebuildRequests reads a run log, old or new, and returns every model request's body exactly
// as it was marshalled when sent.
func RebuildRequests(source io.Reader) ([]RebuiltRequest, error) {
	decoder := json.NewDecoder(source)
	last := map[string]RebuiltRequest{}
	var out []RebuiltRequest
	for {
		var record struct {
			Seq       int64           `json:"seq"`
			SessionID string          `json:"session_id"`
			RunID     string          `json:"run_id"`
			Type      string          `json:"type"`
			Body      json.RawMessage `json:"body"`
		}
		if err := decoder.Decode(&record); err == io.EOF {
			return out, nil
		} else if err != nil {
			return out, err
		}
		if record.Type != ModelRequest || len(record.Body) == 0 {
			continue
		}
		body := []byte(record.Body)
		var probe struct {
			DeltaOf *int64 `json:"delta_of"`
		}
		if json.Unmarshal(body, &probe) == nil && probe.DeltaOf != nil {
			var delta RequestDelta
			if err := json.Unmarshal(body, &delta); err != nil {
				return out, err
			}
			base, ok := last[record.SessionID]
			sum := sha256.Sum256(base.Body)
			if !ok || base.Seq != delta.DeltaOf || hex.EncodeToString(sum[:]) != delta.BaseSHA256 {
				return out, fmt.Errorf("request %d: base %d is not the request before it", record.Seq, delta.DeltaOf)
			}
			var fields map[string]json.RawMessage
			var messages []json.RawMessage
			if err := json.Unmarshal(base.Body, &fields); err != nil {
				return out, err
			}
			if err := json.Unmarshal(fields["messages"], &messages); err != nil || delta.Keep > len(messages) {
				return out, fmt.Errorf("request %d: base %d has no %d messages", record.Seq, delta.DeltaOf, delta.Keep)
			}
			for key, value := range delta.Set {
				fields[key] = value
			}
			for _, key := range delta.Unset {
				delete(fields, key)
			}
			joined, err := json.Marshal(append(messages[:delta.Keep:delta.Keep], delta.Messages...))
			if err != nil {
				return out, err
			}
			fields["messages"] = joined
			if body, err = json.Marshal(fields); err != nil {
				return out, err
			}
		}
		request := RebuiltRequest{SessionID: record.SessionID, RunID: record.RunID, Seq: record.Seq, Body: body}
		last[record.SessionID] = request
		out = append(out, request)
	}
}
