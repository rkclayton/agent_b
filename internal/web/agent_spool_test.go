package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"harness/internal/events"
)

func TestAgentWaitingRestart(t *testing.T) {
	s, a, _ := twoAgents(t)
	b, err := s.registry.Create("Inbox", "beta", "")
	if err != nil {
		t.Fatal(err)
	}
	state := b.Snapshot().Run
	state.Status = "running"
	b.SetRun(state)
	rememberAgent(s.agentNet.allowed, &s.agentNet.allowOrder, b.ID, true)
	for _, text := range []string{"first", "second"} {
		if err := s.sendAgentMail(b.ID, a, events.AgentMail{From: "Alpha", FromChat: a.ID, Hop: 1, Limit: 4}, text, nil); err != nil {
			t.Fatal(err)
		}
	}
	s.startAgentNetwork()
	got := s.agentNet.waiting[b.ID]
	if len(got) != 2 || got[0].text != "first" || got[1].text != "second" {
		t.Fatalf("kept %d of two waiting messages", len(got))
	}
	if !s.agentNet.allowed[b.ID] {
		t.Fatal("lost Allow")
	}
	state.Status = "idle"
	b.SetRun(state)
	s.ResumeAgentMail()
	eventually(t, "both queued answers", func() bool { return len(mailIn(a)) == 2 && !a.IsRunning() && !b.IsRunning() })
	if len(mailIn(b)) != 2 || mailIn(b)[0].JobID != got[0].mail.JobID || mailIn(b)[1].JobID != got[1].mail.JobID {
		t.Fatal("out of order")
	}
	if err := s.deliverAgentMail(b.ID, got[0], nil); err != nil {
		t.Fatal(err)
	}
	if len(mailIn(b)) != 2 {
		t.Fatal("duplicate")
	}
	s.agentNet.mu.Lock()
	defer s.agentNet.mu.Unlock()
	if s.agentNet.allowed[b.ID] {
		t.Fatal("expired grant retained")
	}
}

func TestAgentEndReply(t *testing.T) {
	s, a, _ := twoAgents(t)
	b, err := s.registry.Create("Inbox", "beta", "")
	if err != nil {
		t.Fatal(err)
	}
	s.finishAgentJob(b, &agentMailRun{mail: events.AgentMail{From: "Alpha", FromChat: a.ID, Hop: 1, Limit: 4}}, "app_ended", "")
	if len(mailIn(a)) != 1 {
		t.Fatal("missing closing message")
	}
	eventually(t, "reply ended", func() bool { return !a.IsRunning() })
}

func TestAgentAllowEviction(t *testing.T) {
	s, a, _ := twoAgents(t)
	n := &s.agentNet
	for i := range agentNetworkChats {
		rememberAgent(n.allowed, &n.allowOrder, fmt.Sprint(i), true)
	}
	shown := cards(s)
	answer := make(chan string, 1)
	go func() {
		answer <- s.admitAgentMail(context.Background(), a, "job", events.Message{ID: "message", Content: "check", AgentMail: &events.AgentMail{From: "Beta", Hop: 1, Limit: 4}})
	}()
	if err := s.runner.Gate().Decide(a.ID, nextCard(t, shown)["call_id"].(string), "once"); err != nil {
		t.Fatal(err)
	}
	if why := <-answer; why != "" {
		t.Fatal(why)
	}
	if len(n.allowed) != agentNetworkChats || !n.allowed[a.ID] || n.allowed["0"] || !n.allowed["1"] {
		t.Fatalf("kept %d of 512 Allows", len(n.allowed))
	}
}
func TestAgentJournalBeforeSpoolAdvance(t *testing.T) {
	s, a, _ := twoAgents(t)
	b, err := s.registry.Create("Inbox", "beta", "")
	if err != nil {
		t.Fatal(err)
	}
	id := agentJobID()
	mail := events.AgentMail{JobID: id, From: "Alpha", FromChat: a.ID, Hop: 1, Limit: 4}
	if err := s.agentNet.spool.save(agentJobRecord{To: b.ID, State: "sent", Mail: mail, Text: "already received"}); err != nil {
		t.Fatal(err)
	}
	s.runner.AppendUser(b, events.Message{Role: "user", ID: "once", RequestID: "agent-" + id, AgentMail: &mail, Content: "already received"})
	s.reloadAgentMail()
	eventually(t, "one interrupted answer", func() bool { return len(mailIn(a)) == 1 && !a.IsRunning() })
	if len(mailIn(b)) != 1 || b.IsRunning() {
		t.Fatal("duplicate started")
	}
	for _, m := range a.MessagesCopy() {
		if m.AgentMail != nil && m.Content == agentInterrupted {
			return
		}
	}
	t.Fatal("wrong outcome")
}

func TestAgentSpoolBound(t *testing.T) {
	var n agentNetwork
	root := t.TempDir()
	n.loadSpool(root)
	p := &n.spool
	start := time.Now()
	job := agentJobRecord{State: "sent", Text: strings.Repeat("x", 33000)}
	var first string
	for i := range agentSpoolEntries {
		job.Mail.JobID = agentJobID()
		if i == 0 {
			first = job.Mail.JobID
		}
		if err := p.save(job); err != nil {
			t.Fatal(i, err)
		}
	}
	t.Logf("%d slots, %d charged bytes in %s", len(p.jobs), p.bytes, time.Since(start))
	job.Mail.JobID = agentJobID()
	if err := p.save(job); !errors.Is(err, errAgentFull) {
		t.Fatal(err)
	}
	job.Text = strings.Repeat("x", 1<<20)
	job.Mail.JobID = first
	if err := p.save(job); !errors.Is(err, errAgentFull) {
		t.Fatal(err)
	}
	p.finish(first, "done")
	job.Mail.JobID = agentJobID()
	job.Text = "fits"
	if err := p.save(job); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.jobs[first]; ok || len(p.jobs) != 1000 || p.bytes > agentSpoolBytes {
		t.Fatal("capacity or eviction")
	}
}
