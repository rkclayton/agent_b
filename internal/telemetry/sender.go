package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"sort"
	"sync"
	"time"
)

// and (d). The numbers are docs/TELEMETRY.md's.
const (
	BatchInterval  = 5 * time.Minute
	BatchEventCap  = 200
	BatchByteCap   = 64 << 10
	BacklogMaxAge  = 24 * time.Hour
	queueDirectory = "telemetry"
)

const DefaultEndpoint = "https://broker.agentb.app/v1/telemetry"

// Event is one allow-listed event, ready to leave.
type Event struct {
	Type string         `json:"type"`
	At   string         `json:"at"`
	Data map[string]any `json:"-"`
}

// MarshalJSON flattens the picked fields beside type and at, which is the shape
// docs/TELEMETRY.md describes.
func (e Event) MarshalJSON() ([]byte, error) {
	flat := map[string]any{"type": e.Type, "at": e.At}
	for key, value := range e.Data {
		if key == "type" || key == "at" {
			continue
		}
		flat[key] = value
	}
	return json.Marshal(flat)
}

// Batch is what leaves the machine.
type Batch struct {
	Schema       int     `json:"schema"`
	InstallID    string  `json:"install_id"`
	SentAt       string  `json:"sent_at"`
	AgentVersion string  `json:"agent_version"`
	OS           string  `json:"os"`
	Build        string  `json:"build,omitempty"`
	Events       []Event `json:"events"`
}

type Options struct {
	Endpoint     string
	InstallID    string
	AgentVersion string
	DataRoot     string
	Client       *http.Client
	Now          func() time.Time
	// Synthetic marks requests made by a disposable test profile.
	Synthetic bool
	// Build is how this build was distributed: one fixed word from the
	// receiver's admitted set. A word outside the set is dropped, never sent.
	Build string
	// Transport replaces the HTTP post in tests. It is the ONLY way a batch
	// leaves, so a test that asserts nothing left asserts against this.
	Transport func(context.Context, []byte) error
	// Delivered observes an accepted batch on the sender goroutine.
	Delivered func([]byte)
}

// admittedBuildWords is the receiver's fixed `build` vocabulary (O165/O196/O197).
// Words outside this set make the receiver refuse the batch. Release and direct
// count as installs; simulator, emulator, debug, test, ci and candidate never do.
var admittedBuildWords = map[string]bool{"store": true, "testflight": true, "simulator": true, "debug": true, "release": true, "direct": true, "emulator": true, "test": true, "ci": true, "candidate": true}

func admittedBuild(word string) string {
	if admittedBuildWords[word] {
		return word
	}
	return ""
}

// Sender accumulates allow-listed events and sends them in batches.
type Sender struct {
	flushMu    sync.Mutex
	mu         sync.Mutex
	options    Options
	pending    []Event
	sentIndex  []Record
	refused    int
	invalid    int
	traceTimes []time.Time
	stop       chan struct{}
	flush      chan struct{}
	stopped    bool
	wg         sync.WaitGroup
}

// Record is one line of the "what was sent" view: the batch exactly as it left.
type Record struct {
	SentAt string `json:"sent_at"`
	Events int    `json:"events"`
	Bytes  int    `json:"bytes"`
	OK     bool   `json:"ok"`
	Body   string `json:"body"`
}

// RecordsKept is the "last 20 batches" of.
const RecordsKept = 20

var installIDPattern = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

func ValidInstallID(id string) bool { return installIDPattern.MatchString(id) }

// NewInstallID is a random v4 UUID. A new one is issued whenever the switch goes
// off then on, so two runs of telemetry from one machine cannot be joined.
func NewInstallID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = (b[6] & 15) | 0x40
	b[8] = (b[8] & 63) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// New starts a sender. It returns nil when there is nowhere to send, so the
