package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/agent"
	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

// Only the local profile creates these records. Never decode a spool
// record, permission or attachment path from the other installation.
func validJobRoster(v string) bool { return len(v) == 64 && strings.Trim(v, "0123456789abcdef") == "" }

type machineRecord struct {
	Peer, Roster string
	Inbound      bool
	Frame        machineFrame
	Paths        []string `json:",omitempty"`
}
type machineJobUse struct {
	At           time.Time
	Job, Request string
	Hop          int
}
type machinePolicy struct {
	Mode   string
	Recent []machineJobUse
}

type machineJobs struct {
	directory machineDirectory
	member    func(string, string) bool
	s         *Server
	// All indexes below are protected by agentNet.delivery.
	peers   map[string]*jobPipe
	active  map[string]string
	answers map[string]map[string]bool
}

func (s *Server) machineJobsOn() bool { return s.agentNet.remote.Load() != nil && s.AgentNetworkOn() }
func (s *Server) machineLinksOn() bool {
	return s.ConfigSnapshot().AgentNetwork.DesktopEnabled || s.machineJobsOn()
}
func (m *machineJobs) policyPath(p *jobPipe) string {
	return filepath.Join(m.s.agentNetworkDir(), "links", p.roster+"-"+p.peer+".json")
}
func (m *machineJobs) policy(p *jobPipe) machinePolicy {
	var v machinePolicy
	data, err := os.ReadFile(m.policyPath(p))
	if err == nil && json.Unmarshal(data, &v) == nil {
		return v
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("agent network: step=load_link class=%T", err)
	}
	return machinePolicy{Mode: config.AgentJobsOff}
}
func (m *machineJobs) savePolicy(p *jobPipe, v machinePolicy) error {
	if !validDesktopKeyID(p.peer) || !validJobRoster(p.roster) {
		return broker.ErrDesktopTicket
	}
	path := m.policyPath(p)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err = os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
func (m *machineJobs) setMode(roster, peer, mode string) error {
	switch mode {
	case config.AgentJobsOff, config.AgentJobsAsk, config.AgentJobsAskThenRun, config.AgentJobsRun:
	default:
		return errJobFrame
	}
	if !validDesktopKeyID(peer) || !validJobRoster(roster) {
		return broker.ErrDesktopTicket
	}
	n := &m.s.agentNet
	n.delivery.Lock()
	defer n.delivery.Unlock()
	p := &jobPipe{roster: roster, peer: peer}
	v := m.policy(p)
	v.Mode = mode
	return m.savePolicy(p, v)
}

// Count locally accepted IDs, even after a disconnect. No hop, quota,
// approval or permission appears in the incoming task schema.
func (m *machineJobs) admit(p *jobPipe, f machineFrame) (int, error) {
	v := m.policy(p)
	switch v.Mode {
	case config.AgentJobsAsk, config.AgentJobsAskThenRun, config.AgentJobsRun:
	default:
		return 0, errors.New("Jobs from this machine are off.")
	}
	if m.active[p.peer] != "" {
		return 0, errors.New("This machine already has a job running.")
	}
	now := time.Now().UTC()
	kept := v.Recent[:0]
	hop, count := 1, 0
	for _, use := range v.Recent {
		if now.Sub(use.At) >= time.Hour {
			continue
		}
		if use.Job == f.ID {
			return 0, errors.New("This job was already accepted.")
		}
		kept = append(kept, use)
		if use.Request == f.Task.Context {
			hop = max(hop, use.Hop+1)
			count++
		}
	}
	if len(kept) >= 20 {
		return 0, errors.New("This machine has sent 20 jobs in the last hour.")
	}
	if count >= 16 {
		return 0, errors.New("This request has reached 16 jobs.")
	}
	if hop > m.s.ConfigSnapshot().AgentNetwork.Hops() {
		return 0, errors.New("This request reached the hop limit.")
	}
	v.Recent = append(kept, machineJobUse{now, f.ID, f.Task.Context, hop})
	if err := m.savePolicy(p, v); err != nil {
		return 0, errors.New("The receiving machine could not save its job count.")
	}
	return hop, nil
}

func machineResult(id, request, state, text string, parts []machinePart) machineFrame {
	t := &machineTask{ID: id, Context: request, Status: machineStatus{State: state, Message: &machineMessage{ID: agentJobID(), Role: "ROLE_AGENT", Parts: []machinePart{{Text: text}}}}}
	for _, part := range parts {
		t.Artifacts = append(t.Artifacts, machineArtifact{ID: agentJobID(), Parts: []machinePart{part}})
	}
	return machineFrame{Op: "result", ID: id, Task: t}
}

func (m *machineJobs) send(chat *session.Session, roster, peer, target, text string, files []string) (string, error) {
	if !m.s.machineJobsOn() || !validJobRoster(roster) || !validDesktopKeyID(peer) || !m.member(roster, peer) {
		return "", broker.ErrDesktopTicket
	}
	paths, parts, err := m.s.jobSources(chat, files)
	if err != nil {
		return "", err
	}
	n := &m.s.agentNet
	id := agentJobID()
	snapshot := chat.Snapshot()
	// Calls in a single person's turn share the same context even when
	// made concurrently. A receiving job propagates its existing context.
	seed := snapshot.Run.RunID
	for i := len(snapshot.Messages) - 1; i >= 0; i-- {
		msg := snapshot.Messages[i]
		if msg.Role == "user" && msg.AgentMail == nil {
			seed = msg.ID
			break
		}
	}
	sum := sha256.Sum256([]byte(roster + "\x00" + chat.ID + "\x00" + seed))
	request := hex.EncodeToString(sum[:16])
	n.delivery.Lock()
	n.mu.Lock()
	run := n.runs[snapshot.Run.RunID]
	n.mu.Unlock()
	if run != nil {
		if parent := n.spool.jobs[run.mail.JobID]; parent.Cross != nil && parent.Cross.Frame.Task != nil {
			request = parent.Cross.Frame.Task.Context
		}
	}
	f := machineFrame{Op: "submit", ID: id, Agent: target, Task: &machineTask{ID: id, Context: request, Status: machineStatus{State: jobSubmitted}, History: []machineMessage{{ID: agentJobID(), Role: "ROLE_USER", Parts: append([]machinePart{{Text: text}}, parts...)}}}}
	if !f.valid() {
		n.delivery.Unlock()
		return "", errJobFrame
	}
	j := agentJobRecord{State: "sent", To: chat.ID, Target: target, Mail: events.AgentMail{JobID: id}, Cross: &machineRecord{Peer: peer, Roster: roster, Frame: f, Paths: paths}}
	err = n.spool.save(j)
	p := m.peers[peer]
	n.delivery.Unlock()
	if err != nil {
		return "", err
	}
	return id, m.s.transmitJob(p, j)
}

func (m *machineJobs) receive(p *jobPipe, frame desktopFrame) error {
	f, err := p.decode(frame)
	if err != nil {
		return err
	}
	if !m.s.machineJobsOn() || !m.member(p.roster, p.peer) {
		return broker.ErrDesktopTicket
	}
	n := &m.s.agentNet
	n.delivery.Lock()
	if f.Card != nil {
		n.delivery.Unlock()
		return m.rememberCard(p, *f.Card)
	}
	j, reply, err := m.accept(p, f)
	n.delivery.Unlock()
	if err != nil {
		return err
	}
	if reply.Op != "" {
		return p.emit(reply)
	}
	if j.Cross != nil {
		return m.s.transmitJob(p, j)
	}
	return nil
}

func (m *machineJobs) accept(p *jobPipe, f machineFrame) (agentJobRecord, machineFrame, error) {
	var none agentJobRecord
	var no machineFrame
	n := &m.s.agentNet
	j, known := n.spool.jobs[f.ID]
	if known && (j.Cross == nil || j.Cross.Peer != p.peer || j.Cross.Roster != p.roster) {
		return none, no, broker.ErrDesktopTicket
	}
	if known && j.State == "ended" {
		if f.Op == "result" && !j.Cross.Inbound {
			return none, machineFrame{Op: "ack", ID: f.ID}, nil
		}
		return none, no, nil
	}
	switch f.Op {
	case "status":
		if !known || j.Cross.Inbound || j.Cross.Frame.Task.Context != f.Task.Context {
			return none, no, errJobFrame
		}
		if j.State == "sent" || j.State == "remote_waiting" || j.State == "remote_queued" || j.State == "remote_running" {
			j.State = map[string]string{jobWaiting: "remote_waiting", jobSubmitted: "remote_queued", jobWorking: "remote_running"}[f.Task.Status.State]
			return none, no, n.spool.save(j)
		}
		return none, no, nil
	case "submit":
		if known {
			if !j.Cross.Inbound {
				return none, no, errJobFrame
			}
			if j.State == "result" {
				return j, no, nil
			}
			if j.State != "receiving" {
				return none, no, nil
			}
			j.Files = nil
			return none, no, n.spool.save(j)
		}
		refuse := func(reason string) (agentJobRecord, machineFrame, error) {
			return none, machineResult(f.ID, f.Task.Context, jobRejected, reason, nil), nil
		}
		target, err := agentNamed(m.s.ConfigSnapshot(), f.Agent)
		if err != nil || target.Private || m.s.ConfigSnapshot().AgentNetwork.IncomingFor(target.StableID()) == config.AgentJobsOff {
			return refuse("That agent is unavailable.")
		}
		hop, err := m.admit(p, f)
		if err != nil {
			return refuse(err.Error())
		}
		chat, err := m.s.registry.CreateOperatorRole("", target.StableID(), "", "b")
		if err != nil {
			return refuse("The receiving chat could not be created.")
		}
		m.s.runner.Gate().SetPermissions(chat, "ask")
		mail := events.AgentMail{JobID: f.ID, Machine: p.peer, From: "Origin", FromID: p.peer, Outside: "another machine", Hop: hop, Limit: m.s.ConfigSnapshot().AgentNetwork.Hops()}
		j = agentJobRecord{To: chat.ID, Target: target.StableID(), State: "receiving", Mail: mail, Text: f.Task.History[0].Parts[0].Text, Cross: &machineRecord{Peer: p.peer, Roster: p.roster, Inbound: true, Frame: f}}
		if err := n.spool.save(j); err != nil {
			return refuse("The receiving machine could not store the job.")
		}
		m.active[p.peer] = f.ID
	case "chunk":
		if !known || j.State != "receiving" {
			return none, no, errJobFrame
		}
		file, complete, err := m.s.acceptJobChunk(p.ctx, j, f)
		if err != nil || !complete {
			return none, no, err
		}
		j.Files = append(j.Files, file)
		if err = n.spool.save(j); err != nil {
			return none, no, err
		}
	case "result":
		if !known || j.Cross.Inbound || f.Task.Context != j.Cross.Frame.Task.Context {
			return none, no, errJobFrame
		}
		if j.State == "answer" {
			return m.answer(j)
		}
		cross := *j.Cross
		cross.Frame, cross.Paths = f, nil
		j.Cross, j.Files, j.State = &cross, nil, "receiving"
		j.Text = f.Task.Status.Message.Parts[0].Text
		j.Mail = events.AgentMail{JobID: f.ID, Reply: true, Machine: p.peer, From: j.Target, FromID: p.peer, Outside: "another machine", Hop: 1, Limit: m.s.ConfigSnapshot().AgentNetwork.Hops()}
		if err := n.spool.save(j); err != nil {
			return none, no, err
		}
	case "ack":
		if !known {
			return none, no, nil
		}
		if !j.Cross.Inbound && j.State == "cancel" {
			j.Outcome = jobCanceled
			return none, no, m.end(j)
		}
		if !j.Cross.Inbound || j.State != "result" {
			return none, no, errJobFrame
		}
		return none, no, m.end(j)
	case "cancel":
		if !known {
			return none, machineFrame{Op: "ack", ID: f.ID}, nil
		}
		if !j.Cross.Inbound {
			return none, no, errJobFrame
		}
		if j.State == "result" {
			return j, no, nil
		}
		if j.State == "receiving" {
			return m.result(j, jobCanceled, "The sender canceled the job.", nil, nil)
		}
		go m.s.scheduler.Stop(j.To, false)
		return none, no, nil
	}
	if len(j.Files) != len(j.Cross.Frame.parts()) {
		return none, no, nil
	}
	return m.dispatch(j)
}

func (m *machineJobs) dispatch(j agentJobRecord) (agentJobRecord, machineFrame, error) {
	if !j.Cross.Inbound {
		return m.answer(j)
	}
	j.State = "queued"
	n := &m.s.agentNet
	if err := n.spool.save(j); err != nil {
		return agentJobRecord{}, machineFrame{}, err
	}
	if err := m.s.submitAgentJob(j); err != nil {
		if errors.Is(err, errAgentRecorded) {
			return m.result(j, jobFailed, agentInterrupted, nil, nil)
		}
		return m.result(j, jobRejected, "The receiving machine could not start the job.", nil, nil)
	}
	return agentJobRecord{}, machineFrame{}, nil
}

func (m *machineJobs) result(j agentJobRecord, state, text string, paths []string, parts []machinePart) (agentJobRecord, machineFrame, error) {
	cross := *j.Cross
	cross.Frame = machineResult(j.Mail.JobID, cross.Frame.Task.Context, state, text, parts)
	cross.Paths = paths
	j.Cross, j.State, j.Outcome, j.Text, j.Files = &cross, "result", state, "", nil
	if err := m.s.agentNet.spool.save(j); err != nil {
		if errors.Is(err, errAgentFull) && text != "The answer did not fit." {
			return m.result(j, jobFailed, "The answer did not fit.", nil, nil)
		}
		return agentJobRecord{}, machineFrame{}, err
	}
	if j.State == "result" && m.active[cross.Peer] == j.Mail.JobID {
		delete(m.active, cross.Peer)
	}
	return j, machineFrame{}, nil
}

func (m *machineJobs) end(j agentJobRecord) error {
	j.State, j.Files, j.Text = "ended", nil, ""
	j.Cross = &machineRecord{Peer: j.Cross.Peer, Roster: j.Cross.Roster, Inbound: j.Cross.Inbound}
	return m.s.agentNet.spool.save(j)
}

func (m *machineJobs) answer(j agentJobRecord) (agentJobRecord, machineFrame, error) {
	var none agentJobRecord
	j.State, j.Outcome = "answer", j.Cross.Frame.Task.Status.State
	if err := m.s.agentNet.spool.save(j); err != nil {
		return none, machineFrame{}, err
	}
	_, err := m.s.scheduler.SubmitAttachments(agent.WithAgentMail(context.Background(), j.Mail), j.To, j.Text, j.Files)
	if err != nil {
		if m.answers[j.To] == nil {
			m.answers[j.To] = map[string]bool{}
		}
		m.answers[j.To][j.Mail.JobID] = true
		return none, machineFrame{}, err
	}
	if err = m.end(j); err != nil {
		return none, machineFrame{}, err
	}
	delete(m.answers[j.To], j.Mail.JobID)
	if len(m.answers[j.To]) == 0 {
		delete(m.answers, j.To)
	}
	return none, machineFrame{Op: "ack", ID: j.Mail.JobID}, nil
}
func (m *machineJobs) retryAnswers(chat string) {
	n := &m.s.agentNet
	n.delivery.Lock()
	for id := range m.answers[chat] {
		j := n.spool.jobs[id]
		_, f, err := m.answer(j)
		p := m.peers[j.Cross.Peer]
		n.delivery.Unlock()
		if err == nil && p != nil {
			if err = p.emit(f); err != nil {
				log.Printf("agent network: step=ack class=%T", err)
			}
		}
		return
	}
	n.delivery.Unlock()
}

func (m *machineJobs) cancel(id string) error {
	n := &m.s.agentNet
	n.delivery.Lock()
	j := n.spool.jobs[id]
	if j.Cross == nil || j.Cross.Inbound || (j.State != "sent" && !strings.HasPrefix(j.State, "remote_")) {
		n.delivery.Unlock()
		return errJobFrame
	}
	c := *j.Cross
	c.Frame.Op = "cancel"
	c.Paths = nil
	j.Cross, j.State = &c, "cancel"
	err := n.spool.save(j)
	p := m.peers[c.Peer]
	n.delivery.Unlock()
	if err != nil {
		return err
	}
	if p == nil {
		return nil
	}
	return p.emit(machineFrame{Op: "cancel", ID: id})
}

func (s *Server) admitMachineJob(ctx context.Context, chat *session.Session, runID string, message events.Message) string {
	m := s.agentNet.remote.Load()
	if m == nil {
		return "The agent network is off."
	}
	n := &s.agentNet
	n.delivery.Lock()
	j := n.spool.jobs[message.AgentMail.JobID]
	if j.Cross == nil || !j.Cross.Inbound || j.To != chat.ID || j.Cross.Peer != message.AgentMail.Machine {
		n.delivery.Unlock()
		return "The sending machine is unavailable."
	}
	v := m.policy(&jobPipe{peer: j.Cross.Peer, roster: j.Cross.Roster})
	n.delivery.Unlock()
	switch v.Mode {
	case config.AgentJobsRun:
		m.status(j, jobWorking)
		return ""
	case config.AgentJobsAsk, config.AgentJobsAskThenRun:
		wait := time.Duration(0)
		if v.Mode == config.AgentJobsAskThenRun {
			wait = agentJobTimer
		}
		n.jobState(j.Mail.JobID, "waiting", false)
		m.status(j, jobWaiting)
		args := map[string]any{"from": j.Mail.From, "to": chat.Snapshot().AgentName, "task": message.Content, "files": len(message.Attachments), "hop": j.Mail.Hop, "limit": j.Mail.Limit, "outside": j.Mail.Outside}
		decision, err := s.runner.Gate().WaitAgentJob(ctx, chat, runID, "agent-job-"+runID, args, wait, agent.StandingGrant{})
		if err != nil || decision != "once" && !(decision == "timeout" && wait > 0) {
			return "The person did not allow this job."
		}
		n.jobState(j.Mail.JobID, "running", false)
		m.status(j, jobWorking)
		return ""
	default:
		return "Jobs from this machine are off."
	}
}

func (m *machineJobs) status(j agentJobRecord, state string) {
	n := &m.s.agentNet
	n.delivery.Lock()
	p := m.peers[j.Cross.Peer]
	n.delivery.Unlock()
	if p == nil {
		return
	}
	t := &machineTask{ID: j.Mail.JobID, Context: j.Cross.Frame.Task.Context, Status: machineStatus{State: state}}
	if err := p.emit(machineFrame{Op: "status", ID: t.ID, Task: t}); err != nil {
		log.Printf("agent network: step=send_state class=%T", err)
	}
}

func (s *Server) finishMachineJob(chat *session.Session, run *agentMailRun, reason, detail, answer string) {
	n := &s.agentNet
	m := n.remote.Load()
	if m == nil {
		return
	}
	state := jobCompleted
	if reason != "done" || answer == "" {
		state, answer = jobFailed, "The job did not finish."
		if reason == "app_ended" || reason == "app_closed" {
			answer = agentInterrupted
		}
		if detail == "The person did not allow this job." {
			state, answer = jobRejected, detail
		}
	}
	n.delivery.Lock()
	j := n.spool.jobs[run.mail.JobID]
	if m.active[run.mail.Machine] == run.mail.JobID {
		delete(m.active, run.mail.Machine)
	}
	if j.Cross == nil || !j.Cross.Inbound || j.State == "ended" || j.State == "result" {
		n.delivery.Unlock()
		return
	}
	p := m.peers[j.Cross.Peer]
	j, _, err := m.result(j, state, run.reportDenials(answer), nil, nil)
	n.delivery.Unlock()
	if err == nil && p != nil {
		err = s.transmitJob(p, j)
	}
	if err != nil {
		log.Printf("agent network: step=send_result class=%T", err)
	}
}
func (m *machineJobs) replyFrom(chat *session.Session, name, text string, files []string) (bool, error) {
	n := &m.s.agentNet
	runID := chat.Snapshot().Run.RunID
	n.mu.Lock()
	run := n.runs[runID]
	if run == nil || run.chat != chat.ID || run.mail.Machine == "" || run.mail.Reply || !strings.EqualFold(name, run.mail.From) {
		n.mu.Unlock()
		return false, nil
	}
	text = run.reportDenials(text)
	n.mu.Unlock()
	paths, parts, err := m.s.jobSources(chat, files)
	if err != nil {
		return false, err
	}
	n.delivery.Lock()
	j := n.spool.jobs[run.mail.JobID]
	if j.Cross == nil || j.State != "running" || j.Cross.Peer != run.mail.Machine {
		n.delivery.Unlock()
		return false, errJobFrame
	}
	p := m.peers[j.Cross.Peer]
	j, _, err = m.result(j, jobCompleted, text, paths, parts)
	if err == nil {
		m.active[j.Cross.Peer] = j.Mail.JobID
	}
	n.delivery.Unlock()
	if err != nil {
		return false, err
	}
	if err = m.s.transmitJob(p, j); err != nil {
		log.Printf("agent network: step=return_files class=%T", err)
	}
	return true, nil
}
