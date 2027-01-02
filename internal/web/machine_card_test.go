package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/tools"
	"math"
	"strings"
	"testing"
	"time"
)

// A machine with no graphics card names none on its card and carries no video
// memory; a machine whose graphics are unknown names nothing at all.
func TestMachineCardWithoutAGraphicsCardNamesNone(t *testing.T) {
	s, _, _ := twoAgents(t)
	c := s.makeCard("Headless", cardFacts{System: "ubuntu 24.04", Graphics: "none"}, config.AgentJobsRun)
	raw, err := json.Marshal(c)
	if err != nil || !c.valid() {
		t.Fatal(err)
	}
	if c.Facts.Graphics != "none" || c.Facts.VRAM != 0 || bytes.Contains(raw, []byte("graphicsBytes")) || !bytes.Contains(raw, []byte(`"graphics":"none"`)) {
		t.Fatal(string(raw))
	}
	empty := s.makeCard("Unknown", cardFacts{System: "linux"}, config.AgentJobsRun)
	raw, err = json.Marshal(empty)
	if err != nil || !empty.valid() || bytes.Contains(raw, []byte("graphics")) || bytes.Contains(raw, []byte("processor")) {
		t.Fatal(string(raw), err)
	}
}

func TestMachineCardPrivacy(t *testing.T) {
	s, _, _ := twoAgents(t)
	cfg := s.cfg
	cfg.Connections[0].Label = "SECRET user"
	cfg.Connections[0].APIKey = "SECRET key"
	cfg.Connections[0].BaseURL = "http://SECRET.invalid"
	cfg.Agents[0].Prompt = "SECRET chat"
	cfg.Agents[0].Model = "C:/SECRET/private.gguf"
	cfg.Agents[1].Private = true
	cfg.AgentNetwork.GoodFor = "Picture work"
	c := s.makeCard("Studio-PC", cardHardware(t.Context()), config.AgentJobsAsk)
	raw, _ := json.Marshal(c)
	if !c.valid() || bytes.Contains(raw, []byte("SECRET")) || bytes.Contains(raw, []byte("Beta")) || bytes.Contains(raw, []byte("gguf")) || !c.Facts.Takes || c.Facts.Default != "Alpha" {
		t.Fatal("unexpected card")
	}
	t.Log(string(raw))
	cfg.AgentNetwork.GoodFor = "C:/SECRET/private.gguf"
	if s.makeCard("Studio-PC", cardFacts{}, config.AgentJobsOff).Description != "" {
		t.Fatal("shared a path")
	}
}
func TestMachineCardRouting(t *testing.T) {
	s, chat, _ := twoAgents(t)
	tool := s.AgentNetworkTool()
	schema := func() string { raw, _ := json.Marshal(tools.New(tool).Schemas(nil)); return string(raw) }
	before := schema()
	bare := tools.TalkToAgent{On: s.AgentNetworkOn}
	raw, _ := json.Marshal(tools.New(bare).Schemas(nil))
	if before != string(raw) || strings.Contains(before, "Beta") {
		t.Fatal(before)
	}
	m := s.startMachineJobs(testJobMember)
	roster, id, other := strings.Repeat("a", 64), agentJobID(), agentJobID()
	members := map[string]broker.DesktopMember{id: {Name: "Local"}, other: {Name: "Studio"}}
	m.syncCards(t.Context(), roster, id, members)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var sent machineFrame
	p := &jobPipe{peer: other, roster: roster, ctx: ctx, verified: func() bool { return true }, send: func(f desktopFrame) error { return json.Unmarshal(f.Data, &sent) }}
	m.connected(p)
	if sent.Card == nil || sent.Card.Facts.Takes {
		t.Fatal("default policy")
	}
	if err := m.setMode(roster, other, config.AgentJobsAsk); err != nil {
		t.Fatal(err)
	}
	m.refreshCards()
	if !sent.Card.Facts.Takes {
		t.Fatal("policy did not refresh")
	}
	c := s.makeCard("Studio", cardFacts{Graphics: "GPU"}, config.AgentJobsRun)
	frame := func() error {
		data, _ := json.Marshal(machineFrame{ID: agentJobID(), Op: "card", Card: &c})
		return m.receive(p, desktopFrame{Kind: jobProtocol, Data: data})
	}
	c.Name = "Impostor"
	if frame() == nil {
		t.Fatal("spoof")
	}
	c.Name = "Studio"
	if err := frame(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schema(), "Studio") || strings.Contains(schema(), "GPU") {
		t.Fatal(schema())
	}
	out, err := tool.Call(ctx, chat, map[string]any{"cards": true})
	if err != nil || !strings.Contains(out, "GPU") {
		t.Fatal(err)
	}
	for dest, want := range map[string]string{"Beta on Studio": "Beta", "Studio": "Alpha"} {
		if _, err := tool.Call(ctx, chat, map[string]any{"agent": dest, "message": "render"}); err != nil || sent.Agent != want {
			t.Fatal(err, sent.Agent)
		}
	}
	cancel()
	m.directory.seen = nil
	m.directory.names = nil
	m.syncCards(t.Context(), roster, id, members)
	if views := s.cardViews(); len(views) != 1 || views[0].Online || views[0].Seen.IsZero() {
		t.Fatal(views)
	}
	delete(members, other)
	m.forgetCards(roster, members)
	if schema() != before {
		t.Fatal("stale capabilities")
	}
	s.cfg.AgentNetwork.OfferLocal = map[string]bool{s.cfg.Agents[1].StableID(): true}
	if !strings.Contains(schema(), "Beta") || strings.Contains(schema(), "Alpha") {
		t.Fatal(schema())
	}
}