// caller's "is telemetry running" question has one answer and not two.
func New(options Options) *Sender {
	if options.Endpoint == "" && options.Transport == nil {
		return nil
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Client == nil {
		options.Client = &http.Client{Timeout: 30 * time.Second}
	}
	sender := &Sender{options: options, stop: make(chan struct{}), flush: make(chan struct{}, 1)}
	sender.wg.Add(1)
	go sender.loop()
	return sender
}

// wireToolName is the receiver's closed vocabulary. A model can request an
// unknown tool; that name has no representation in tool.result telemetry.
func wireToolName(name string) bool {
	switch name {
	case "read_file", "list_dir", "write_file", "edit_file", "search", "shell", "remember", "recall", "fetch_url", "web_search", "run_script", "call_service", "delegate", "cronjob", "image", "todo", "ask", "process", "code", "visualization":
		return true
	}
	return false
}

func wireErrorLocation(where, class string) bool {
	switch where {
	case "id_record_read", "id_record_prepare", "id_record_write", "id_record_replace", "signature_verify", "mailbox", "event_log", "project_instructions", "agent_connection_change", "hardening", "config", "chat_export", "projection", "budget", "tool_history", "link", "handshake", "push", "request":
		return true
	case "host_window_procedure":
		return class == "crash" || class == "hang"
	}
	return false
}

func retryMillis(value any) bool {
	switch v := value.(type) {
	case int:
		return v >= 0 && v <= 604800000
	case int64:
		return v >= 0 && v <= 604800000
	case float64:
		return v >= 0 && v <= 604800000 && v == math.Trunc(v)
	}
	return false
}

// Observe sends only data admitted by the allow-list.
func (s *Sender) Observe(eventType, at string, data map[string]any) bool {
	if s == nil {
		return false
	}
	class, known := Classify(eventType)
	if !known || !class.Sent {
		return false
	}
	picked := Pick(class, data)
	switch eventType {
	case "chat.open":
		source, _ := picked["source"].(string)
		status, _ := picked["status"].(string)
		if !firstRunWord(source, "cache", "journal") || !firstRunWord(status, "ok", "not_loaded", "error") || !retryMillis(picked["ms"]) {
			return false
		}
	case "first_run.step", "first_run.score":
		if !ValidFirstRun(eventType, picked) {
			picked = nil
		}
	case "model.retry":
		switch picked["cause"] {
		case "timeout", "canceled", "reset", "aborted", "refused", "closed", "other":
		default:
			picked = nil
		}
		if _, ok := picked["reused"].(bool); !ok || !retryMillis(picked["wait_ms"]) || !retryMillis(picked["idle_ms"]) {
			picked = nil
		}
	case "run.stopped":
		if picked["reason"] == "tasks_stuck" {
			picked["reason"] = "cycle"
		}
		// Journal timings are grouped under time. Only the documented buckets go on the wire.
		if timing, ok := data["time"].(map[string]any); ok && picked != nil {
			for _, key := range []string{"total_ms", "model_ms", "tool_ms", "waiting_ms", "compaction_ms", "prompt_ms", "generation_ms", "retry_wait_ms"} {
				if value, found := timing[key]; found && value != nil {
					picked[key] = value
				}
			}
		}
		if !retryMillis(picked["retry_wait_ms"]) {
			delete(picked, "retry_wait_ms")
		}
	case "error":
		where, _ := data["where"].(string)
		class, _ := data["class"].(string)
		if !wireErrorLocation(where, class) {
			picked = nil
		} else if picked != nil && class == "" {
			picked["class"] = "internal"
		}
	case "tool.result":
		// Keep the local reason until the receiver admits tool.result.refusal.
		delete(picked, "refusal")
		name, _ := data["name"].(string)
		if !wireToolName(name) {
			picked = nil
		}
	}
	if picked == nil {
		s.mu.Lock()
		s.invalid++
		s.mu.Unlock()
		return false
	}
	s.mu.Lock()
	if eventType == "trace" {
		now := s.options.Now()
		cutoff := now.Add(-time.Hour)
		first := 0
		for first < len(s.traceTimes) && !s.traceTimes[first].After(cutoff) {
			first++
		}
		if first > 0 {
			s.traceTimes = append([]time.Time(nil), s.traceTimes[first:]...)
		}
		if len(s.traceTimes) >= 6 {
			s.mu.Unlock()
			return false
		}
		s.traceTimes = append(s.traceTimes, now)
	}
	s.pending = append(s.pending, Event{Type: eventType, At: at, Data: picked})
	full := len(s.pending) >= BatchEventCap
	s.mu.Unlock()
	if full {
		s.Flush()
	}
	return true
}

func (s *Sender) InvalidDropped() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalid
}

