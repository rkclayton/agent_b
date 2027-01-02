package web

import (
	"context"
	"encoding/hex"
	"errors"
	"log"
	"time"

	"harness/internal/broker"
)

const (
	windowLease = 1
	jobLease    = 2
)

// Installed only when the profile opts in. Never register remote traffic
// from the local agent switch alone.
func (s *Server) startMachineJobs(member func(string, string) bool) *machineJobs {
	n := &s.agentNet
	n.delivery.Lock()
	defer n.delivery.Unlock()
	if prior := n.remote.Load(); prior != nil {
		return prior
	}
	m := &machineJobs{s: s, member: member, peers: map[string]*jobPipe{}, active: map[string]string{}, answers: map[string]map[string]bool{}}
	for _, j := range n.spool.ordered() {
		if j.Cross == nil {
			continue
		}
		if j.Cross.Inbound {
			switch j.State {
			case "waiting", "running":
				if _, _, err := m.result(j, jobFailed, agentInterrupted, nil, nil); err != nil {
					log.Printf("agent network: step=restore_result class=%T", err)
				}
			case "queued", "receiving":
				m.active[j.Cross.Peer] = j.Mail.JobID
			}
		} else if j.State == "answer" {
			if m.answers[j.To] == nil {
				m.answers[j.To] = map[string]bool{}
			}
			m.answers[j.To][j.Mail.JobID] = true
		}
	}
	n.remote.Store(m)
	return m
}

func (l *desktopLease) attachJob(route func() string) {
	m := l.server.agentNet.remote.Load()
	if m == nil || l.job.Load() != nil || !l.synced.Load() {
		return
	}
	c := l.client
	c.account.Lock()
	peer, roster := l.link.Opener, l.link.Roster
	if peer == hex.EncodeToString(c.identity.KeyID()) {
		peer = l.link.Host
	}
	c.account.Unlock()
	p := &jobPipe{peer: peer, roster: roster, ctx: l.ctx, route: route, send: l.send}
	p.verified = func() bool {
		if !l.synced.Load() || l.purpose.Load() != jobLease || l.job.Load() != p || !l.allowed() || l.server.agentNet.remote.Load() != m {
			return false
		}
		c.account.Lock()
		defer c.account.Unlock()
		ticket, _, err := c.verifyLinkLocked(l.ticket)
		return err == nil && ticket.Roster == roster && (ticket.Host == peer || ticket.Opener == peer)
	}
	if l.job.CompareAndSwap(nil, p) {
		go func() {
			m.connected(p)
			tick := time.NewTicker(30 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-p.ctx.Done():
					return
				case <-tick.C:
					if !p.allowed() {
						return
					}
					m.publishCard(p)
				}
			}
		}()
	}
}

func (l *desktopLease) handleJob(f desktopFrame) {
	m := l.server.agentNet.remote.Load()
	p := l.job.Load()
	if m == nil || p == nil {
		return
	}
	if err := m.receive(p, f); err != nil {
		log.Printf("agent network: step=frame class=%T", err)
	}
}

func (m *machineJobs) connected(p *jobPipe) {
	if !p.allowed() {
		return
	}
	n := &m.s.agentNet
	n.delivery.Lock()
	m.peers[p.peer] = p
	jobs := n.spool.ordered()
	n.delivery.Unlock()
	m.publishCard(p)
	for _, rec := range jobs {
		if rec.Cross == nil || rec.Cross.Peer != p.peer || rec.Cross.Roster != p.roster {
			continue
		}
		if !p.allowed() {
			return
		}
		if err := m.resume(p, rec.Mail.JobID); err != nil {
			log.Printf("agent network: step=resume class=%T", err)
		}
	}
}

func (m *machineJobs) resume(p *jobPipe, id string) error {
	n := &m.s.agentNet
	n.delivery.Lock()
	j := n.spool.jobs[id]
	var err error
	var reply machineFrame
	switch j.State {
	case "sent", "result", "remote_waiting", "remote_running", "remote_queued":
	case "cancel":
		reply = machineFrame{Op: "cancel", ID: id}
	case "queued", "receiving", "answer":
		if len(j.Files) != len(j.Cross.Frame.parts()) {
			n.delivery.Unlock()
			return nil
		}
		j, reply, err = m.dispatch(j)
	default:
		n.delivery.Unlock()
		return nil
	}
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

func (c *BrokerClient) revokeMachineJobsLocked() {
	c.mu.Lock()
	s := c.server
	c.mu.Unlock()
	if s == nil {
		return
	}
	m := s.agentNet.remote.Load()
	if m == nil {
		return
	}
	roster := c.account.desktop.roster
	own := hex.EncodeToString(c.identity.KeyID())
	members := roster.Members()
	if _, ok := members[own]; !ok || c.account.desktop.forked {
		members = nil
	}
	go m.revoke(roster.ID(), members)
}
func (m *machineJobs) revoke(roster string, members map[string]broker.DesktopMember) {
	n := &m.s.agentNet
	n.delivery.Lock()
	m.forgetCards(roster, members)
	var stop []string
	for peer, p := range m.peers {
		if _, ok := members[peer]; !ok || p.roster != roster {
			delete(m.peers, peer)
		}
	}
	for _, j := range n.spool.ordered() {
		if j.Cross == nil {
			continue
		}
		if _, ok := members[j.Cross.Peer]; ok && j.Cross.Roster == roster {
			continue
		}
		if j.Cross.Inbound && (j.State == "running" || j.State == "waiting" || j.State == "queued") {
			stop = append(stop, j.To)
		}
		if !j.Cross.Inbound {
			m.s.agentNetworkLine(j.To, "The job did not finish. The machine left this network.")
		}
		j.Outcome = "removed"
		delete(m.active, j.Cross.Peer)
		if err := m.end(j); err != nil {
			log.Printf("agent network: step=remove_job class=%T", err)
		}
	}
	n.delivery.Unlock()
	for _, id := range stop {
		m.s.scheduler.Stop(id, false)
	}
}

func (s *Server) connectMachineJobs(ctx context.Context, c *BrokerClient, id string) error {
	c.account.Lock()
	if d := c.account.links.jobs[id]; d != nil && d.ctx.Err() == nil {
		c.account.Unlock()
		return nil
	}
	d, err := s.openMachineLinkLocked(ctx, c, id, true)
	c.account.Unlock()
	if err != nil {
		return err
	}
	if err = d.connect(ctx); err != nil {
		if d.older.Load() || errors.Is(err, errJobVersion) {
			return errors.New("Update agent_b on " + d.Name)
		}
		return err
	}
	return nil
}
func (c *BrokerClient) jobMember(roster, peer string) bool {
	c.account.Lock()
	defer c.account.Unlock()
	a := &c.account
	own := hex.EncodeToString(c.identity.KeyID())
	if a.desktop.forked || a.session.Token == "" || !c.paidPlan() || own == peer || a.desktop.roster.ID() != roster {
		return false
	}
	members := a.desktop.roster.Members()
	_, self := members[own]
	other, ok := members[peer]
	return self && ok && !other.Phone()
}
