package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/events"
)

func testJobMember(string, string) bool { return true }
func machineState(s *Server, id string) string {
	s.agentNet.delivery.Lock()
	defer s.agentNet.delivery.Unlock()
	return s.agentNet.spool.jobs[id].State
}

func TestMachineJobsSealed(t *testing.T) {
	testSignedDesktopLink(t, func(ctx context.Context, local, host *Server, pc, rack *BrokerClient, relay *desktopRelay, a, b broker.DesktopMember) {
		local.cfg.AgentNetwork.Enabled, host.cfg.AgentNetwork.Enabled = true, true
		local.cfg.AgentNetwork.DesktopEnabled, host.cfg.AgentNetwork.DesktopEnabled = false, false
		if local.machineLinksOn() || host.machineLinksOn() {
			t.Fatal("local network alone opened remote jobs")
		}
		sender := local.startMachineJobs(pc.jobMember)
		receiver := host.startMachineJobs(rack.jobMember)
		roster := pc.account.desktop.roster.ID()
		for _, bad := range [][2]string{{strings.Repeat("c", 64), b.Install.KeyID}, {roster, agentJobID()}} {
			if _, err := sender.send(chatOf(local, "alpha"), bad[0], bad[1], "Beta", "hello", []string{"missing.txt"}); !errors.Is(err, broker.ErrDesktopTicket) {
				t.Fatal("read before membership", err)
			}
		}
		if err := receiver.setMode(roster, a.Install.KeyID, config.AgentJobsAsk); err != nil {
			t.Fatal(err)
		}
		var frames atomic.Int32
		var leaked atomic.Bool
		relay.capture = func(raw []byte) {
			frames.Add(1)
			for _, bad := range []string{"secret job content", "secret-report.txt", "Beta", jobProtocol, "The summary is done."} {
				if bytes.Contains(raw, []byte(bad)) {
					leaked.Store(true)
				}
			}
		}
		rack.account.Lock()
		rack.refreshDesktopLinksLocked(ctx)
		rack.account.Unlock()
		if err := local.connectMachineJobs(ctx, pc, b.Install.KeyID); err != nil {
			t.Fatal(err)
		}
		d := pc.account.links.jobs[b.Install.KeyID]
		if pc.account.links.window != nil || d == nil {
			t.Fatal("job took the window")
		}
		for _, path := range []string{"/api/approve", "/api/config", "/api/message"} {
			rec := httptest.NewRecorder()
			d.forward(rec, httptest.NewRequest("POST", path, nil), path)
			if rec.Code != 403 {
				t.Fatal(path, rec.Code)
			}
			if d.send(ctx, desktopFrame{Kind: "desktop.request", Target: path, Method: "POST"}) == nil {
				t.Fatal("sent", path)
			}
		}
		shown := cards(host)
		origin := chatOf(local, "alpha")
		eventually(t, "verified job link", func() bool {
			local.agentNet.delivery.Lock()
			defer local.agentNet.delivery.Unlock()
			return sender.peers[b.Install.KeyID] != nil
		})
		id, err := sender.send(origin, roster, b.Install.KeyID, "Beta", "secret job content secret-report.txt", nil)
		if err != nil {
			t.Fatal(err)
		}
		card := nextCard(t, shown)
		remote := chatOf(host, "beta")
		if remote == nil || remote.Permissions() != "ask" || !remote.ExternalContentSeen() || card["runs_at"] != nil {
			t.Fatal("wrong authority", card)
		}
		if err := host.runner.Gate().Decide(remote.ID, card["call_id"].(string), "once"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "one receipt", func() bool {
			return len(mailIn(origin)) == 1 && machineState(host, id) == "ended" && machineState(local, id) == "ended" && !origin.IsRunning()
		})
		if leaked.Load() || frames.Load() < 4 {
			t.Fatal("relay leakage", frames.Load())
		}
		t.Log("sealed relay frames", frames.Load())
	})
}

