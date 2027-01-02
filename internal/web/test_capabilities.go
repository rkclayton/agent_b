package web

import (
	"context"
	"log"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/probe"
)

// capabilityTimeout bounds the whole capability walk of one Test press: the checks
// run one request at a time, and no check may hold the button longer than this.
const capabilityTimeout = 90 * time.Second

// testCapabilities is what Test does after its "Reply OK." reply (rel-1.73.89 item
// 3b): the capability checks that used to run only from Eval, now run here, one
// request at a time, and their findings are saved for that model. It never runs the
// over-window request and never the runs-at-once measuring — those belong to the
// local model score alone.
//
// While a chat is answering on this same server (operator 2026-12-31 22:20: "when i
// run test detect recommended ect on a model does that interfere wtih running jobs")
// Test sends nothing more: the reply above was its one request, and the line it
// returns says they were not checked. A check that reached no conclusion changes no
// saved value (probe.Classify says which). The short line is what the model can do.
func (s *Server) testCapabilities(ctx context.Context, id string, connection config.Connection) string {
	if s.registry != nil && s.registry.RunLiveOn(id) {
		return "Not checked for tools and pictures while a chat is running"
	}
	check, stop := context.WithTimeout(ctx, capabilityTimeout)
	defer stop()
	caps, findings, err := probe.Probe(check, &connection)
	if err != nil {
		// Nothing answered about the model: the saved capabilities stay as they
		// are, and Test still passed — its reply above was the answer.
		return "Not checked: the server did not answer"
	}
	caps.Findings = findings
	s.mu.Lock()
	for i := range s.cfg.Connections {
		if s.cfg.Connections[i].ID == id {
			s.cfg.Connections[i].Capabilities = caps
			_ = s.saveMachineConfig(*s.cfg)
			break
		}
	}
	masked := s.cfg.Masked()
	s.mu.Unlock()
	line := probe.Words(caps)
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	log.Printf("connection Test capabilities: %s words=%q", id, line)
	return line
}