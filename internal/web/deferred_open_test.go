package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/events"
	"harness/internal/projection"
	"runtime"
	"testing"
	"time"
)

func TestDeferredChatAnswers(t *testing.T) {
	for _, route := range []string{"chat.open", "resync", "chat.history", "desktop"} {
		for _, phase := range []string{"before", "during", "after", "empty", "failed", "partial"} {
			t.Run(route+"/"+phase, func(t *testing.T) {
				const id = "chat-0"
				n := 120
				if phase == "empty" {
					n = 0
				}
				s := measuredServer(t, 1, 2*n)
				full := s.projector.CurrentSnapshot()[id]
				row := s.projector.CurrentList("-")[id]
				if len(full.Chat) != n {
					t.Fatalf("fixture %d", len(full.Chat))
				}
				rename := func() {
					s.projector.Apply(events.New(events.SessionRenamed, id, "", map[string]any{"label": "new title", "by": "user"}), events.LogCursor{Generation: full.Cursor.Generation, Offset: full.Cursor.Offset + 1})
				}
				reads := 0
				s.projector.SeedChatList(row, func() (projection.Snapshot, error) {
					reads++
					if phase == "during" {
						rename()
					}
					if phase == "failed" {
						return projection.Snapshot{}, errors.New("broken journal")
					}
					if phase == "partial" {
						return row, nil
					}
					return full, nil
				})
				switch phase {
				case "before":
					rename()
				case "after":
					if _, ok, err := s.projector.OpenDeferred(id); !ok || err != nil {
						t.Fatal(err)
					}
					rename()
				}
				var body []byte
				var status int
				if route == "desktop" {
					out := s.stateReply(caller{ctx: t.Context()}, id)
					status, body = out.status, out.raw
				} else {
					answer := dispatch(t, s, fmt.Sprintf(`{"v":1,"kind":"request","id":"read","route":%q,"body":{"session_id":%q}}`, route, id))
					status, body = answer.Status, answer.Body
				}
				if phase == "failed" || phase == "partial" {
					if phase == "partial" {
						index := map[string]chatReadRoute{"desktop": desktopRead, "chat.open": phoneOpen, "resync": phoneResync, "chat.history": phoneHistory}[route]
						if s.missingHistory[index].Load() != 1 {
							t.Error("missing route count")
						}
					}
					if status < 400 {
						t.Errorf("failed read status %d", status)
					}
					return
				}
				var response struct {
					Snapshot projection.Snapshot
					Sessions map[string]projection.Snapshot
					Chat     []projection.ChatEntry
				}
				if status != 200 || json.Unmarshal(body, &response) != nil {
					t.Fatalf("response status %d", status)
				}
				view := response.Snapshot
				if route == "resync" || route == "desktop" {
					view = response.Sessions[id]
				}
				if route == "chat.history" {
					view.Chat = response.Chat
				}
				if view.Chat == nil || len(view.Chat) != min(n, firstScreenEntries) || reads != 1 {
					t.Fatalf("status %d chat null=%t count=%d reads=%d", status, view.Chat == nil, len(view.Chat), reads)
				}
				if n > 0 && (view.Chat[len(view.Chat)-1].Key != full.Chat[n-1].Key || route != "chat.history" && view.Label != "new title") {
					t.Errorf("newest message or rename lost, label %q", view.Label)
				}
			})
		}
	}
}

func TestEmptyPhoneListChat(t *testing.T) {
	s := measuredServer(t, 1, 0)
	for _, route := range []string{"state", "chat.list.page"} {
		answer := dispatch(t, s, fmt.Sprintf(`{"v":1,"kind":"request","id":"rows","route":%q,"body":{}}`, route))
		var data struct {
			Sessions map[string]projection.Snapshot
		}
		if answer.Status != 200 || json.Unmarshal(answer.Body, &data) != nil || data.Sessions["chat-0"].Chat == nil {
			t.Errorf("%s empty chat missing", route)
		}
	}
}

func TestDeferredJournalBurst(t *testing.T) {
	s := measuredServer(t, 1, 240)
	const id = "chat-0"
	full := s.projector.CurrentSnapshot()[id]
	s.projector.SeedChatList(s.projector.CurrentList("-")[id], func() (projection.Snapshot, error) { return full, nil })
	for i := 0; i < 100; i++ {
		event := events.New(events.SessionRenamed, id, "", map[string]any{"label": fmt.Sprint("label-", i), "by": "user"})
		at, err := s.writers.WriteRecord(event)
		if err != nil {
			t.Fatal(err)
		}
		s.projector.Apply(event, at)
	}
	if _, ok := s.projector.CurrentChat(id, true); ok {
		t.Fatal("list row considered loaded")
	}
	start := time.Now()
	got, found, err := s.projector.OpenDeferred(id)
	t.Logf("100 live events before first read: %v", time.Since(start))
	if err != nil || !found || len(got.Chat) != 120 || got.Label != "label-99" {
		t.Fatalf("history=%d label=%s found=%v err=%v", len(got.Chat), got.Label, found, err)
	}
}

func TestDeferredOpeningCost(t *testing.T) {
	s := measuredServer(t, 0, 0)
	ids := make([]string, 1000)
	for i := range ids {
		ids[i] = fmt.Sprintf("fixture-%04d", i)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	reads := 0
	for _, id := range ids {
		row := projection.Snapshot{ID: id, HistoryTotal: 120}
		s.projector.SeedChatList(row, func() (projection.Snapshot, error) { reads++; return row, nil })
	}
	rows := s.projector.CurrentList("-")
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	if len(rows) != 1000 || reads != 0 {
		t.Fatalf("rows %d reads %d", len(rows), reads)
	}
	t.Logf("1000 rows, no reads, %v, %d allocated bytes", elapsed, after.TotalAlloc-before.TotalAlloc)
}
