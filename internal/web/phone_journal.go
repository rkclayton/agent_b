package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/broker"
	"harness/internal/projection"
)

const (
	phoneLogUnit  = 32 << 10
	phoneLogHour  = 1 << 20
	phoneLogFile  = 4 << 20
	phoneLogQueue = 512
)

// The extra bucket keeps the partially elapsed first minute in the
// window. A reconnect uses the same allowance as the previous link.
type phoneLogBudget struct {
	mu    sync.Mutex
	slots [61]struct {
		minute int64
		size   int
	}
}

func (b *phoneLogBudget) take(now time.Time, n int) bool {
	if n <= 0 || n > phoneLogUnit {
		return false
	}
	minute := now.Unix() / 60
	b.mu.Lock()
	defer b.mu.Unlock()
	used := 0
	for _, s := range b.slots {
		if s.minute >= minute-60 {
			used += s.size
		}
	}
	if used+n > phoneLogHour {
		return false
	}
	s := &b.slots[minute%61]
	if s.minute != minute {
		s.minute, s.size = minute, 0
	}
	s.size += n
	return true
}

type phoneLogLine struct {
	At      time.Time `json:"at"`
	Event   string    `json:"event"`
	Route   string    `json:"route,omitempty"`
	Session string    `json:"session,omitempty"`
	Address string    `json:"address,omitempty"`
	Offset  int64     `json:"offset,omitempty"`
	MS      int64     `json:"ms,omitempty"`
}

func logChat(id string) string {
	if id == "main" {
		return id
	}
	if len(id) > 1 && len(id) <= 20 && id[0] == 's' {
		if _, err := strconv.ParseUint(id[1:], 10, 64); err == nil {
			return id
		}
	}
	return "-"
}

func phoneLine(raw []byte) (string, bool) {
	var line phoneLogLine
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&line) != nil || line.At.IsZero() || line.Offset < 0 || line.MS < 0 {
		return "", false
	}
	switch line.Event {
	case "try", "connected", "lost", "join", "snapshot", "patch", "gap", "resync", "timeout", "refused", "blocked", "unreachable":
	default:
		return "", false
	}
	switch line.Route {
	case "", "lan", "direct", "relay":
	default:
		return "", false
	}
	if line.Session != "" && logChat(line.Session) == "-" {
		return "", false
	}
	address := "-"
	if line.Address != "" {
		ip, err := netip.ParseAddr(line.Address)
		if err != nil || ip.Zone() != "" {
			return "", false
		}
		address = ip.String()
	}
	return fmt.Sprintf("phone at=%s event=%s route=%s session=%s address=%s offset=%d ms=%d", line.At.Format(time.RFC3339Nano), line.Event, line.Route, logChat(line.Session), address, line.Offset, line.MS), true
}

type phoneRecord struct {
	at      time.Time
	request bool
	value   string
}

// Only the authenticated phone handler owns one of these. There is no
// event bus, feedback archive or telemetry sink on the detail path.
type phoneJournal struct {
	enabled                                   atomic.Bool
	dropped, invalid, overBudget, writeErrors atomic.Uint64
	path                                      string
	budget                                    *phoneLogBudget
	queue                                     chan phoneRecord
	audit                                     func(string)
}

func newPhoneJournal(c *BrokerClient, id []byte) *phoneJournal {
	if len(id) != 16 || c.pairingLog == "" {
		return nil
	}
	return &phoneJournal{path: filepath.Join(filepath.Dir(c.pairingLog), "phone-"+hex.EncodeToString(id[:4])+".log"), budget: &c.phoneBudget, queue: make(chan phoneRecord, phoneLogQueue), audit: c.recordPairing}
}

func (j *phoneJournal) active() bool { return j != nil && j.enabled.Load() }
func (j *phoneJournal) offer(record phoneRecord) {
	select {
	case j.queue <- record:
	default:
		j.dropped.Add(1)
	}
}

func (j *phoneJournal) receive(raw []byte, now time.Time) bool {
	if j == nil {
		return false
	}
	var u struct {
		V       int               `json:"v"`
		Kind    string            `json:"kind"`
		Enabled *bool             `json:"enabled"`
		Lines   []json.RawMessage `json:"lines"`
	}
	if len(raw) > phoneLogUnit || json.Unmarshal(raw, &u) != nil || u.V != 1 || u.Kind != "phone.log" {
		j.invalid.Add(1)
		return false
	}
	if u.Enabled != nil && !*u.Enabled {
		j.enabled.Store(false)
		return false
	}
	if u.Lines == nil || !j.budget.take(now, len(raw)) {
		j.overBudget.Add(1)
		return false
	}
	first := !j.enabled.Swap(true)
	for _, rawLine := range u.Lines {
		line, ok := phoneLine(rawLine)
		if !ok {
			j.invalid.Add(1)
			continue
		}
		j.offer(phoneRecord{at: now, value: line})
	}
	return first
}

func (j *phoneJournal) detail(format string, args ...any) {
	if j.active() {
		j.offer(phoneRecord{at: time.Now(), value: "pc " + fmt.Sprintf(format, args...)})
	}
}

