package web

import (
	"context"
	"errors"
	"fmt"
	"harness/internal/agent"
	"harness/internal/events"
	"log"
)

func (s *Server) deliverAgentMail(to string, letter agentLetter, files []events.Attachment) error {
	return s.queueAgentMail(to, letter, files, "")
}

func (s *Server) queueAgentMail(to string, letter agentLetter, files []events.Attachment, outcome string) error {
	n := &s.agentNet
	n.delivery.Lock()
	defer n.delivery.Unlock()
	if letter.mail.JobID == "" {
		letter.mail.JobID = agentJobID()
	}
	id := letter.mail.JobID
	p := &n.spool
	old, known := p.jobs[id]
	if known && (old.State == "ended" || !letter.mail.Reply || old.Mail.Reply) {
		return nil
	}
	n.mu.Lock()
	count := len(n.waiting[to])
	allowed := n.allowed[to]
	n.mu.Unlock()
	if !letter.mail.Reply && count >= agentMailWaiting {
		return fmt.Errorf("that agent's chat already has %d messages waiting", agentMailWaiting)
	}
	j := agentJobRecord{To: to, State: "sent", Mail: letter.mail, Text: letter.text, Files: files, Allowed: allowed, Outcome: outcome}
	if j.Mail.Reply {
		j.State = "reply"
		if j.Outcome == "" {
			j.Outcome = "answered"
		}
	} else if receiver, ok := s.registry.Get(to); ok {
		j.Target, _, _, _ = receiver.ImageScope()
	}
	if err := p.save(j); err != nil {
		if !j.Mail.Reply || !errors.Is(err, errAgentFull) {
			return err
		}
		j.Text, j.Files, j.Mail.FromTitle, j.Mail.Outside = "The job did not finish. The reply did not fit in the message store.", nil, "", "outside content"
		j.Outcome = "full"
		if err := p.save(j); err != nil {
			return err
		}
	}
	j = p.jobs[id]
	if !j.Mail.Reply && j.Target != "" {
		n.mu.Lock()
		rememberAgent(n.threads, &n.threadOrder, j.Mail.FromChat+"\x00"+j.Target, to)
		n.mu.Unlock()
	}
	if count == 0 && outcome != "app_closed" {
		err := s.submitAgentJob(j)
		if err == nil {
			return nil
		}
		if !errors.Is(err, agent.ErrChatBusy) {
			if errors.Is(err, errAgentRecorded) {
				p.finish(id, "duplicate")
				n.dropThread(j)
				return nil
			}
			if !j.Mail.Reply {
				p.finish(id, "refused")
				n.dropThread(j)
				return err
			}
			log.Printf("agent network: step=reply class=%T", err)
		}
	}
	n.mu.Lock()
	n.waiting[to] = append(n.waiting[to], j.letter())
	n.mu.Unlock()
	return nil
}

func (n *agentNetwork) dropThread(j agentJobRecord) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if j.Mail.Reply || len(n.waiting[j.To]) > 0 {
		return
	}
	key := j.Mail.FromChat + "\x00" + j.Target
	if n.threads[key] == j.To {
		forgetAgent(n.threads, &n.threadOrder, key)
	}
	forgetAgent(n.allowed, &n.allowOrder, j.To)
}

// The scheduler checks the journal request ID under its submission lock.
// An empty run ID is a receipt from the previous process, never a retry.
func (s *Server) submitAgentJob(j agentJobRecord) error {
	n := &s.agentNet
	result, err := s.scheduler.SubmitAttachments(agent.WithAgentMail(context.Background(), j.Mail), j.To, j.Text, j.Files)
	if err != nil {
		return err
	}
	if j.Mail.Reply {
		n.spool.finish(j.Mail.JobID, j.Outcome)
		return nil
	}
	if result.RunID == "" {
		return errAgentRecorded
	}
	n.mu.Lock()
	if n.runs[result.RunID] == nil {
		n.runs[result.RunID] = &agentMailRun{chat: j.To, mail: j.Mail}
	}
	n.mu.Unlock()
	j.State, j.Text, j.Files = "running", "", nil
	if err := n.spool.save(j); err != nil {
		log.Printf("agent network: step=advance class=%T", err)
	}
	return nil
}

var errAgentRecorded = errors.New("the job is already in the receiving chat")

