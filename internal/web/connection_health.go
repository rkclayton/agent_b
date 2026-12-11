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
	WindowAt      string `json:"window_verified_at,omitempty"`
	WindowCurrent bool   `json:"window_current"`
	Effective     int    `json:"effective_window,omitempty"`
	OutputReserve int    `json:"output_reserve,omitempty"`
	SlotsChecked  bool   `json:"slots_checked,omitempty"`
	ReportedSlots int    `json:"reported_slots,omitempty"`
	route         [sha256.Size]byte
}

const connectionHealthEvery = time.Minute

// Activity and configuration events have no network cost. Visible clients
// request availability for the rows they display.
func (s *Server) StartConnectionHealth(ctx context.Context) {
	changes := s.bus.Listen(ctx, "connection health")
	go func() {
		for event := range changes {
			switch event.Type {
			case events.ConfigChanged:
				s.connectionChecks.retainHealth(s.ConfigSnapshot().Connections)
			case events.RunStopped:
				go s.applyPendingChatModels()
			}
		}
	}()
}

type availabilityState struct {
	route    [sha256.Size]byte
	at       time.Time
	revision uint64
	waiting  chan struct{}
}

func (s *Server) availabilityTime() time.Time {
	if clock := s.connectionChecks.now; clock != nil {
		return clock()
	}
	return time.Now()
}

func (s *Server) availabilityEntry(c *config.Connection) *availabilityState {
	state := &s.connectionChecks
	if state.availability == nil {
		state.availability = make(map[string]*availabilityState)
	}
	route := healthRoute(c)
	entry := state.availability[c.ID]
	if entry == nil || entry.route != route {
		entry = &availabilityState{route: route}
		state.availability[c.ID] = entry
	}
	return entry
}

func (s *Server) realConnectionResult(id string, answered bool) {
	c, ok := s.Connection(id)
	if !ok {
		return
	}
	checks := &s.connectionChecks
	checks.availabilityMu.Lock()
	e := s.availabilityEntry(c)
	e.at = s.availabilityTime()
	e.revision++
	health := checks.currentHealth(id)
	if !answered {
		health.Lamp, health.Word = "alarm", "unreachable"
	} else if health.Lamp != "amber" {
		health.Lamp, health.Word = "ready", "ready"
	}
	s.setConnectionHealth(id, health)
	checks.availabilityMu.Unlock()
}

// The shared result cannot overwrite a newer real request or an edited route.
func (s *Server) visibleAvailability(ctx context.Context, c *config.Connection) (time.Duration, error) {
	checks := &s.connectionChecks
	checks.availabilityMu.Lock()
	entry := s.availabilityEntry(c)
	if remaining := entry.at.Add(connectionHealthEvery).Sub(s.availabilityTime()); remaining > 0 {
		checks.availabilityMu.Unlock()
		return remaining, nil
	}
	if pending := entry.waiting; pending != nil {
		checks.availabilityMu.Unlock()
		select {
		case <-pending:
			return s.visibleAvailability(ctx, c)
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	done := make(chan struct{})
	entry.waiting = done
	revision := entry.revision
	checks.availabilityMu.Unlock()
	probe, cancel := context.WithTimeout(ctx, time.Duration(max(5, min(c.RequestTimeoutS, 15)))*time.Second)
	models, err := llm.New(c).Models(probe)
	cancel()
	latest, ok := s.Connection(c.ID)
	checks.availabilityMu.Lock()
	defer checks.availabilityMu.Unlock()
	defer close(done)
	entry.waiting = nil
	if !ok || healthRoute(latest) != entry.route || checks.availability[c.ID] != entry {
		return connectionHealthEvery, nil
	}
	if entry.revision != revision {
		return max(0, entry.at.Add(connectionHealthEvery).Sub(s.availabilityTime())), nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	health := checks.currentHealth(c.ID)
	switch {
	case err != nil:
		health.Lamp, health.Word = "alarm", healthFailureWord(err)
	case strings.TrimSpace(c.Model) == "":
		health.Lamp, health.Word = "amber", "no model chosen"
	case !modelListed(c.Model, models):
		health.Lamp, health.Word = "amber", "model not listed"
	case health.Window > 0 && c.Context.NCtx > health.Window:
		health.Lamp, health.Word = "amber", fmt.Sprintf("server allows only %d tokens", health.Window)
	default:
		health.Lamp, health.Word = "ready", "ready"
	}
	entry.at = s.availabilityTime()
	s.setConnectionHealth(c.ID, health)
	return connectionHealthEvery, nil
}

func (s *Server) checkConnectionHealth(ctx context.Context, connection config.Connection) connectionHealth {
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
	health.route = healthRoute(&connection)
	previous := s.connectionChecks.currentHealth(connection.ID)
	if previous.route == health.route {
		health.Window, health.WindowAt = previous.Window, previous.WindowAt
	}
	// A slot limit applies to requests for the model this server actually lists.
	if err == nil {
		if props, propsErr := client.Props(check); propsErr == nil {
			health.SlotsChecked, health.ReportedSlots = true, max(0, props.TotalSlots)
			available := availableSlotWindow(props)
			if available > 0 && modelListed(connection.Model, models) {
				health.Window, health.WindowCurrent = available, true
				health.WindowAt = time.Now().UTC().Format(time.RFC3339)
			}
		}
	}
	settings := connection.Context.WithAvailableWindow(health.Window)
	health.Effective, health.OutputReserve = settings.NCtx, settings.OutputReserve()
	if health.Window > 0 && connection.Context.NCtx > health.Window && health.Lamp == "ready" {
		health.Lamp, health.Word = "amber", fmt.Sprintf("server allows only %d tokens", health.Window)
	}
	s.setConnectionHealth(connection.ID, health)
	return health
}

func availableSlotWindow(props llm.Props) int {
	if props.DefaultGenerationSettings.NCtx > 0 {
		return props.DefaultGenerationSettings.NCtx
	}
	if props.TotalSlots <= 1 {
		return max(0, props.NCtx)
	}
	return 0
}

func healthRoute(connection *config.Connection) [sha256.Size]byte {
	return sha256.Sum256([]byte(strings.Join([]string{connection.BaseURL, connection.Protocol, connection.Model, connection.APIKey}, "\x00")))
}

func (s *Server) reportedSlots(connection *config.Connection) (int, bool) {
	health := s.connectionChecks.currentHealth(connection.ID)
	return health.ReportedSlots, health.SlotsChecked && health.route == healthRoute(connection)
}

func (s *Server) reportedWindow(connection *config.Connection) int {
	health := s.connectionChecks.currentHealth(connection.ID)
	if health.route == healthRoute(connection) {
		return health.Window
	}
	return 0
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
