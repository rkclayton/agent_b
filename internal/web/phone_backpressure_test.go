package web

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/events"
	"harness/internal/projection"
)

func TestPhoneKeepsUpWithThreeChats(t *testing.T) {
	s := measuredServer(t, 3, 0)
	live := newPhoneStreamState()
	live.device = "fixture-phone"
	phone := &recordingDevice{}
	var rawDrops atomic.Int64
	s.bus.SetObserver(func(e events.Event) {
		if e.Type == events.SubscriberDropped {
			rawDrops.Add(1)
		}
	})
	var restarts atomic.Int64
	live.trace = func(line string) { restarts.Add(1); t.Log(line) }
	var delay atomic.Bool
	wait := 2 * time.Second
	count := 180
	if os.Getenv("AGENTB_FIVE_MINUTES") != "" {
		count = 24000
	}
	if os.Getenv("AGENTB_AWAY") != "" {
		wait = 30 * time.Second
		count = 2480
	}
	sink := deviceSinkFunc(func(unit []byte) error {
		if delay.Swap(false) {
			time.Sleep(wait)
		}
		return phone.Deliver(unit)
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.streamUnitsToDeviceOpening(ctx, sink, map[string]projection.Snapshot{}, live)
	}()
	defer func() { cancel(); <-done }()
	phone.waitFor(t, "initial list", func(unit map[string]any) bool { return unit["kind"] == "snapshot" && unit["session_id"] == "chat-0" })
	initial, _ := s.projector.CurrentChat("chat-0", false)
	live.prepare(live.begin("chat-0"), initial.Cursor)
	live.activate()
	ids := []string{"chat-0", "chat-1", "chat-2"}
	send := func(kind, id string, data any) { s.bus.Publish(events.New(kind, id, "r1", data)) }
	for _, id := range ids {
		send(events.RunStarted, id, map[string]any{})
		send(events.ModelRequest, id, map[string]any{"turn": 1})
	}
	var pc strings.Builder
	start := time.Now()
	for i := range count {
		if i == 3 || (count == 24000 && i%800 == 0) {
			delay.Store(true)
		}
		token := fmt.Sprintf("t%d ", i)
		pc.WriteString(token)
		for _, id := range ids {
			send(events.ModelDelta, id, map[string]any{"turn": 1, "kind": "content", "text": token})
		}
		if i == 75 {
			send(events.ApprovalRequired, ids[0], map[string]any{"call_id": "ask-1", "name": "ask", "kind": "question", "question": "Which folder?"})
			send(agent.PhotoRequested, ids[0], agent.PhotoRequest{ID: "photo-1", SessionID: ids[0], Pairing: live.device})
			if _, err := s.writers.OpenSession("chat-new"); err != nil {
				t.Fatal(err)
			}
			send(events.SessionCreated, "chat-new", map[string]any{"session": map[string]any{"id": "chat-new", "label": "fixture-new", "run": map[string]any{"status": "idle"}}})
		}
		if count > 180 {
			time.Sleep(time.Until(start.Add(time.Duration(i+1) * time.Second / 80)))
		}
	}
	duration := time.Since(start)
	last, _ := s.projector.CurrentChat("chat-0", false)
	if last.Run.Partial != pc.String() {
		t.Error("PC text differs from input")
	}
	send("model.state", "", map[string]any{"state": "fixture-finished"})
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		phone.mu.Lock()
		var at projection.Patch
		for i := len(phone.units) - 1; i >= 0; i-- {
			u := phone.units[i]
			if u["kind"] == "patch" {
				data, _ := json.Marshal(u["data"])
				_ = json.Unmarshal(data, &at)
				if at.SessionID == "chat-0" {
					break
				}
			}
		}
		phone.mu.Unlock()
		if at.Cursor == last.Cursor {
			break
		}
	}
	phone.mu.Lock()
	defer phone.mu.Unlock()
	cursor := initial.Cursor
	joins, gaps, other := 0, 0, 0
	photos := 0
	for _, u := range phone.units {
		m, _ := u["data"].(map[string]any)
		if u["kind"] == "event" && m["type"] == events.ChatListSnapshot {
			joins++
		}
		if u["kind"] == "event" && m["type"] == agent.PhotoRequested {
			photos++
		}
		if u["kind"] != "patch" {
			continue
		}
		if m["session_id"] != "chat-0" {
			other++
			continue
		}
		var p projection.Patch
		b, _ := json.Marshal(m)
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		if p.PreviousCursor != cursor {
			gaps++
		}
		cursor = p.Cursor
	}
	if photos != 1 {
		t.Errorf("photo requests=%d", photos)
	}
	text := deviceText(phone.units)
	encoded, _ := json.Marshal(phone.units)
	t.Logf("duration=%v tokens/chat=%d joins=%d restarts=%d gaps=%d raw drops=%d other patches=%d text=%d/%d cursor=%t", duration, count, joins, restarts.Load(), gaps, rawDrops.Load(), other, len(text), pc.Len(), cursor == last.Cursor)
	if restarts.Load() != 0 || joins != 1 || gaps != 0 || rawDrops.Load() != 0 || other != 0 || text != last.Run.Partial || cursor != last.Cursor {
		t.Error("incomplete or repeated delivery")
	}
	for _, value := range []string{"ask-1", "photo-1", "fixture-new"} {
		if !strings.Contains(string(encoded), value) {
			t.Errorf("missing %s", value)
		}
	}
}