func TestMachineJobContract(t *testing.T) {
	data, err := os.ReadFile("../../docs/agent-jobs-v1.md")
	if err != nil {
		t.Fatal(err)
	}
	_, vectors, _ := strings.Cut(string(data), "json\n")
	var f machineFrame
	for i, line := range strings.Split(vectors, "\n") {
		if i == 0 || !strings.HasPrefix(line, "{") {
			continue
		}
		f = machineFrame{}
		if json.Unmarshal([]byte(line), &f) != nil || !f.valid() {
			t.Fatal(i, line)
		}
	}
	p := &jobPipe{ctx: t.Context(), verified: func() bool { return true }, route: func() string { return broker.RouteRelay }, send: func(desktopFrame) error { t.Fatal("sent file on relay"); return nil }}
	for _, field := range []string{`"permission":"skip"`, `"approval":true`, `"hop":0`, `"trusted_folder":"all"`, `"tools":["shell"]`} {
		raw := fmt.Sprintf(`{"op":"ack","id":"%s",%s}`, agentJobID(), field)
		if _, err := p.decode(desktopFrame{Kind: jobProtocol, Data: []byte(raw)}); err == nil {
			t.Fatal(field)
		}
	}
	if err := p.emit(machineFrame{ID: agentJobID(), Op: "chunk", End: true}); !errors.Is(err, broker.ErrDirectRouteRequired) {
		t.Fatal(err)
	}
	p.verified = func() bool { return false }
	if _, err := p.decode(desktopFrame{Kind: jobProtocol, Data: []byte("not JSON")}); !errors.Is(err, broker.ErrDesktopTicket) {
		t.Fatal(err)
	}
}

func TestMachineJobLimits(t *testing.T) {
	s, _, _ := twoAgents(t)
	m := s.startMachineJobs(testJobMember)
	p := &jobPipe{peer: agentJobID(), roster: strings.Repeat("a", 64)}
	f := machineFrame{ID: agentJobID(), Task: &machineTask{Context: agentJobID()}}
	if _, err := m.admit(p, f); err == nil {
		t.Fatal("default on")
	}
	if err := m.setMode(p.roster, p.peer, config.AgentJobsRun); err != nil {
		t.Fatal(err)
	}
	m.active[p.peer] = "busy"
	if _, err := m.admit(p, f); err == nil {
		t.Fatal("busy accepted")
	}
	delete(m.active, p.peer)
	accepted := 0
	for range 50 {
		f.ID, f.Task.Context = agentJobID(), agentJobID()
		if _, err := m.admit(p, f); err == nil {
			accepted++
		}
	}
	if accepted != 20 {
		t.Fatal(accepted)
	}
	if _, err := m.admit(p, f); err == nil {
		t.Fatal("forgot count")
	}
}