func (s *Server) drainAgentMail(to string) {
	n := &s.agentNet
	for {
		n.delivery.Lock()
		n.mu.Lock()
		letters := n.waiting[to]
		if len(letters) == 0 {
			n.mu.Unlock()
			n.delivery.Unlock()
			return
		}
		j := n.spool.jobs[letters[0].mail.JobID]
		n.mu.Unlock()
		err := s.submitAgentJob(j)
		if errors.Is(err, agent.ErrChatBusy) || err != nil && j.Mail.Reply {
			if !errors.Is(err, agent.ErrChatBusy) {
				log.Printf("agent network: step=retry_reply class=%T", err)
			}
			n.delivery.Unlock()
			return
		}
		n.mu.Lock()
		if len(letters) == 1 {
			delete(n.waiting, to)
		} else {
			n.waiting[to] = letters[1:]
		}
		n.mu.Unlock()
		if err != nil {
			n.dropThread(j)
		}
		n.delivery.Unlock()
		if err == nil {
			return
		}
		reason := "The job did not finish. The receiving chat refused it."
		if errors.Is(err, errAgentRecorded) {
			reason = agentInterrupted
		}
		s.closeInterruptedJob(j, reason)
	}
}

func (s *Server) closeInterruptedJob(j agentJobRecord, reason string) {
	mail := events.AgentMail{JobID: j.Mail.JobID, Reply: true, FromChat: j.To, FromID: j.Target, From: "Agent", Hop: j.Mail.Hop + 1, Limit: j.Mail.Limit}
	if chat, ok := s.registry.Get(j.To); ok {
		state := chat.Snapshot()
		mail.From, mail.FromID, mail.FromTitle = state.AgentName, state.AgentID, state.Label
	}
	if s.agentHopRefusal(mail, j.To, j.Mail.FromChat) != nil {
		s.agentNet.completeJob(mail.JobID, "hop_limit")
		return
	}
	if err := s.queueAgentMail(j.Mail.FromChat, agentLetter{mail: mail, text: reason}, nil, "interrupted"); err != nil {
		log.Printf("agent network: step=interrupt class=%T", err)
	}
}

func (s *Server) reloadAgentMail() {
	n := &s.agentNet
	n.delivery.Lock()
	n.mu.Lock()
	n.threads, n.allowed, n.waiting, n.runs = map[string]string{}, map[string]bool{}, map[string][]agentLetter{}, map[string]*agentMailRun{}
	n.loadSpool(s.agentNetworkDir())
	n.mu.Unlock()
	n.delivery.Unlock()
	s.ResumeAgentMail()
}

// ResumeAgentMail runs after retained chats and their request indexes are available.
func (s *Server) ResumeAgentMail() {
	n := &s.agentNet
	n.delivery.Lock()
	jobs := n.spool.ordered()
	n.delivery.Unlock()
	if len(jobs) == 0 {
		return
	}
	if client, ok := s.brokerHost().(*BrokerClient); ok && s.ConfigSnapshot().AgentNetwork.Enabled {
		client.learnPlan(context.Background())
	}
	for _, j := range jobs {
		if j.Cross != nil {
			continue
		}
		if j.State == "running" || j.State == "waiting" {
			n.dropThread(j)
			s.closeInterruptedJob(j, agentInterrupted)
		}
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		if j.Cross == nil && (j.State == "sent" || j.State == "reply") && !seen[j.To] {
			seen[j.To] = true
			s.drainAgentMail(j.To)
		}
	}
}

func (s *Server) stopAgentMail(to string, all bool) {
	n := &s.agentNet
	n.delivery.Lock()
	defer n.delivery.Unlock()
	n.mu.Lock()
	var stopped []agentLetter
	for target, letters := range n.waiting {
		if !all && target != to {
			continue
		}
		keep := letters[:0]
		for _, letter := range letters {
			if letter.mail.Reply {
				keep = append(keep, letter)
			} else {
				stopped = append(stopped, letter)
			}
		}
		if len(keep) > 0 {
			n.waiting[target] = keep
		} else {
			delete(n.waiting, target)
		}
	}
	n.mu.Unlock()
	for _, letter := range stopped {
		s.agentNetworkLine(letter.mail.FromChat, "The job did not finish. The person stopped it before it ran.")
		n.spool.finish(letter.mail.JobID, "stopped")
	}
}
