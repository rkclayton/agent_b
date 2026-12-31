package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
)

// A successful delivery at the PC need not mean that the phone has kept it.
type sleepingPhone struct {
	*recordingDevice
	away    atomic.Bool
	stopped chan struct{}
	fail    bool
}

func (p *sleepingPhone) Deliver(data []byte) error {
	return p.DeliverWithAck(context.Background(), data, func() {})
}

func (p *sleepingPhone) DeliverWithAck(_ context.Context, data []byte, ack func()) error {
	if !p.away.Load() {
		if err := p.recordingDevice.Deliver(data); err != nil {
			return err
		}
		if ack != nil {
			ack()
		}
		return nil
	}
	select {
	case p.stopped <- struct{}{}:
	default:
	}
	if p.fail {
		return errors.New("fixture: phone left")
	}
	return nil
}

func TestPhoneRejoinCorrectsOldRunningRows(t *testing.T) {
	for _, mode := range []string{"failed", "unacknowledged", "older-list"} {
		t.Run(mode, func(t *testing.T) {
			s := measuredServer(t, 1, 0)
			s.bus.Publish(events.New(events.RunStarted, "chat-0", "busy", map[string]any{}))
			resume := map[string]projection.Snapshot{}
			phone := &sleepingPhone{recordingDevice: &recordingDevice{}, stopped: make(chan struct{}, 1), fail: mode == "failed"}
			start := func(sink deviceSink) func() {
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { defer close(done); s.streamUnitsToDeviceResuming(ctx, sink, resume) }()
				return func() { cancel(); <-done }
			}
			disconnect := start(phone)
			defer disconnect()
			phone.waitFor(t, "running row", func(u map[string]any) bool {
				data, _ := u["data"].(map[string]any)
				run, _ := data["run"].(map[string]any)
				return u["kind"] == "snapshot" && run["status"] == "running"
			})
			phone.away.Store(mode != "older-list")
			s.bus.Publish(events.New(events.RunStopped, "chat-0", "busy", map[string]any{"reason": "done"}))
			if mode == "older-list" {
				phone.waitFor(t, "delivered stop", func(u map[string]any) bool { return u["kind"] == "patch" })
			} else {
				select {
				case <-phone.stopped:
				case <-time.After(3 * time.Second):
					t.Fatal("no stop attempted")
				}
			}
			disconnect()
			first := deviceUnitBytes(phone.units)
			_, cached := resume["chat-0"]
			newer := &recordingDevice{}
			leave := start(newer)
			defer leave()
			newer.waitFor(t, "list", func(u map[string]any) bool { return u["kind"] == "event" })
			// This event follows the join, even if there was no snapshot to wait for.
			s.bus.Publish(events.New("model.state", "", "", map[string]any{"state": "marker"}))
			newer.waitFor(t, "join end", func(u map[string]any) bool { ev, _ := u["data"].(map[string]any); return ev["type"] == "model.state" })
			leave()
			ev := newer.units[0]["data"].(map[string]any)
			data := ev["data"].(map[string]any)
			live, ok := data["live"].([]any)
			var kinds []string
			idle := false
			for _, unit := range newer.units[1:] {
				if unit["kind"] == "event" {
					continue
				}
				kinds = append(kinds, unit["kind"].(string))
				d, _ := unit["data"].(map[string]any)
				run, _ := d["run"].(map[string]any)
				if run["status"] == "idle" {
					idle = true
				}
			}
			t.Logf("first=%d resume=%v rejoin=%d live-present=%t live=%v changes=%v", first, cached, deviceUnitBytes(newer.units[:len(newer.units)-1]), ok, live, kinds)
			if !ok || len(live) != 0 {
				t.Error("a kept running row was not cleared")
			}
			if mode != "older-list" && !idle {
				t.Error("missing fresh idle snapshot")
			}
			if mode == "older-list" && (!cached || len(kinds) != 0) {
				t.Error("acknowledged chat should need only the list")
			}
		})
	}
}

