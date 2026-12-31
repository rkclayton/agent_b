package web

import (
	"net/http"
	"strings"
	"time"

	"harness/internal/chats"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

func (s *Server) SetSchedules(manager *cron.Manager) {
	s.schedules = manager
	manager.RequireOwners(func() {
		s.bus.PublishTransient(events.New(events.SchedulesChanged, "", "", nil))
	})
}

// SetScheduleChecks gives the page the services a job can check before it runs.
func (s *Server) SetScheduleChecks(service scheduleChecks) { s.scheduleChecks = service }

type scheduleChecks interface {
	CheckOptions() []tools.ServiceReads
	CheckArguments(service, operation string) (map[string]any, error)
}

func (s *Server) schedulePage() map[string]any {
	page := map[string]any{"jobs": s.scheduleViews()}
	if s.scheduleChecks != nil {
		page["checks"] = s.scheduleChecks.CheckOptions()
	}
	return page
}

func (s *Server) WithScheduleOwner(owner cron.ChatRef, action func(*session.Session)) {
	defer s.chats.LockDeletion()()
	item, found := s.registry.Get(owner.ID)
	if found && chats.ScheduleOwner(item).CreatedAt == owner.CreatedAt && s.schedules.OwnsCurrentProfile(owner) {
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
	defer s.chats.LockDeletion()()
	item, found := s.registry.Get(owner.ID)
	if !found || chats.ScheduleOwner(item).CreatedAt != owner.CreatedAt || !s.schedules.OwnsCurrentProfile(owner) {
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
	// item 3dd: what is read before a run, and how the last due times went
	Check  *cron.Check `json:"check,omitempty"`
	Recent []cron.Due  `json:"recent,omitempty"`
}

func (s *Server) scheduleViews() []scheduleView {
	views := []scheduleView{}
	for _, job := range s.schedules.Views() {
		row := scheduleView{ID: job.ID, Name: job.Name, Schedule: job.Schedule, Next: job.Next, Last: job.LastRun, RunID: job.LastRunID,
			Duration: job.LastDuration, Outcome: job.LastOutcome, Failure: job.LastFailure, Paused: job.Paused, Executing: job.Executing, Check: job.Check, Recent: job.Recent}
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
		s.recordCause("request", "Schedule", "start", "unavailable", "unavailable", nil)
		writeError(w, http.StatusServiceUnavailable, "Schedules are unavailable. Restart agent_b and try again.", "schedule")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.schedulePage())
		return
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Action   string      `json:"action"`
		ID       string      `json:"id"`
		Schedule string      `json:"schedule"`
		Check    *cron.Check `json:"check"`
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
		if body.Check != nil && strings.TrimSpace(body.Check.Service) != "" && s.scheduleChecks != nil {
			_, err = s.scheduleChecks.CheckArguments(strings.TrimSpace(body.Check.Service), strings.TrimSpace(body.Check.Operation))
		}
		if err == nil {
			_, err = s.schedules.Apply(r.Context(), cron.Args{Action: body.Action, JobID: body.ID, Schedule: body.Schedule, Check: body.Check})
		}
	case "attach":
		for _, job := range s.schedules.Views() {
			if job.ID == body.ID && job.Owner == nil && job.RetainedChat != nil {
				if item, ok := s.registry.Get(job.RetainedChat.ID); ok {
					_, err = s.schedules.AttachLegacy(body.ID, chats.ScheduleOwner(item))
					if err != nil {
						writeError(w, http.StatusConflict, s.operationFailure("request", "Attach schedule", "save", err), "schedule")
						return
					}
					if err == nil {
						writeJSON(w, http.StatusOK, s.schedulePage())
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
		if body.Action == "preview" {
			s.recordCause("request", "Schedule", "preview", "invalid", "invalid_args", err)
			writeError(w, http.StatusConflict, "Schedule: "+err.Error()+". Check the schedule expression.", "schedule")
			return
		}
		writeError(w, http.StatusConflict, s.operationFailure("request", "Schedule", body.Action, err), "schedule")
		return
	}
	writeJSON(w, http.StatusOK, s.schedulePage())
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