func TestPhoneQueueRecoversThePendingSuffix(t *testing.T) {
	live := newPhoneStreamState()
	live.prepare(live.begin("open"), projection.Cursor{})
	live.activate()
	q := newPhoneQueue(live)
	const total = phoneQueueSize + phoneSpillSize
	// Fill the queue, including all of its spill, then drain it across wraparound.
	for round := range 2 {
		for i := range total {
			offset := int64(i + round*total)
			if i%2 == 0 {
				if !q.offerEvent(events.Event{Type: events.ChatListPatch, Seq: offset}) {
					t.Fatal(i)
				}
			} else if !q.offerPatch(projection.Patch{SessionID: "open", PreviousCursor: projection.Cursor{Offset: offset}, Cursor: projection.Cursor{Offset: offset + 1}}) {
				t.Fatal(i)
			}
		}
		if q.offerEvent(events.Event{Type: events.ChatDeleted}) {
			t.Fatal("accepted beyond the bound")
		}
		t.Logf("retained=%d fixed queue bytes=%d", q.n, reflect.TypeOf(q).Elem().Size())
		for i := range total {
			<-q.ready
			item := q.take()
			offset := int64(i + round*total)
			if i%2 == 0 {
				if item.event == nil || item.event.Seq != offset {
					t.Fatal("event", i)
				}
			} else if item.patch.PreviousCursor.Offset != offset || item.patch.Cursor.Offset != offset+1 {
				t.Fatal("patch", i)
			}
		}
	}
}

func TestPhoneQueueMergesOnlyContiguousOpenText(t *testing.T) {
	live := newPhoneStreamState()
	live.prepare(live.begin("open"), projection.Cursor{})
	live.activate()
	q := newPhoneQueue(live)
	for i := range 9000 {
		p := projection.Patch{SessionID: "open", PreviousCursor: projection.Cursor{Offset: int64(i)}, Cursor: projection.Cursor{Offset: int64(i + 1)}, Operations: []projection.Operation{{Path: "/chat/1/text", Op: "append", Value: json.RawMessage(`"x"`)}}}
		if !q.offerPatch(p) {
			t.Fatal(i)
		}
		p.SessionID = "background"
		if !q.offerPatch(p) {
			t.Fatal(i)
		}
	}
	var n int64
	t.Logf("9000 open tokens and 9000 background tokens retained %d batches", q.n)
	for q.n > 0 {
		<-q.ready
		item := q.take()
		p := item.patch
		if p.PreviousCursor.Offset != n || item.size > phoneMergeBytes || p.SessionID != "open" {
			t.Fatal("boundary", n)
		}
		var text string
		if err := json.Unmarshal(p.Operations[0].Value, &text); err != nil {
			t.Fatal(err)
		}
		n += int64(len(text))
		if p.Cursor.Offset != n {
			t.Fatal(n)
		}
	}
	if n != 9000 {
		t.Fatal(n)
	}
}
