package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/broker"
	"harness/internal/session"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type cardView struct {
	Card         machineCard `json:"card"`
	Seen         time.Time   `json:"seen"`
	Online       bool        `json:"online"`
	peer, roster string
}
type machineDirectory struct {
	sync.RWMutex
	self, roster string
	names        map[string]string
	seen         map[string]cardView
	hardware     cardFacts
}

func (m *machineJobs) cardPath(roster, peer string) string {
	return filepath.Join(m.s.agentNetworkDir(), "cards", roster+"-"+peer+".json")
}
func (m *machineJobs) forgetCards(roster string, members map[string]broker.DesktopMember) {
	d := &m.directory
	d.Lock()
	defer d.Unlock()
	for id, name := range d.names {
		if member, ok := members[id]; !ok || member.Phone() || member.Name != name || d.roster != roster {
			delete(d.names, id)
			delete(d.seen, id)
			if err := os.Remove(m.cardPath(d.roster, id)); err != nil && !os.IsNotExist(err) {
				log.Printf("agent network: step=forget_card class=%T", err)
			}
		}
	}
}

// Called with an authenticated roster snapshot, outside the account lock.
func (m *machineJobs) syncCards(ctx context.Context, roster, self string, members map[string]broker.DesktopMember) {
	m.forgetCards(roster, members)
	if !validJobRoster(roster) || members[self].Name == "" {
		return
	}
	base := cardHardware(ctx)
	d := &m.directory
	d.Lock()
	defer d.Unlock()
	d.roster, d.self, d.hardware = roster, members[self].Name, base
	if d.names == nil {
		d.names = map[string]string{}
		d.seen = map[string]cardView{}
	}
	for id, member := range members {
		if id == self || member.Phone() || !validDesktopKeyID(id) {
			continue
		}
		d.names[id] = member.Name
		if _, ok := d.seen[id]; ok {
			continue
		}
		raw, err := os.ReadFile(m.cardPath(roster, id))
		if os.IsNotExist(err) {
			continue
		}
		var v cardView
		if err == nil {
			err = json.Unmarshal(raw, &v)
		}
		if err != nil || !v.Card.valid() || v.Card.Name != member.Name {
			log.Printf("agent network: step=load_card class=%T", err)
			continue
		}
		v.peer, v.roster, v.Online = id, roster, false
		d.seen[id] = v
	}
}
func (m *machineJobs) rememberCard(p *jobPipe, c machineCard) error {
	d := &m.directory
	d.Lock()
	defer d.Unlock()
	if d.roster != p.roster || d.names[p.peer] != c.Name {
		return errJobFrame
	}
	v := cardView{Card: c, Seen: time.Now().UTC(), peer: p.peer, roster: p.roster}
	d.seen[p.peer] = v
	path := m.cardPath(p.roster, p.peer)
	raw, err := json.Marshal(v)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0700)
	}
	if err == nil {
		err = os.WriteFile(path+".tmp", raw, 0600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		log.Printf("agent network: step=save_card class=%T", err)
	}
	return err
}
func (m *machineJobs) publishCard(p *jobPipe) {
	d := &m.directory
	d.RLock()
	self, base, ok := d.self, d.hardware, d.names[p.peer] != "" && d.roster == p.roster
	d.RUnlock()
	if !ok || !p.allowed() || !m.s.machineJobsOn() {
		return
	}
	c := m.s.makeCard(self, base, m.policy(p).Mode)
	raw, err := json.Marshal(c)
	if err == nil {
		p.cardMu.Lock()
		defer p.cardMu.Unlock()
		if string(raw) == p.lastCard {
			return
		}
		err = p.emit(machineFrame{Op: "card", ID: agentJobID(), Card: &c})
		if err == nil {
			p.lastCard = string(raw)
		}
	}
	if err != nil {
		log.Printf("agent network: step=publish_card class=%T", err)
	}
}
func (m *machineJobs) refreshCards() {
	n := &m.s.agentNet
	n.delivery.Lock()
	var pipes []*jobPipe
	for _, p := range m.peers {
		pipes = append(pipes, p)
	}
	n.delivery.Unlock()
	for _, p := range pipes {
		m.publishCard(p)
	}
}
func (s *Server) cardViews() []cardView {
	m := s.agentNet.remote.Load()
	if m == nil {
		return nil
	}
	d := &m.directory
	d.RLock()
	views := []cardView{}
	for _, v := range d.seen {
		views = append(views, v)
	}
	d.RUnlock()
	s.agentNet.delivery.Lock()
	for i, v := range views {
		p := m.peers[v.peer]
		views[i].Online = p != nil && p.roster == v.roster && p.ctx.Err() == nil
	}
	s.agentNet.delivery.Unlock()
	slices.SortFunc(views, func(a, b cardView) int { return strings.Compare(a.Card.Name, b.Card.Name) })
	return views
}
func (s *Server) jobMachines() []string {
	m := s.agentNet.remote.Load()
	if m == nil {
		return nil
	}
	d := &m.directory
	d.RLock()
	defer d.RUnlock()
	var names []string
	for _, v := range d.seen {
		if v.Card.Facts.Takes {
			names = append(names, v.Card.Name)
		}
	}
	slices.Sort(names)
	return names
}
func (s *Server) jobCards() (string, error) {
	data, err := json.Marshal(s.cardViews())
	return string(data), err
}
func (m *machineJobs) routeCard(chat *session.Session, name, text string, files []string) (string, bool, error) {
	var match *cardView
	var target string
	for _, v := range m.s.cardViews() {
		machine := v.Card.Name
		exact := strings.EqualFold(name, machine)
		if !exact && (len(name) <= len(machine)+4 || !strings.EqualFold(name[len(name)-len(machine)-4:], " on "+machine)) {
			continue
		}
		if match != nil {
			return "", true, fmt.Errorf("more than one machine matches %q", name)
		}
		match = &v
		target = v.Card.Facts.Default
		if !exact {
			target = strings.TrimSpace(name[:len(name)-len(machine)-4])
		}
	}
	if match == nil {
		return "", false, nil
	}
	if !match.Card.Facts.Takes {
		return "", true, errors.New("that machine is not taking jobs")
	}
	if target == "" {
		return "", true, errors.New("name an agent on that machine")
	}
	id, err := m.send(chat, match.roster, match.peer, target, text, files)
	if id != "" && errors.Is(err, errMachineOff) {
		return "Queued for " + name + ". Waiting for the other machine.", true, nil
	}
	if err != nil {
		return "", true, err
	}
	return "Sent to " + name + ".", true, nil
}
