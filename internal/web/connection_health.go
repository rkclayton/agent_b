package web

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
)

// ONE TRUE STATE per connection, and the only source of every lamp
// and word — the Settings header, its form, the chat header and the chat's
// connection picker. Every lamp used to be derived from whether a Test EVER
// passed, so a server that was off read "ready" and one that was fine read amber.
//
// A check lists models and reads the window; it never sends a completion and never
// loads a model (the acme rule). It runs at start, on Save, every minute while
// the app is open, and a real request's outcome sets it too.
type connectionHealth struct {
	Lamp          string `json:"lamp"` // ready, amber, alarm, or "" while checking
	Word          string `json:"word"`
	Window        int    `json:"window,omitempty"`
	SlotsChecked  bool   `json:"slots_checked,omitempty"`
	ReportedSlots int    `json:"reported_slots,omitempty"`
	route         [sha256.Size]byte
}

const connectionHealthEvery = time.Minute

// StartConnectionHealth checks every connection now and then every minute until
// ctx ends.
func (s *Server) StartConnectionHealth(ctx context.Context) {
	every := s.connectionChecks.interval()
	if every <= 0 {
		every = connectionHealthEvery
	}
	changes := s.bus.Listen(ctx, "connection health")
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			connections := s.ConfigSnapshot().Connections
			s.connectionChecks.retainHealth(connections)
			for _, connection := range connections {
				s.checkConnectionHealth(ctx, connection)
			}
		wait:
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					break wait
				case event, ok := <-changes:
					// A Save is a config change; anything else is not a reason to check.
					if !ok {
						return
					}
					if event.Type == events.ConfigChanged {
						break wait
					}
				}
			}
		}
	}()
}

func (s *Server) checkConnectionHealth(ctx context.Context, connection config.Connection) {
	check, cancel := context.WithTimeout(ctx, time.Duration(max(5, min(connection.RequestTimeoutS, 15)))*time.Second)
	defer cancel()
	client := llm.New(&connection)
	models, err := client.Models(check)
	health := connectionHealth{Lamp: "ready", Word: "ready"}
	switch {
	case err != nil:
		health = connectionHealth{Lamp: "alarm", Word: healthFailureWord(err)}
	case strings.TrimSpace(connection.Model) == "":
		health = connectionHealth{Lamp: "amber", Word: "no model chosen"}
	case !modelListed(connection.Model, models):
		health = connectionHealth{Lamp: "amber", Word: "model not listed"}
	}
	// the window the server gives ONE request. llama.cpp reports it
	// per slot; a connection set larger runs with the smaller and says so.
	if err == nil {
		if props, propsErr := client.Props(check); propsErr == nil {
			health.Window = props.DefaultGenerationSettings.NCtx
			health.SlotsChecked, health.ReportedSlots = true, max(0, props.TotalSlots)
			if s.runner != nil && health.Window > 0 {
				s.runner.SetServerWindow(connection.ID, health.Window)
			}
			if health.Window > 0 && connection.Context.NCtx > health.Window && health.Lamp == "ready" {
				health.Lamp, health.Word = "amber", fmt.Sprintf("server allows only %d tokens", health.Window)
			}
		}
	}
	health.route = healthRoute(&connection)
	s.setConnectionHealth(connection.ID, health)
}

func healthRoute(connection *config.Connection) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.Join([]string{connection.BaseURL, connection.Protocol, connection.Model, connection.APIKey}, "\x00")))
}

func (s *Server) reportedSlots(connection *config.Connection) (int, bool) {
	health := s.connectionChecks.currentHealth(connection.ID)
	return health.ReportedSlots, health.SlotsChecked && health.route == healthRoute(connection)
}

func healthFailureWord(err error) string {
	var shape *llm.ResponseShapeError
	if errors.As(err, &shape) {
		switch {
		case shape.Status == 401 || shape.Status == 403:
			return "key refused"
		case shape.Status >= 500 && shape.Status != 501:
			return "unreachable"
		}
		return "not a model server"
	}
	return "unreachable"
}

// setConnectionHealth stores a state and publishes it when it changed.
func (s *Server) setConnectionHealth(connectionID string, health connectionHealth) {
	health, changed, capacityChanged := s.connectionChecks.setHealth(connectionID, health)
	if changed && s.bus != nil {
		s.bus.Publish(events.New(events.ConnectionHealth, "", "", map[string]any{"connection_id": connectionID, "health": health}))
	}
	if capacityChanged && s.scheduler != nil {
		s.scheduler.RefreshCapacity()
	}
}

func (s *Server) connectionHealthState() map[string]connectionHealth {
	return s.connectionChecks.healthSnapshot()
}