func TestMachineCardPromptSizes(t *testing.T) {
	s, _, _ := twoAgents(t)
	m := s.startMachineJobs(testJobMember)
	d := &m.directory
	d.seen = map[string]cardView{}
	registry := tools.New(s.AgentNetworkTool())
	for i, name := range []string{"", "Studio", "Office", "Desk", "Lab", "Workshop"} {
		if name != "" {
			d.seen[name] = cardView{Card: s.makeCard(name, cardFacts{Graphics: "private-detail"}, config.AgentJobsRun)}
		}
		raw, err := json.Marshal(registry.Schemas(nil))
		if err != nil || bytes.Contains(raw, []byte("private-detail")) || len(s.jobMachines()) != i {
			t.Fatal(i)
		}
		if i == 0 || i == 1 || i == 5 {
			t.Log("machines", i, "schema bytes", len(raw), "estimated tokens", math.Ceil(float64(len([]rune(string(raw))))/3.6))
		}
	}
}

func TestMachineCardFullRoster(t *testing.T) {
	s, chat, _ := twoAgents(t)
	m := s.startMachineJobs(testJobMember)
	roster, id := strings.Repeat("c", 64), agentJobID()
	members := map[string]broker.DesktopMember{id: {Name: "Here"}}
	peers := map[string]*jobPipe{}
	sent := ""
	for i := 0; i < 15; i++ {
		name := fmt.Sprintf("Studio-%02d", i)
		peer := agentJobID()
		members[peer] = broker.DesktopMember{Name: name}
		peers[peer] = &jobPipe{roster: roster, peer: peer, ctx: t.Context(), verified: func() bool { return true }, send: func(f desktopFrame) error { sent = name; return nil }}
	}
	m.syncCards(t.Context(), roster, id, members)
	for peer, p := range peers {
		base := cardFacts{System: "linux"}
		if members[peer].Name == "Studio-09" {
			base.Graphics = "GPU"
		}
		c := s.makeCard(members[peer].Name, base, config.AgentJobsRun)
		for len(c.Skills) < 64 {
			n := fmt.Sprint(len(c.Skills) + 1)
			c.Skills = append(c.Skills, cardSkill{n, strings.Repeat("a", 122) + n, "Receive a job", []string{"job"}})
		}
		if !c.valid() {
			t.Fatal("card at limit")
		}
		m.peers[peer] = p
		if err := m.rememberCard(p, c); err != nil {
			t.Fatal(err)
		}
	}
	tool := s.AgentNetworkTool()
	for i := 0; i < 3; i++ {
		start := time.Now()
		out, err := tool.Call(t.Context(), chat, map[string]any{"cards": true})
		if i == 0 {
			t.Log("15 cards, 64 agents each", len(out), "bytes", time.Since(start))
		}
		var cards []cardView
		if err != nil || json.Unmarshal([]byte(out), &cards) != nil || len(cards) != 15 {
			t.Fatal("discovery", err)
		}
		sent = ""
		for _, v := range cards {
			if v.Card.Facts.Graphics != "" {
				if _, err := tool.Call(t.Context(), chat, map[string]any{"agent": v.Card.Name, "message": "render scene"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if sent != "Studio-09" {
			t.Fatal("wrong machine")
		}
	}
}