func TestMachineJobDirectFile(t *testing.T) {
	a, origin, _ := twoAgents(t)
	b, _, _ := twoAgents(t)
	m, n := a.startMachineJobs(testJobMember), b.startMachineJobs(testJobMember)
	roster := strings.Repeat("b", 64)
	pa, pb := &jobPipe{peer: agentJobID(), roster: roster}, &jobPipe{peer: agentJobID(), roster: roster}
	for _, p := range []*jobPipe{pa, pb} {
		p.ctx = t.Context()
		p.route = func() string { return broker.RouteDirect }
		p.verified = func() bool { return true }
	}
	pa.send = func(f desktopFrame) error { return n.receive(pb, f) }
	pb.send = func(f desktopFrame) error { return m.receive(pa, f) }
	m.connected(pa)
	n.connected(pb)
	if err := n.setMode(roster, pb.peer, config.AgentJobsRun); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(origin.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin.Workspace, "report.txt"), bytes.Repeat([]byte("a"), 540000), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := m.send(origin, roster, pa.peer, "Beta", "read this", []string{"report.txt"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "answer", func() bool {
		return machineState(b, id) == "ended" && machineState(a, id) == "ended" && !origin.IsRunning()
	})
	remote := chatOf(b, "beta")
	info, err := os.Stat(filepath.Join(remote.Workspace, "received", id, "report.txt"))
	if err != nil || info.Size() != 540000 || info.Mode().Perm()&0222 != 0 {
		t.Fatal(info, err)
	}
	if len(mailIn(remote)) != 1 || len(mailIn(origin)) != 1 {
		t.Fatal("duplicate")
	}
}
func TestMachineJobRestarts(t *testing.T) {
	for _, at := range []string{"waiting", "running", "result"} {
		for _, restart := range []string{"link", "sender", "receiver"} {
			t.Run(at+"/"+restart, func(t *testing.T) {
				a, origin, _ := twoAgents(t)
				b, _, _ := twoAgents(t)
				m, n := a.startMachineJobs(testJobMember), b.startMachineJobs(testJobMember)
				roster := strings.Repeat("b", 64)
				pa, pb := &jobPipe{peer: agentJobID(), roster: roster}, &jobPipe{peer: agentJobID(), roster: roster}
				for _, p := range []*jobPipe{pa, pb} {
					p.ctx = t.Context()
					p.route = func() string { return broker.RouteRelay }
					p.verified = func() bool { return true }
				}
				id, err := m.send(origin, roster, pa.peer, "Beta", "compute", nil)
				if id == "" || !errors.Is(err, errMachineOff) {
					t.Fatal(id, err)
				}
				sent := a.agentNet.spool.jobs[id]
				target, err := b.registry.Create("Job", "beta", "")
				if err != nil {
					t.Fatal(err)
				}
				mail := events.AgentMail{JobID: id, From: "Origin", Machine: pb.peer, Outside: "another machine", Hop: 1, Limit: 4}
				b.runner.AppendUser(target, events.Message{ID: "inbound", Role: "user", Content: "compute", RequestID: "agent-" + id, AgentMail: &mail})
				j := agentJobRecord{Mail: mail, To: target.ID, State: at, Cross: &machineRecord{Peer: pb.peer, Roster: roster, Inbound: true, Frame: sent.Cross.Frame}}
				if at == "result" {
					j.Cross.Frame = machineResult(id, sent.Cross.Frame.Task.Context, jobCompleted, "done", nil)
				}
				if err := b.agentNet.spool.save(j); err != nil {
					t.Fatal(err)
				}
				reset := func(s *Server) *machineJobs {
					s.agentNet.remote.Store(nil)
					s.startAgentNetwork()
					return s.startMachineJobs(testJobMember)
				}
				if restart == "sender" {
					m = reset(a)
				}
				if restart == "receiver" {
					n = reset(b)
				}
				pa.send = func(f desktopFrame) error { return n.receive(pb, f) }
				pb.send = func(f desktopFrame) error { return m.receive(pa, f) }
				m.connected(pa)
				n.connected(pb)
				if restart != "receiver" && at != "result" {
					b.finishMachineJob(target, &agentMailRun{mail: mail}, "done", "", "done")
				}
				eventually(t, "both receipts", func() bool {
					return machineState(b, id) == "ended" && machineState(a, id) == "ended" && !origin.IsRunning()
				})
				if err := a.transmitJob(pa, sent); err != nil {
					t.Fatal(err)
				}
				if len(mailIn(target)) != 1 || len(mailIn(origin)) != 1 {
					t.Fatal("duplicate")
				}
				for _, msg := range origin.MessagesCopy() {
					if msg.AgentMail != nil && (msg.Content == agentInterrupted) != (restart == "receiver" && at != "result") {
						t.Fatal("wrong recovery", msg.Content)
					}
				}
			})
		}
	}
}

func TestMachineJobRevoked(t *testing.T) {
	a, origin, _ := twoAgents(t)
	b, _, _ := twoAgents(t)
	m, n := a.startMachineJobs(testJobMember), b.startMachineJobs(testJobMember)
	roster := strings.Repeat("b", 64)
	pa, pb := &jobPipe{peer: agentJobID(), roster: roster}, &jobPipe{peer: agentJobID(), roster: roster}
	for _, p := range []*jobPipe{pa, pb} {
		p.ctx = t.Context()
		p.route = func() string { return broker.RouteRelay }
		p.verified = func() bool { return true }
	}
	pa.send = func(f desktopFrame) error { return n.receive(pb, f) }
	pb.send = func(f desktopFrame) error { return m.receive(pa, f) }
	m.connected(pa)
	n.connected(pb)
	if err := n.setMode(roster, pb.peer, config.AgentJobsAsk); err != nil {
		t.Fatal(err)
	}
	shown := cards(b)
	id, err := m.send(origin, roster, pa.peer, "Beta", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	nextCard(t, shown)
	if machineState(a, id) != "remote_waiting" {
		t.Fatal("missing sender state")
	}
	n.revoke(roster, nil)
	eventually(t, "revoked", func() bool { return !chatOf(b, "beta").IsRunning() && machineState(b, id) == "ended" })
	if len(mailIn(origin)) > 0 {
		t.Fatal("sent to revoked peer")
	}
}
