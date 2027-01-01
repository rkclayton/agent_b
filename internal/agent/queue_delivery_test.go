package agent

import (
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"testing"
)

func TestModelWaitTakenBeforeRestart(t *testing.T) {
	_, conn, item, s := schedulerFixture(t, "http://127.0.0.1:1")
	s.HoldModel(item.ID, conn.ID)
	var records []events.Event
	s.bus.SetSink(func(e events.Event) error { records = append(records, e); return nil })
	result, err := s.Submit(t.Context(), item.ID, "fixture")
	if err != nil || !result.Queued {
		t.Fatalf("submit %v %v", result, err)
	}
	id := s.pending[item.ID][0].userMessageID
	// A replacement history can land between queueing and the next model
	// boundary. The pending entry still has to be acknowledged in the journal.
	item.RemoveMessages([]string{id})
	s.mu.Lock()
	got := s.deliverPendingLocked(item.ID)
	s.mu.Unlock()
	if len(got) != 1 || got[0].userMessageID != id {
		t.Fatal("missing delivery")
	}
	state := projection.Empty(item.ID)
	for i, e := range records {
		if e.Type != events.MessageQueued {
			continue
		}
		e.Seq = int64(i + 1)
		state, _, err = projection.Next(state, projection.Record{Cursor: projection.Cursor{Generation: "fixture", Offset: e.Seq}, Event: e})
		if err != nil {
			t.Fatal(err)
		}
	}
	if state.QueuedMessages != 0 || len(state.QueuedMessageIDs) > 0 {
		t.Fatalf("still queued %v", state.QueuedMessageIDs)
	}
	restored := &session.Session{ID: item.ID}
	restored.Append(events.Message{ID: id, Role: "user"})
	restored.SetQueuedMessageIDs(state.QueuedMessageIDs)
	if s.RestoreQueue(restored) != 0 {
		t.Fatal("replayed delivered message")
	}
}