func (j *phoneJournal) write(r phoneRecord) {
	if r.request {
		j.audit(r.value)
		return
	}
	if err := appendPhoneLine(j.path, r.at.UTC().Format(time.RFC3339Nano)+" "+r.value+"\n"); err != nil {
		j.writeErrors.Add(1)
	}
}
func (j *phoneJournal) run(ctx context.Context) {
	defer func() {
		for reason, count := range map[string]uint64{"queue_full": j.dropped.Load(), "invalid": j.invalid.Load(), "allowance": j.overBudget.Load(), "storage": j.writeErrors.Load()} {
			if count != 0 {
				j.audit(fmt.Sprintf("phone_log step=drop reason=%s count=%d", reason, count))
			}
		}
	}()
	for {
		select {
		case r := <-j.queue:
			j.write(r)
		case <-ctx.Done():
			for n := len(j.queue); n > 0; n-- {
				j.write(<-j.queue)
			}
			return
		}
	}
}

func appendPhoneLine(path, text string) error {
	if len(text) > phoneLogFile {
		return errors.New("phone record too large")
	}
	info, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
	} else if !info.Mode().IsRegular() {
		return errors.New("phone log is not a regular file")
	} else if info.Size()+int64(len(text)) > phoneLogFile {
		if err = os.Remove(path + ".1"); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err = os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, text)
	return errors.Join(err, f.Close())
}

// A generation can be a journal filename. Correlate cursors without
// recording the underlying name.
func logCursor(cursor projection.Cursor) string {
	if cursor.Generation == "" {
		return "-"
	}
	digest := sha256.Sum256([]byte(cursor.Generation))
	return fmt.Sprintf("%x/%d", digest[:4], cursor.Offset)
}
func (j *phoneJournal) join(kind, id string, at projection.Cursor) {
	if j.active() {
		j.detail("join sent=%s session=%s cursor=%s", kind, logChat(id), logCursor(at))
	}
}

func phoneStatusWord(status int, reason string) string {
	if status >= 200 && status < 300 {
		return "none"
	}
	switch reason {
	case "chat_scope_required", "chat_folder_invalid", "needs_pro", "session_not_found", "agent_not_found", "connection_not_found", "session_busy", "not_running", "approval_expired", "phone_access_denied", "chat_not_found", "direct_route_required":
		return reason
	}
	switch status {
	case 400, 422:
		return "invalid_request"
	case 401, 403:
		return "forbidden"
	case 404:
		return "not_found"
	case 409:
		return "conflict"
	case 413:
		return "too_large"
	case 429:
		return "rate_limited"
	case 503:
		return "unavailable"
	}
	if status >= 500 {
		return "server_error"
	}
	return "refused"
}

func (j *phoneJournal) request(req appRequestUnit, answer []byte, started time.Time) {
	if j == nil || req.Kind != "request" {
		return
	}
	read := false
	switch req.Route {
	case "chat.open", "resync", "state", "chat.list.page":
		if !j.active() {
			return
		}
		read = true
	case "chat.create", "chat.move", "chat.rename", "chat.delete", "chat.delete.all", "chat.archive", "chat.unarchive", "chat.permissions", "chat.agent", "chat.close", "chat.reopen", "chat.retry", "message", "approve", "stop", "chat.folder.add", "chat.folder.remove", "chat.folder.browse", "phone.folder.list", "phone.file.send", "phone.setting.set", "chat.attachment.upload", "chat.mirror", "chat.mirror.take", "capture.remove", "capture.send", "capture.batch.deliver", "capture.review", "task.save", "task.remove", "task.run", "place.event", "network.answer", "model.start", "model.stop", "skill.author", "clipboard.set", "photo.answer", "tool":
	default:
		return
	}
	var body struct {
		Session string            `json:"session_id"`
		Have    projection.Cursor `json:"have"`
	}
	var reply struct {
		Status int
		Body   struct {
			Session  string              `json:"session_id"`
			Created  struct{ ID string } `json:"session"`
			Error    string
			Cursor   projection.Cursor
			Snapshot *struct{ Cursor projection.Cursor }
			Patches  *[]struct{}
		}
	}
	_ = json.Unmarshal(req.Body, &body)
	_ = json.Unmarshal(answer, &reply)
	id := logChat(body.Session)
	if id == "-" {
		id = logChat(reply.Body.Session)
	}
	if id == "-" && req.Route == "chat.create" {
		id = logChat(reply.Body.Created.ID)
	}
	word := phoneStatusWord(reply.Status, reply.Body.Error)
	summary := fmt.Sprintf("session=%s route=%s status=%d error=%s ms=%d", id, req.Route, reply.Status, word, time.Since(started).Milliseconds())
	if !read {
		j.offer(phoneRecord{at: time.Now(), request: true, value: "request " + summary})
		return
	}
	sent, cursor := "list", reply.Body.Cursor
	switch {
	case reply.Status != 200:
		sent = "refused"
	case reply.Body.Snapshot != nil:
		sent, cursor = "snapshot", reply.Body.Snapshot.Cursor
	case reply.Body.Patches != nil:
		sent = "patches"
	}
	j.detail("read %s have=%s sent=%s cursor=%s", summary, logCursor(body.Have), sent, logCursor(cursor))
}

func (j *phoneJournal) route(client *broker.Client) {
	if !j.active() {
		return
	}
	local, remote := client.PhoneLogAddresses()
	j.detail("route selected=%s local=%v remote=%v", client.Route(), local, remote)
}
