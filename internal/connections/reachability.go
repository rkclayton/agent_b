package connections

import (
	"context"
	"sync"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
)

// Deps is what the checks use from the rest of the program.
type Deps struct {
	Connection func(string) (*config.Connection, bool)
	Bus        *events.Bus
	Scheduler  *agent.Scheduler
	// Larger is the larger window an installed model could be started with here, or 0.
	Larger func(connectionID string) int
}

type Timer interface{ Stop() bool }

type ProbeRun struct{ Cancel context.CancelFunc }

type Checks struct {
	availabilityMu sync.Mutex
	availability   map[string]*availabilityState
	answerOrder    uint64
	Now            func() time.Time
	probeMu        sync.Mutex
	ProbeCancels   map[string]*ProbeRun
	probeRetries   map[string]int
	ReachabilityMu sync.Mutex
	Reachability   map[string]*reachabilityRetry
	After          func(time.Duration, func()) Timer
	healthMu       sync.Mutex
	health         map[string]Health
	// Deps is where the checks find the rest of the program, read at each call.
	Deps func() Deps
}

func NewChecks() Checks {
	return Checks{
		ProbeCancels: map[string]*ProbeRun{},
		probeRetries: map[string]int{},
		Reachability: map[string]*reachabilityRetry{},
		After: func(duration time.Duration, fn func()) Timer {
			return time.AfterFunc(duration, fn)
		},
	}
}

func (s *Checks) CancelProbe(connectionID string) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if probe := s.ProbeCancels[connectionID]; probe != nil {
		probe.Cancel()
	}
}

func (s *Checks) CancelAllProbes() {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	for _, probe := range s.ProbeCancels {
		probe.Cancel()
	}
}

func (s *Checks) ClearProbe(connectionID string, current *ProbeRun) bool {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.ProbeCancels[connectionID] != current {
		return false
	}
	delete(s.ProbeCancels, connectionID)
	return true
}

func (s *Checks) store(connectionID string, health Health) (Health, bool, bool) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health == nil {
		s.health = map[string]Health{}
	}
	previous := s.health[connectionID]
	if health.route == ([32]byte{}) {
		health.route, health.SlotsChecked, health.ReportedSlots = previous.route, previous.SlotsChecked, previous.ReportedSlots
		health.Window, health.WindowAt = previous.Window, previous.WindowAt
		health.Effective, health.OutputReserve = previous.Effective, previous.OutputReserve
		health.WindowCurrent = health.Lamp != "alarm" && previous.WindowCurrent
	}
	changed := previous != health
	s.health[connectionID] = health
	capacityChanged := previous.SlotsChecked != health.SlotsChecked || previous.ReportedSlots != health.ReportedSlots
	return health, changed, capacityChanged
}

func (s *Checks) Current(connectionID string) Health {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	return s.health[connectionID]
}

func (s *Checks) Retain(connections []config.Connection) {
	ids := make(map[string]bool, len(connections))
	for _, connection := range connections {
		ids[connection.ID] = true
	}
	s.availabilityMu.Lock()
	for id := range s.availability {
		if !ids[id] {
			delete(s.availability, id)
		}
	}
	s.availabilityMu.Unlock()
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	for id := range s.health {
		if !ids[id] {
			delete(s.health, id)
		}
	}
}

func (s *Checks) Snapshot() map[string]Health {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	out := make(map[string]Health, len(s.health))
	for id, health := range s.health {
		out[id] = health
	}
	return out
}

type reachabilityRetry struct {
	attempt int
	timer   Timer
}

var ReachabilityBackoff = [...]time.Duration{
	time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	15 * time.Second,
	30 * time.Second,
}

func (s *Checks) ScheduleReachability(connectionID string) {
	if connectionID == "" {
		return
	}
	s.ReachabilityMu.Lock()
	state := s.Reachability[connectionID]
	if state == nil {
		state = &reachabilityRetry{}
		s.Reachability[connectionID] = state
	}
	if state.timer == nil {
		s.scheduleReachabilityLocked(connectionID, state)
	}
	s.ReachabilityMu.Unlock()
}

func (s *Checks) scheduleReachabilityLocked(connectionID string, state *reachabilityRetry) {
	index := min(state.attempt, len(ReachabilityBackoff)-1)
	delay := ReachabilityBackoff[index]
	state.attempt++
	state.timer = s.After(delay, func() {
		s.ReachabilityMu.Lock()
		current := s.Reachability[connectionID]
		if current != state {
			s.ReachabilityMu.Unlock()
			return
		}
		state.timer = nil
		s.ReachabilityMu.Unlock()
		connection, ok := s.Deps().Connection(connectionID)
		if !ok {
			s.clearReachability(connectionID)
			return
		}
		// Recovery uses the existing completion-free health check. Capability
		// probing belongs only to Eval, and a resumed real request remains the
		// authority on whether the model can answer.
		s.Check(context.Background(), *connection)
		health := s.Snapshot()[connectionID]
		succeeded := health.Lamp != "alarm"
		if succeeded {
			s.ReleaseReachable(connectionID)
		} else {
			s.CompleteReachability(connectionID, false)
		}
	})
}

func (s *Checks) ReleaseReachable(connectionID string) {
	s.CompleteReachability(connectionID, true)
	if s.Deps().Scheduler != nil {
		s.Deps().Scheduler.ReleaseModel(connectionID)
	}
}

func (s *Checks) CancelScheduledReachability(connectionID string) {
	s.ReachabilityMu.Lock()
	if state := s.Reachability[connectionID]; state != nil && state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
	s.ReachabilityMu.Unlock()
}

func (s *Checks) CompleteReachability(connectionID string, succeeded bool) {
	s.ReachabilityMu.Lock()
	state := s.Reachability[connectionID]
	if state == nil {
		s.ReachabilityMu.Unlock()
		return
	}
	if succeeded {
		if state.timer != nil {
			state.timer.Stop()
		}
		delete(s.Reachability, connectionID)
	} else if state.timer == nil {
		s.scheduleReachabilityLocked(connectionID, state)
	}
	s.ReachabilityMu.Unlock()
}

func (s *Checks) clearReachability(connectionID string) {
	s.ReachabilityMu.Lock()
	if state := s.Reachability[connectionID]; state != nil && state.timer != nil {
		state.timer.Stop()
	}
	delete(s.Reachability, connectionID)
	s.ReachabilityMu.Unlock()
}