func (s *Sender) loop() {
	defer s.wg.Done()
	ticker := time.NewTicker(BatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.Flush()
			s.drainQueue()
		case <-s.flush:
			s.Flush()
			s.drainQueue()
		}
	}
}

// RequestFlush wakes the existing sender without blocking app startup on I/O.
// The buffered signal also coalesces repeated requests.
func (s *Sender) RequestFlush() {
	select {
	case s.flush <- struct{}{}:
	default:
	}
}

// Flush sends what has accumulated, splitting at the byte cap.
func (s *Sender) Flush() {
	if s == nil {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.takePending(s.deliver)
}

// Park puts what has not been sent on the disk queue as the app exits, so a run the exit ended is
// still told after the next start (item 3cd). It never waits for the network.
func (s *Sender) Park() {
	if s != nil {
		s.takePending(s.enqueue)
	}
}

func (s *Sender) takePending(out func([]byte)) {
	s.mu.Lock()
	all := s.pending
	s.pending = nil
	s.mu.Unlock()
	// the recorder's types travel in batches of their own. A receiver
	// that does not know them yet refuses the whole batch (422
	// unknown_event_type, 2026-10-04), and that must not take the older events
	// down with it.
	var older, recorded []Event
	for _, event := range all {
		if IsolatedTypes[event.Type] {
			recorded = append(recorded, event)
		} else {
			older = append(older, event)
		}
	}
	s.send(older, out)
	s.send(recorded, out)
}

// RecorderTypes are the types docs/telemetry-trace.md specifies. Only the
// recorder sends them: a bus event that shares a name (compaction,
// model.refused) is the recorder's input, never sent itself.
var RecorderTypes = map[string]bool{"trace": true, "run.summary": true, "compaction": true, "model.perf": true, "tool.perf": true,
	"model.behaviour": true, "budget.drift": true, "approval.wait": true, "model.refused": true, "connection.state": true,
	"update": true, "settings.shape": true, "app.start": true, "app.lifecycle": true, "page.health": true, "link.health": true, "install": true,
	"resource": true, "feature.use": true}

// IsolatedTypes travel apart from the older envelope types so a receiver that
// has not admitted a newly documented event cannot refuse an established event
// beside it. Most are recorder-built; link.session and link.handshake are built
// at the live link sites instead.
var IsolatedTypes = func() map[string]bool {
	out := map[string]bool{"link.session": true, "link.handshake": true, "chat.restore_failed": true, "direct.attempt": true,
		"model.retry": true, "model_retry": true, "run.not_sent": true, "credential.setup": true, "startup.stopped": true, "first_run.step": true, "first_run.score": true, "route.use": true, "update.stall": true}
	for kind := range RecorderTypes {
		out[kind] = true
	}
	return out
}()

func (s *Sender) send(pending []Event, out func([]byte)) {
	for len(pending) > 0 {
		take := len(pending)
		var body []byte
		for take > 0 {
			encoded, err := json.Marshal(s.batch(pending[:take]))
			if err != nil {
				return
			}
			if len(encoded) <= BatchByteCap || take == 1 {
				body = encoded
				break
			}
			take /= 2
		}
		out(body)
		pending = pending[take:]
	}
}

// wireOS maps the build platform onto the receiver's closed os vocabulary.
// A platform outside that set is refused by the receiver, which is the loud
// failure to want here over a quiet wrong one.
func wireOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	default:
		return runtime.GOOS
	}
}

func (s *Sender) batch(events []Event) Batch {
	return Batch{
		Schema:       SchemaVersion,
		InstallID:    s.options.InstallID,
		SentAt:       s.options.Now().UTC().Format(time.RFC3339),
		AgentVersion: s.options.AgentVersion,
		OS:           wireOS(),
		Build:        admittedBuild(s.options.Build),
		Events:       events,
	}
}