func TestPhoneLiveListIncludesOldChats(t *testing.T) {
	s := measuredServer(t, 205, 0)
	s.bus.Publish(events.New(events.RunStarted, "chat-0", "busy", map[string]any{}))
	phone := &recordingDevice{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.streamUnitsToDeviceResuming(ctx, phone, nil) }()
	defer func() { cancel(); <-done }()
	u := phone.waitFor(t, "list", func(u map[string]any) bool { return u["kind"] == "event" })
	ev := u["data"].(map[string]any)
	data := ev["data"].(map[string]any)
	live, ok := data["live"].([]any)
	if !ok || !slices.Contains(live, any("chat-0")) || data["next"] == nil {
		t.Fatalf("live=%v next=%v", live, data["next"])
	}
}

func TestPhoneJoinSizeWithLiveList(t *testing.T) {
	s := measuredServer(t, 30, 10)
	s.bus.Publish(events.New(events.RunStarted, "chat-0", "busy", map[string]any{}))
	size, _ := streamInitialUnits(t, s, 31, nil)
	t.Logf("30 chats with ten entries each and one running: %d bytes", size)
}

func TestLiveListCoversKnownStatesAndOmitsUncertainCut(t *testing.T) {
	rows := map[string]projection.Snapshot{}
	for _, status := range []string{"running", "queued", "stopping", "paused", "waiting", "idle"} {
		rows[status] = projection.Snapshot{ID: status, Run: projection.Run{Status: status}}
	}
	rows["approval"] = projection.Snapshot{ID: "approval", PendingApproval: &projection.ChatEntry{}}
	want := []string{"approval", "paused", "queued", "running", "stopping", "waiting"}
	if got, _ := phoneListSnapshot(rows, nil, nil, "")["live"].([]string); !slices.Equal(got, want) {
		t.Fatalf("live=%v", got)
	}
	rows["unknown"] = projection.Snapshot{Stale: true}
	if _, present := phoneListSnapshot(rows, nil, nil, "")["live"]; present {
		t.Fatal("uncertain cut sent live")
	}
	raw, err := os.ReadFile("../../internal/appmessage/testdata/chat-list-live-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors map[string]struct{ Live []string }
	if err = json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vectors["running"].Live, []string{"fixture-001", "fixture-244"}) || vectors["idle"].Live == nil || len(vectors["idle"].Live) != 0 || vectors["unknown"].Live != nil {
		t.Fatal("live list vector")
	}
}

type deferredPhoneAck struct {
	recordingDevice
	callbacks []func()
}

func (p *deferredPhoneAck) DeliverWithAck(_ context.Context, _ []byte, ack func()) error {
	p.callbacks = append(p.callbacks, ack)
	return nil
}

func TestPhoneResumeRequiresEveryPart(t *testing.T) {
	for _, complete := range []bool{true, false} {
		phone := &deferredPhoneAck{}
		receipts := phoneReceipts{}
		receipts.track("fixture")
		snapshot := projection.Snapshot{ID: "fixture", Cursor: projection.Cursor{Offset: 23}}
		receipt := receipts.forUnit(map[string]any{"data": snapshot})
		sink := phonePartSink{t.Context(), phone, receipt}
		if err := newPhoneStreamState().sendParts(sink, [][]byte{{1}, {2}, {3}}); err != nil {
			t.Fatal(err)
		}
		receipts.remember(snapshot)
		phone.callbacks[2]()
		phone.callbacks[0]()
		if complete {
			phone.callbacks[1]()
		}
		resume := map[string]projection.Snapshot{"fixture": {ID: "fixture"}}
		receipts.finish(resume)
		if !complete {
			phone.callbacks[1]()
		}
		saved, ok := resume["fixture"]
		if ok != complete || ok && saved.Cursor != snapshot.Cursor {
			t.Fatalf("complete=%v saved=%v", complete, saved.Cursor)
		}
	}
}
