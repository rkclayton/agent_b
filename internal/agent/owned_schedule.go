package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"harness/internal/config"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/session"
)

type OwnedSchedule struct {
	Name        string
	Shown       string
	CreatedAt   string
	Unattended  bool
	NeedsSkills bool
	MaxTime     time.Duration
	Prepare     func(context.Context, *session.Session) (string, error)
	Executing   func()
	Occurrence  *cron.Occurrence
}

type OwnedScheduleResult struct {
	RunID, Answer, Reason, Detail string
	Turn                          int
	Started                       bool
	// item 355: whether the model said anything in this run, and how many times its call was
	// tried again for a connection or server failure
	Answered     bool
	ModelRetries int
}

// ScheduledNoAnswer is the plain words a job's row and its chat carry for such a run.
const ScheduledNoAnswer = "The model server did not answer"

// ModelDidNotAnswer says a scheduled run ended because its model server never answered: it
// refused the connection, or it dropped or failed every try of the run's own retries before
// any answer. Such a run is not the job's run for its period (item 355).
func ModelDidNotAnswer(reason string, modelRetries int, answered bool) bool {
	if answered {
		return false
	}
	switch reason {
	case "model_unreachable":
		return true
	case "model_error", "model_stream_exhausted":
		return modelRetries > 0
	}
	return false
}

type ownedSubmission struct {
	OwnedSchedule
	ctx      context.Context
	done     chan OwnedScheduleResult
	queuedAt time.Time
}

func (s *Scheduler) SubmitOwnedSchedule(ctx context.Context, sessionID string, spec OwnedSchedule) (<-chan OwnedScheduleResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.registry.BeginSubmission(sessionID, false)
	if err != nil {
		return nil, err
	}
	defer item.EndSubmission()
	if item.CreatedAt.UTC().Format(time.RFC3339Nano) != spec.CreatedAt {
		return nil, errors.New("the owner chat was replaced; attach this schedule to a chat")
	}
	id, err := s.registry.AllocateRunID(s.ids.Load())
	if err != nil {
		return nil, fmt.Errorf("reserve scheduled run: %w", err)
	}
	entry := queuedRun{s: item, runID: id, userMessageID: s.runner.id("m"), source: "scheduled", owned: &ownedSubmission{spec, ctx, make(chan OwnedScheduleResult, 1), time.Now()}}
	s.queue = append(s.queue, entry)
	s.drainLocked()
	return entry.owned.done, nil
}

func (s *Scheduler) prepareOwnedSchedule(ctx context.Context, entry queuedRun) OwnedScheduleResult {
	result := OwnedScheduleResult{RunID: entry.runID}
	if ctx.Err() != nil {
		result.Reason = "cron_shutdown"
		return result
	}
	state := entry.s.Snapshot()
	settings := s.cfg()
	profile, found := settings.Agent(state.AgentID)
	if !found || state.OwnerID != "" && profile.OwnerID != state.OwnerID {
		result.Reason, result.Detail = "connection_not_runnable", "Choose an available agent in the owner chat, then resume this schedule."
		return result
	}
	if entry.owned.NeedsSkills && settings.AgentSkillsDisabled(state.AgentID) {
		result.Reason, result.Detail = "skills_disabled", config.SkillsDisabledMessage
		return result
	}
	if entry.owned.Prepare == nil {
		result.Reason, result.Detail = "connection_not_runnable", "The schedule's instructions are unavailable."
		return result
	}
	prompt, err := entry.owned.Prepare(ctx, entry.s)
	if err != nil {
		result.Reason, result.Detail = "workspace_not_runnable", err.Error()
		return result
	}
	message := events.Message{ID: entry.userMessageID, Role: "user", Category: "history", Content: entry.owned.Shown, ScheduleName: entry.owned.Name, Estimated: true, Tokens: estimatedTokenCount(prompt)}
	entry.s.BeginOwnedSchedule(message, prompt, entry.owned.NeedsSkills, entry.owned.Unattended)
	record := events.New(events.MessageAppended, entry.s.ID, entry.runID, map[string]any{"message": message})
	record.Body = renderedUserText(nil, entry.s, message)
	if _, err := s.bus.PublishWithError(record); err != nil {
		entry.s.RemoveMessages([]string{message.ID})
		result.Reason, result.Detail = "workspace_not_runnable", "Could not save the scheduled turn in the owner chat. Check its storage before resuming."
		return result
	}
	if entry.owned.Executing != nil {
		entry.owned.Executing()
	}
	result.Started = true
	return result
}

// CancelOwnedSchedules leaves manual work alone while permanent deletion
// retires scheduled work and waits for it to leave the owner's journal.
func (s *Scheduler) CancelOwnedSchedules(id string) {
	s.mu.Lock()
	var waiting []*ownedSubmission
	kept := s.queue[:0]
	for _, entry := range s.queue {
		if entry.s.ID == id && entry.owned != nil {
			waiting = append(waiting, entry.owned)
		} else {
			kept = append(kept, entry)
		}
	}
	s.queue = kept
	active := s.active[id]
	if active != nil && active.owned {
		active.stopReason = "cron_shutdown"
		active.cancel()
	} else {
		active = nil
	}
	s.mu.Unlock()
	for _, entry := range waiting {
		entry.done <- OwnedScheduleResult{Reason: "cron_shutdown"}
	}
	if active != nil {
		<-active.done
	}
}