// deliver posts one batch, or queues it when the receiver cannot be reached.
func (s *Sender) deliver(body []byte) {
	err := s.post(body)
	if err == nil && s.options.Delivered != nil {
		s.options.Delivered(body)
	}
	s.remember(Record{
		SentAt: s.options.Now().UTC().Format(time.RFC3339),
		Events: countEvents(body),
		Bytes:  len(body),
		OK:     err == nil,
		Body:   string(body),
	})
	if err != nil {
		var refused *receiverRefusal
		if errors.As(err, &refused) {
			s.mu.Lock()
			s.refused++
			total := s.refused
			s.mu.Unlock()
			log.Printf("telemetry: dropped receiver-refused batch (HTTP %d); refused total %d", refused.status, total)
			return
		}
		s.enqueue(body)
	}
}

type receiverRefusal struct{ status int }

func (e *receiverRefusal) Error() string { return fmt.Sprintf("receiver answered %d", e.status) }

func (s *Sender) post(body []byte) error {
	if s.options.Transport != nil {
		return s.options.Transport(context.Background(), body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.options.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if s.options.Synthetic {
		request.Header.Set("X-Agentb-Synthetic", "1")
	}
	response, err := s.options.Client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			return &receiverRefusal{status: response.StatusCode}
		}
		return fmt.Errorf("receiver answered %d", response.StatusCode)
	}
	return nil
}

func (s *Sender) Refused() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused
}

func countEvents(body []byte) int {
	var decoded struct {
		Events []json.RawMessage `json:"events"`
	}
	_ = json.Unmarshal(body, &decoded)
	return len(decoded.Events)
}

func (s *Sender) remember(record Record) {
	s.mu.Lock()
	s.sentIndex = append(s.sentIndex, record)
	if len(s.sentIndex) > RecordsKept {
		s.sentIndex = s.sentIndex[len(s.sentIndex)-RecordsKept:]
	}
	s.mu.Unlock()
}

// Records is the "what was sent" view, newest last.
func (s *Sender) Records() []Record {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.sentIndex...)
}

// ---------------------------------------------------------------- the backlog

func (s *Sender) queueDir() string {
	if s.options.DataRoot == "" {
		return ""
	}
	return filepath.Join(s.options.DataRoot, queueDirectory)
}

func (s *Sender) enqueue(body []byte) {
	dir := s.queueDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	name := fmt.Sprintf("%d.json", s.options.Now().UTC().UnixNano())
	_ = os.WriteFile(filepath.Join(dir, name), body, 0o600)
}

// drainQueue sends what is waiting, oldest first, and drops what has waited
// longer than the backlog allows — with a log line, because a silent drop of
// the operator's own diagnostics is the kind of thing this order exists to end.
func (s *Sender) drainQueue() {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	dir := s.queueDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	cutoff := s.options.Now().Add(-BacklogMaxAge)
	dropped := 0
	for _, name := range names {
		full := filepath.Join(dir, name)
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(full)
			dropped++
			continue
		}
		body, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if err := s.post(body); err != nil {
			var refused *receiverRefusal
			if !errors.As(err, &refused) {
				return
			} // still unreachable; the rest stays queued, in order
			s.mu.Lock()
			s.refused++
			total := s.refused
			s.mu.Unlock()
			log.Printf("telemetry: dropped queued receiver-refused batch (HTTP %d); refused total %d", refused.status, total)
		} else if s.options.Delivered != nil {
			s.options.Delivered(body)
		}
		_ = os.Remove(full)
	}
	if dropped > 0 {
		log.Printf("telemetry: dropped %d queued batch(es) older than %s", dropped, BacklogMaxAge)
	}
}

// Close stops the sender and DELETES the queue. off does not mean
// "sends less". The caller drops its reference afterwards, so the subscriber is
// detached, nothing is collected, and there is nothing on disk to resume from.
func (s *Sender) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.pending = nil
	close(s.stop)
	s.mu.Unlock()
	s.wg.Wait()
	if dir := s.queueDir(); dir != "" {
		_ = os.RemoveAll(dir)
	}
}
