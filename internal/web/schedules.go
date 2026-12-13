package web

import (
	"net/http"
	"time"

	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

func (s *Server) SetSchedules(manager *cron.Manager) {
	s.schedules = manager
	manager.RequireOwners(func() {
		s.bus.PublishTransient(events.New(events.SchedulesChanged, "", "", nil))
	})
}

func scheduleOwner(item *session.Session) cron.ChatRef {
	return cron.ChatRef{ID: item.ID, CreatedAt: item.CreatedAt.UTC().Format(time.RFC3339Nano)}
}

func (s *Server) WithScheduleOwner(owner cron.ChatRef, action func(*session.Session)) {
	s.chatDeleteMu.Lock()
	defer s.chatDeleteMu.Unlock()
	item, found := s.registry.Get(owner.ID)
	if found && scheduleOwner(item).CreatedAt == owner.CreatedAt && s.schedules.OwnsCurrentProfile(owner) {
		action(item)
	}
}

func (s *Server) PublishOwnedScheduleReport(job cron.Job, result cron.Result) error {
	var publishErr error
	s.WithScheduleOwner(*job.Owner, func(item *session.Session) {
		key := "scheduled-report:" + result.Occurrence + ":final"
		if result.Replayed && s.projector != nil && s.projector.HasChatKey(item.ID, key) {
			return
		}
		message := events.Message{
			ID: key, Role: "assistant", Category: "history", Content: result.Answer,
			Turn: result.Turn, Estimated: true, ScheduledReport: result.Occurrence,
		}
		_, publishErr = s.bus.PublishWithError(events.New(events.MessageAppended, item.ID, result.RunID, events.MessageAppendData{Message: message}))
		if publishErr == nil {
			item.Append(message)
		}
	})
	return publishErr
}

func (s *Server) NotifyOwnedSchedule(owner cron.ChatRef, name string, result cron.Result) {
	s.chatDeleteMu.Lock()
	defer s.chatDeleteMu.Unlock()
	item, found := s.registry.Get(owner.ID)
	if !found || scheduleOwner(item).CreatedAt != owner.CreatedAt || !s.schedules.OwnsCurrentProfile(owner) {
		return
	}
	reason := "done"
	if result.Failed {
		reason = "failed"
	}
	data := events.WithHuman(events.ScheduledFinished, map[string]any{"scheduled_job": name, "reason": reason, "scheduled_answer": result.Answer})
	delete(data, "scheduled_answer")
	s.bus.PublishTransient(events.New(events.ScheduledFinished, owner.ID, result.RunID, data))
}

type scheduleView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Owner     string    `json:"owner,omitempty"`
	OwnerName string    `json:"owner_name,omitempty"`
	Attach    bool      `json:"attach,omitempty"`
	Schedule  string    `json:"schedule"`
	Next      time.Time `json:"next_run,omitzero"`
	Retry     time.Time `json:"retry_at,omitzero"`
	Last      time.Time `json:"last_run,omitzero"`
	RunID     string    `json:"last_run_id,omitempty"`
	Duration  int64     `json:"last_duration_ms,omitempty"`
	Outcome   string    `json:"last_outcome,omitempty"`
	Failure   string    `json:"last_failure,omitempty"`
	Paused    bool      `json:"paused"`
	Executing bool      `json:"executing"`
}

func (s *Server) scheduleViews() []scheduleView {
	views := []scheduleView{}
	for _, job := range s.schedules.Views() {
		row := scheduleView{ID: job.ID, Name: job.Name, Schedule: job.Schedule, Next: job.Next, Last: job.LastRun, RunID: job.LastRunID,
			Duration: job.LastDuration, Outcome: job.LastOutcome, Failure: job.LastFailure, Paused: job.Paused, Executing: job.Executing}
		if job.RetryCount > 0 {
			row.Retry = job.Next
		}
		if job.Owner != nil {
			row.Owner = job.Owner.ID
			if s.projector != nil {
				if chat, ok := s.projector.CurrentChat(row.Owner, false); ok {
					row.OwnerName = chat.Label
				}
			}
		} else if job.RetainedChat != nil {
			row.Attach = true
		}
		views = append(views, row)
	}
	return views
}

func (s *Server) scheduleRequest(w http.ResponseWriter, r *http.Request) {
	if s.schedules == nil {
		writeError(w, http.StatusServiceUnavailable, "Schedules are unavailable", "schedule")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"jobs": s.scheduleViews()})
		return
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Action   string `json:"action"`
		ID       string `json:"id"`
		Schedule string `json:"schedule"`
	}
	if !decode(w, r, &body) {
		return
	}
	var err error
	switch body.Action {
	case "preview":
		var preview cron.Spec
		preview, err = cron.Parse(body.Schedule, time.Now())
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"next_run": preview.Next})
			return
		}
	case "run":
		_, err = s.schedules.StartNow(body.ID)
	case "state", "reset_state":
		var state cron.StateSnapshot
		state, err = s.schedules.InspectState(body.ID, body.Action == "reset_state")
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"state": state})
			return
		}
	case "update", "pause", "resume", "remove":
		_, err = s.schedules.Apply(r.Context(), cron.Args{Action: body.Action, JobID: body.ID, Schedule: body.Schedule})
	case "attach":
		for _, job := range s.schedules.Views() {
			if job.ID == body.ID && job.Owner == nil && job.RetainedChat != nil {
				if item, ok := s.registry.Get(job.RetainedChat.ID); ok {
					_, err = s.schedules.AttachLegacy(body.ID, scheduleOwner(item))
					if err == nil {
						writeJSON(w, http.StatusOK, map[string]any{"jobs": s.scheduleViews()})
						return
					}
				}
			}
		}
		writeError(w, http.StatusConflict, "No verified retained chat is available to attach", "schedule")
		return
	default:
		writeError(w, http.StatusBadRequest, "Unknown schedule action", "schedule")
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error(), "schedule")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": s.scheduleViews()})
}

func (s *Server) decorateSchedules(chats map[string]projection.Snapshot) {
	if s.schedules == nil {
		return
	}
	for _, job := range s.schedules.Views() {
		if job.Owner == nil {
			continue
		}
		if chat, ok := chats[job.Owner.ID]; ok && chat.Schedule == nil {
			chats[job.Owner.ID] = s.decorateSchedule(chat)
		}
	}
}

func (s *Server) decorateSchedule(chat projection.Snapshot) projection.Snapshot {
	if s.schedules == nil {
		return chat
	}
	created, err := time.Parse(time.RFC3339Nano, chat.CreatedAt)
	if err != nil {
		return chat
	}
	summary := s.schedules.Summary(cron.ChatRef{ID: chat.ID, CreatedAt: created.UTC().Format(time.RFC3339Nano)})
	if summary.Count == 0 {
		return chat
	}
	chat.Schedule = &projection.ScheduleSummary{Count: summary.Count, Status: "scheduled"}
	if summary.Running {
		chat.Schedule.Status = "running"
	} else if summary.Paused == summary.Count {
		chat.Schedule.Status = "paused"
	}
	if !summary.Next.IsZero() {
		chat.Schedule.NextLocal = summary.Next.Local().Format(time.RFC3339)
	}
	return chat
}
