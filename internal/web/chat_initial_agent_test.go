package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

func agentNoticeFixture(t *testing.T) agentConnectionFixture {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeModelDone(w) }))
	t.Cleanup(model.Close)
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	f.server.mu.Lock()
	for _, name := range []string{"Research", "Review"} {
		f.server.cfg.Agents = append(f.server.cfg.Agents, config.Agent{Name: name, B: f.oldID, OwnerID: config.NewAgentOwnerID(), Toolset: config.FullToolset()})
	}
	f.server.mu.Unlock()
	projector := projection.NewStore()
	f.server.SetProjection(projector, f.writers)
	f.server.bus.SetSink(nil)
	f.server.bus.SetDurableSink(f.writers.WriteRecord, projector.Apply, projector.MarkStale)
	return f
}

func agentNoticeTranscript(chat []projection.ChatEntry) []string {
	var lines []string
	for _, entry := range chat {
		if entry.Type == "user" || entry.Type == "notice" && (strings.HasPrefix(entry.Text, "Chat started with ") || strings.HasPrefix(entry.Text, "Agent changed from ") || strings.HasPrefix(entry.Text, "Agent · ")) {
			lines = append(lines, entry.Text)
		}
	}
	return lines
}

func sendAgentNoticeFixture(t *testing.T, f agentConnectionFixture, chat *session.Session, text string) {
	t.Helper()
	if _, err := f.scheduler.Submit(context.Background(), chat.ID, text); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !f.scheduler.Active(chat.ID) }, "the stand-in run did not finish")
}

func TestPickedInitialAgentJournalAndPhone35t(t *testing.T) {
	f := agentNoticeFixture(t)
	chat, err := f.registry.Create("Selected agent fixture", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"research", "review"} {
		if err := f.registry.SetAgent(chat.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if view, _, ok := f.server.openProjectedChat(chat.ID); !ok || len(agentNoticeTranscript(view.Chat)) != 0 {
		t.Fatal("a pre-turn pick added a visible notice")
	}
	before := projection.NewStore()
	if _, err := before.Snapshot(f.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	if view, ok := before.CurrentChat(chat.ID, true); !ok || !view.InitialAgentPending {
		t.Fatal("replaying the pre-turn journal lost the pending choice")
	}
	sendAgentNoticeFixture(t, f, chat, "First fixture message.")
	sendAgentNoticeFixture(t, f, chat, "Second fixture message.")
	want := []string{"Chat started with Review.", "First fixture message.", "Second fixture message."}
	live, _, ok := f.server.openProjectedChat(chat.ID)
	if lines := agentNoticeTranscript(live.Chat); !ok || !slices.Equal(lines, want) {
		t.Fatalf("live transcript %q, want %q", lines, want)
	}
	reopened := projection.NewStore()
	if _, err := reopened.Snapshot(f.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	if view, ok := reopened.CurrentChat(chat.ID, true); !ok || view.InitialAgentPending || !slices.Equal(agentNoticeTranscript(view.Chat), want) {
		t.Fatalf("replayed transcript %q, want %q", agentNoticeTranscript(view.Chat), want)
	}
	reply := dispatch(t, f.server, fmt.Sprintf(`{"v":1,"kind":"request","id":"initial-agent-open","route":"chat.open","body":{"session_id":%q}}`, chat.ID))
	var data struct{ Snapshot projection.Snapshot }
	if reply.Status != http.StatusOK || json.Unmarshal(reply.Body, &data) != nil {
		t.Fatalf("phone chat.open returned HTTP %d", reply.Status)
	}
	if lines := agentNoticeTranscript(data.Snapshot.Chat); !slices.Equal(lines, want) {
		t.Fatalf("phone transcript %q, want %q", lines, want)
	}
}

func TestOriginalAgentStaysQuietAndLaterChangeReplays35t(t *testing.T) {
	f := agentNoticeFixture(t)
	chat, err := f.registry.Create("Original agent fixture", "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	sendAgentNoticeFixture(t, f, chat, "First fixture message.")
	if view, _, ok := f.server.openProjectedChat(chat.ID); !ok || !slices.Equal(agentNoticeTranscript(view.Chat), []string{"First fixture message."}) {
		t.Fatalf("unexpected transcript for an unchanged agent: %q", agentNoticeTranscript(view.Chat))
	}
	if err := f.registry.SetAgent(chat.ID, "research"); err != nil {
		t.Fatal(err)
	}
	if view, _, _ := f.server.openProjectedChat(chat.ID); !strings.HasPrefix(view.Chat[len(view.Chat)-1].Key, "switched:") {
		t.Fatalf("the change is not marked for its own row: %+v", view.Chat[len(view.Chat)-1])
	}
	// An old journal's notice has the same event shape and remains visible on replay.
	f.server.bus.Publish(events.New(events.SessionUpdated, chat.ID, "", map[string]any{"notice": "Agent changed from Research to Review."}))
	reopened := projection.NewStore()
	if _, err := reopened.Snapshot(f.writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	view, _ := reopened.CurrentChat(chat.ID, true)
	want := []string{"First fixture message.", "Agent · Coder → Research", "Agent changed from Research to Review."}
	if lines := agentNoticeTranscript(view.Chat); !slices.Equal(lines, want) {
		t.Fatalf("replayed changes %q, want %q", lines, want)
	}
}
