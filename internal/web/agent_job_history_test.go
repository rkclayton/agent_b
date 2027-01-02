package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
)

func TestAgentJobFreshRequest(t *testing.T) {
	s, a, say := twoAgents(t)
	shown := cards(s)
	say("TELL Beta: summarize secret-one")
	first := nextCard(t, shown)
	b := chatOf(s, "beta")
	id := first["call_id"].(string)
	if err := s.runner.Gate().Decide(b.ID, id, "once"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "first reply", func() bool { return len(mailIn(a)) == 1 && !a.IsRunning() && !b.IsRunning() })
	say("TELL Beta: list folders")
	second := nextCard(t, shown)
	var other string
	for _, chat := range s.registry.List() {
		if chat.ID == a.ID || chat.ID == b.ID {
			continue
		}
		other = chat.ID
		for _, m := range chat.MessagesCopy() {
			if strings.Contains(m.Content, "secret-one") {
				t.Fatal("old work leaked")
			}
		}
	}
	if other == "" {
		t.Fatal("no fresh job")
	}
	if err := s.runner.Gate().Decide(other, second["call_id"].(string), "deny"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "second reply", func() bool { return len(mailIn(a)) == 2 && !a.IsRunning() })
}

func TestAgentJobStopAndRestart(t *testing.T) {
	s, a, say := twoAgents(t)
	shown := cards(s)
	say("TELL Beta: check disk space")
	nextCard(t, shown)
	b := chatOf(s, "beta")
	for range 3 {
		if _, err := s.talkToAgent(context.Background(), a, "Beta", "more", nil); err != nil {
			t.Fatal(err)
		}
	}
	n := &s.agentNet
	n.mu.Lock()
	waiting := len(n.waiting[b.ID])
	n.mu.Unlock()
	if waiting != 3 {
		t.Fatal(waiting)
	}
	s.stopRun(caller{}, stopInput{SessionID: b.ID})
	eventually(t, "stopped", func() bool { return !b.IsRunning() && len(mailIn(a)) == 1 && !a.IsRunning() })
	if len(mailIn(b)) != 1 || len(shown) != 0 {
		t.Fatal("waiting job started")
	}
	n.mu.Lock()
	clear(n.threads)
	clear(n.runs)
	n.mu.Unlock()
	if _, err := s.talkToAgent(context.Background(), b, "Alpha", "reply after restart", nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "routed to original", func() bool { return len(mailIn(a)) == 2 && !a.IsRunning() })
	if len(s.registry.List()) != 2 || !mailIn(a)[1].Reply {
		t.Fatal("wrong target")
	}
}
func TestAgentJobHistory(t *testing.T) {
	now := time.Now().UTC()
	m := events.Message{ID: "one", Role: "user", Content: "Read the list", AgentMail: &events.AgentMail{From: "Alpha", FromChat: "a", FromTitle: "Lists"}}
	e := events.New(events.MessageAppended, "b", "", map[string]any{"message": m})
	e.TS = now.Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
	row, patch, err := projection.Next(projection.Empty("b"), projection.Record{Event: e})
	if err != nil {
		t.Fatal(err)
	}
	row.Run.Status = "idle"
	if !oldJob(row, now) || oldJob(row, now.Add(-time.Minute)) {
		t.Fatal("archive boundary", row.AgentJob, row.ListActivity)
	}
	if phoneChatListPatch(row, patch, false)["session"].(map[string]any)["agent_job"] == nil {
		t.Fatal("missing phone job")
	}
	row.Run.Status = "paused"
	if oldJob(row, now) {
		t.Fatal("waiting job archived")
	}
}

func TestAgentJobArchiveStillSearchable(t *testing.T) {
	s, registry, writers, _, _, _ := consoleServer(t)
	defer writers.Close()
	s.bus.SetSink(nil)
	s.bus.SetDurableSink(writers.WriteRecord, s.projector.Apply, s.projector.MarkStale)
	item, err := registry.Create("From Alpha: list folders", s.ConfigSnapshot().DefaultAgentID(), "")
	if err != nil {
		t.Fatal(err)
	}
	m := events.Message{ID: "m-2", Role: "user", Content: "List folders for the weekend", AgentMail: &events.AgentMail{From: "Alpha", FromChat: "original", FromTitle: "Weekend"}}
	item.AppendUser(m)
	s.bus.Publish(events.New(events.MessageAppended, item.ID, "", map[string]any{"message": m}))
	if _, err := s.projector.Snapshot(writers.SessionCursors()); err != nil {
		t.Fatal(err)
	}
	s.reviewJobs(context.Background(), time.Now().Add(8*24*time.Hour))
	if !s.chats.ArchivedIDs()[item.ID] || item.Snapshot().Label != "List folders for the weekend" {
		t.Fatal("legacy job not named and archived", item.Snapshot().Label)
	}
	_, hits, err := s.chats.Search("weekend", false)
	data, _ := json.Marshal(hits)
	if err != nil || !strings.Contains(string(data), item.ID) {
		t.Fatal("lost archived job", err, string(data))
	}
}

func TestAgentJobRestoreReply(t *testing.T) {
	original, asker, say := twoAgents(t)
	shown := cards(original)
	say("TELL Beta: check the folder")
	nextCard(t, shown)
	b := chatOf(original, "beta")
	saved := b.Snapshot()
	original.stopRun(caller{}, stopInput{SessionID: b.ID})
	eventually(t, "original ended", func() bool { return len(mailIn(asker)) == 1 && !asker.IsRunning() })
	fresh, a, _ := twoAgents(t)
	saved.OwnerID = fresh.ConfigSnapshot().Agents[1].OwnerID
	saved.Run.Status = "idle"
	restored, err := fresh.registry.Restore(saved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.talkToAgent(context.Background(), restored, "Alpha", "restored answer", nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "restored route", func() bool { return len(mailIn(a)) == 1 && !a.IsRunning() })
	if len(fresh.registry.List()) != 2 || !mailIn(a)[0].Reply || mailIn(a)[0].FromChat != b.ID {
		t.Fatal("wrong restored origin")
	}
}

func TestAgentJobDeniedCommand(t *testing.T) {
	s, a, _ := twoAgents(t)
	b, err := s.registry.Create("Report", "beta", "")
	if err != nil {
		t.Fatal(err)
	}
	n := &s.agentNet
	run := &agentMailRun{chat: b.ID, mail: events.AgentMail{From: "Alpha", FromChat: a.ID, Hop: 1, Limit: 4}}
	n.runs["job"] = run
	n.commandDenied("job", "shell", "git status --short")
	b.Append(events.Message{ID: "reply", Role: "assistant", Content: "I checked the other files."})
	s.agentRunEnded(b, "job", "done", "")
	eventually(t, "denial reported", func() bool { return len(mailIn(a)) == 1 && !a.IsRunning() })
	for _, m := range a.MessagesCopy() {
		if m.AgentMail != nil && strings.Contains(m.Content, "The person said no to this command: shell \"git status --short\"") && strings.Contains(m.Content, "other files") {
			return
		}
	}
	t.Fatal("missing denied command")
}

func TestAgentJobDenialBound(t *testing.T) {
	r := &agentMailRun{}
	n := agentNetwork{runs: map[string]*agentMailRun{"job": r}}
	for range 1000 {
		n.commandDenied("job", "shell", strings.Repeat("x", 2000))
	}
	report := r.reportDenials("")
	if len(r.denied) != 8 || !strings.Contains(report, "992 more") || len(report) > 4600 {
		t.Fatal(len(report))
	}
	t.Logf("1000 denials, %d reported bytes", len(report))
}
