package main

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/cron"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/tools"
	webserver "harness/internal/web"
)

type scheduledRuns struct {
	profile   string
	cfg       func() config.Config
	registry  *session.Registry
	scheduler *agent.Scheduler
	bus       *events.Bus
	web       *webserver.Server
	manager   *cron.Manager
	service   *tools.CallService
	gate      *agent.Gate
	deliver   func(*session.Session, string, []delivery.Source) delivery.Result
	timer     func(time.Duration) scheduledAlarm
	mu        sync.Mutex
}

type scheduledAlarm struct {
	expired <-chan time.Time
	reset   func(time.Duration) bool
	stop    func() bool
}

func newScheduledAlarm(duration time.Duration) scheduledAlarm {
	timer := time.NewTimer(duration)
	return scheduledAlarm{expired: timer.C, reset: timer.Reset, stop: timer.Stop}
}

func (r *scheduledRuns) setProfile(root string) { r.mu.Lock(); r.profile = root; r.mu.Unlock() }

func (r *scheduledRuns) run(ctx context.Context, job cron.Job) cron.Result {
	if job.Owner != nil {
		return r.runOwned(ctx, job)
	}
	r.mu.Lock()
	profile := r.profile
	r.mu.Unlock()
	settings := r.cfg()
	agentID := settings.DefaultAgentID()
	if len(job.Skills) > 0 && settings.AgentSkillsDisabled(agentID) {
		return cron.Result{Failed: true, Failure: config.SkillsDisabledMessage}
	}
	prompt, err := scheduledPrompt(profile, job)
	if err != nil {
		return cron.Result{Failed: true, Failure: err.Error()}
	}
	item, err := r.registry.CreateScheduled(job.Name, agentID, job.Unattended)
	if err != nil {
		return cron.Result{Failed: true, Failure: err.Error()}
	}
	return r.runLegacy(ctx, job, item, withCheckReply(prompt, job, cron.CheckReplyFrom(ctx)))
}

func scheduledPrompt(profile string, job cron.Job) (string, error) {
	prompt := strings.Builder{}
	for _, name := range job.Skills {
		if filepath.Base(name) != name || name == "." || name == "" {
			return "", fmt.Errorf("skill %q is invalid", name)
		}
		body, skillPath, statePath, readErr := skills.Load(filepath.Join(profile, "skills"), filepath.Join(profile, "skill-state"), name)
		if readErr != nil {
			return "", fmt.Errorf("load skill %s: %w", name, readErr)
		}
		fmt.Fprintf(&prompt, "## Scheduled skill: %s\nSKILL.md: %s\n", name, filepath.ToSlash(skillPath))
		if statePath != "" {
			fmt.Fprintf(&prompt, "STATE FOLDER: %s\n", filepath.ToSlash(statePath))
		}
		fmt.Fprintf(&prompt, "%s\n\n", body)
	}
	prompt.WriteString(job.Prompt)
	return prompt.String(), nil
}

// withCheckReply hands the run what its check already read (item 3dd).
func withCheckReply(prompt string, job cron.Job, reply string) string {
	if reply == "" || job.Check == nil {
		return prompt
	}
	return fmt.Sprintf("%s\n\nRead just before this run with call_service, service %s, GET %s. The reply:\n%s", prompt, job.Check.Service, job.Check.Operation, reply)
}

// check makes a job's check with no model, under the owner chat's own credential grants.
func (r *scheduledRuns) check(ctx context.Context, job cron.Job) cron.CheckReply {
	var owner *session.Session
	if job.Owner != nil {
		owner, _ = r.registry.Get(job.Owner.ID)
	}
	ctx = tools.WithCredentialApproval(ctx, func(_ context.Context, entry credential.Entry, destination string) error {
		return r.gate.CredentialGranted(owner, job.Unattended, entry, destination)
	})
	body, err := r.service.CheckService(ctx, job.Check.Service, job.Check.Operation)
	if err != nil {
		reason := []rune(err.Error())
		return cron.CheckReply{Failure: string(reason[:min(len(reason), 200)])}
	}
	return cron.CheckReply{Body: body}
}

func (r *scheduledRuns) runLegacy(ctx context.Context, job cron.Job, item *session.Session, prompt string) cron.Result {
	if len(job.Skills) > 0 {
		item.RequireScheduledSkills()
	}
	var started atomic.Bool
	match := func(event events.Event) bool {
		return event.SessionID == item.ID && (event.Type == events.RunStopped ||
			(event.Type == events.ModelDelta || event.Type == events.ModelResponse) && started.CompareAndSwap(false, true))
	}
	stream, dropped, unsubscribe := r.bus.ListenMatchingUntilDrop("scheduled runs", match)
	defer func() { unsubscribe() }()
	result, err := r.scheduler.SubmitScheduled(ctx, item.ID, prompt, job.Name+"\n\n"+job.Prompt)
	if err != nil {
		if cleanupErr := r.web.DeleteChatHeadless(item.ID); cleanupErr != nil {
			log.Printf("scheduled submission cleanup failed: %v", cleanupErr)
		}
		return cron.Result{Failed: true, Failure: err.Error()}
	}
	max := time.Duration(r.cfg().Cron.MaxRunMinutes) * time.Minute
	const modelAvailabilityLimit = 30 * time.Minute
	makeAlarm := r.timer
	if makeAlarm == nil {
		makeAlarm = newScheduledAlarm
	}
	timer := makeAlarm(modelAvailabilityLimit)
	defer timer.stop()
	working := false
	markStarted := func() bool {
		if working || !started.Load() {
			return false
		}
		working = true
		timer.reset(max)
		return true
	}
	shutdown := func() cron.Result {
		r.scheduler.StopReason(item.ID, "cron_shutdown")
		return cron.Result{Failed: true, Interrupted: true, Failure: "application closed", ChatID: item.ID}
	}
	completed := func(runID, reason, detail string, retries int) cron.Result {
		answer := ""
		messages := item.MessagesCopy()
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "assistant" {
				answer = messages[i].Content
				break
			}
		}
		failure := ""
		retryable := agent.ModelDidNotAnswer(reason, retries, started.Load())
		if reason != "done" {
			failure = reason
			if retryable {
				failure = scheduledNoAnswer
			}
			if detail != "" {
				failure += " - " + detail
			}
		}
		outcome := cron.Result{Answer: answer, Failed: reason != "done", Failure: failure, Retryable: retryable, Interrupted: reason == "cron_shutdown", ChatID: item.ID, RunID: runID}
		if started.Load() {
			outcome.SentText = result.ScheduledText
			for _, message := range messages {
				if message.Role == "user" {
					outcome.SentMessage = message.ID
					break
				}
			}
		}
		if !outcome.Silent() && !outcome.Interrupted {
			outcome.RetainedChat = r.scheduledChat(job, item)
		}
		return outcome
	}
	terminal := func() (cron.Result, bool) {
		state := item.Snapshot().Run
		if state.LastRunID != "" && (result.RunID == "" || state.LastRunID == result.RunID) && state.LastStopReason != "" {
			return completed(state.LastRunID, state.LastStopReason, state.LastStopDetail, 0), true
		}
		return cron.Result{}, false
	}
	for {
		select {
		case <-ctx.Done():
			return shutdown()
		case <-timer.expired:
			if outcome, ok := terminal(); ok {
				return outcome
			}
			if markStarted() {
				continue
			}
			reason := "model_unreachable"
			if working {
				reason = "cron_timeout"
			}
			r.scheduler.StopReason(item.ID, reason)
		case event, ok := <-stream:
			select {
			case <-dropped:
				ok = false
			default:
			}
			if !ok {
				if ctx.Err() != nil {
					return shutdown()
				}
				unsubscribe()
				stream, dropped, unsubscribe = r.bus.ListenMatchingUntilDrop("scheduled runs", match)
				if outcome, ok := terminal(); ok {
					return outcome
				}
				markStarted()
				continue
			}
			if event.SessionID != item.ID || (result.RunID != "" && event.RunID != result.RunID) {
				continue
			}
			markStarted()
			if event.Type != events.RunStopped {
				continue
			}
			data, _ := event.Data.(map[string]any)
			reason, _ := data["reason"].(string)
			detail, _ := data["detail"].(string)
			retries := 0
			switch count := data["retries"].(type) {
			case int:
				retries = count
			case float64:
				retries = int(count)
			}
			return completed(event.RunID, reason, detail, retries)
		}
	}
}

// scheduledNoAnswer is the job row's and the scheduled chat's plain words for a run whose model
// server never answered (item 355).
const scheduledNoAnswer = agent.ScheduledNoAnswer

func (r *scheduledRuns) runOwned(ctx context.Context, job cron.Job) cron.Result {
	ref := *job.Owner
	if r.manager != nil && !r.manager.OwnsCurrentProfile(ref) {
		return cron.Result{Failed: true, Pause: true, Failure: "Open the schedule's profile before resuming it."}
	}
	done, err := r.scheduler.SubmitOwnedSchedule(ctx, ref.ID, agent.OwnedSchedule{
		Name: job.Name, Shown: job.Name + "\n\n" + job.Prompt, CreatedAt: ref.CreatedAt,
		Unattended: job.Unattended, NeedsSkills: len(job.Skills) != 0,
		Occurrence: cron.CurrentOccurrence(ctx),
		MaxTime:    time.Duration(r.cfg().Cron.MaxRunMinutes) * time.Minute,
		Prepare: func(_ context.Context, _ *session.Session) (string, error) {
			r.mu.Lock()
			profile := r.profile
			r.mu.Unlock()
			prompt, err := scheduledPrompt(profile, job)
			return withCheckReply(prompt, job, cron.CheckReplyFrom(ctx)), err
		},
		Executing: func() {
			if r.manager != nil {
				r.manager.MarkExecuting(job.ID)
			}
		},
	})
	if err != nil {
		return cron.Result{Failed: true, Pause: true, ChatID: ref.ID, Failure: "Reopen or restore the owner chat before resuming this schedule."}
	}
	select {
	case outcome := <-done:
		failure := outcome.Detail
		if failure == "" && outcome.Reason != "done" {
			failure = outcome.Reason
		}
		retryable := agent.ModelDidNotAnswer(outcome.Reason, outcome.ModelRetries, outcome.Answered) && outcome.Answer == ""
		if retryable {
			failure = strings.TrimSpace(scheduledNoAnswer + " - " + outcome.Detail)
		}
		return cron.Result{
			Answer: outcome.Answer, RunID: outcome.RunID, ChatID: ref.ID, Failure: failure,
			Turn:   outcome.Turn,
			Failed: outcome.Reason != "done", Interrupted: outcome.Reason == "cron_shutdown",
			Retryable: retryable,
			Pause:     outcome.Reason == "workspace_not_runnable" || outcome.Reason == "connection_not_runnable" || outcome.Reason == "skills_disabled",
		}
	case <-ctx.Done():
		r.scheduler.CancelOwnedSchedules(ref.ID)
		return cron.Result{Failed: true, Interrupted: true, Failure: "scheduled run canceled", ChatID: ref.ID}
	}
}

func (r *scheduledRuns) scheduledChat(job cron.Job, item *session.Session) *cron.ChatRef {
	if job.RetainedChat != nil {
		if existing, ok := r.registry.Get(job.RetainedChat.ID); ok && existing.Origin == "scheduled" && existing.CreatedAt.Format(time.RFC3339Nano) == job.RetainedChat.CreatedAt {
			return job.RetainedChat
		}
	}
	return &cron.ChatRef{ID: item.ID, CreatedAt: item.CreatedAt.Format(time.RFC3339Nano)}
}

func (r *scheduledRuns) finish(job cron.Job, result cron.Result, keep bool) {
	id := result.ChatID
	if job.Owner != nil {
		if r.deliver != nil && len(result.Artifacts) != 0 {
			r.web.WithScheduleOwner(*job.Owner, func(item *session.Session) {
				sources := make([]delivery.Source, 0, len(result.Artifacts))
				for _, artifact := range result.Artifacts {
					if artifact.Offline && artifact.Page == nil {
						log.Printf("scheduled delivery: offline body unavailable on receipt replay")
						continue
					}
					sources = append(sources, delivery.Source{Path: artifact.Path, Bytes: artifact.Bytes, SHA256: artifact.Digest, Explicit: artifact.Explicit, Existing: artifact.Existing, Page: artifact.Page})
				}
				r.deliver(item, result.RunID, sources)
			})
		}
		if result.Notify {
			result.Answer = scheduledNoticeAnswer(result.Answer)
			r.web.NotifyOwnedSchedule(*job.Owner, job.Name, result)
		}
		return
	}
	if keep && result.RetainedChat != nil && result.RetainedChat.ID == id && result.SentMessage != "" {
		record := events.New(events.MessageUpdated, id, result.RunID, map[string]any{"id": result.SentMessage})
		record.Body = result.SentText
		if _, err := r.bus.PublishWithError(record); err != nil {
			log.Printf("scheduled sent text could not be recorded: %v", err)
		}
	}
	if keep && result.RetainedChat != nil && result.RetainedChat.ID != id {
		if err := r.appendScheduledRun(job, result); err != nil {
			log.Printf("scheduled run retention failed: %v", err)
		} else {
			id = result.RetainedChat.ID
		}
	}
	if result.Notify {
		reason := "done"
		if result.Failed {
			reason = "failed"
		}
		data := events.WithHuman(events.ScheduledFinished, map[string]any{"scheduled_job": job.Name, "reason": reason, "scheduled_answer": scheduledNoticeAnswer(result.Answer)})
		delete(data, "scheduled_answer")
		r.bus.PublishTransient(events.New(events.ScheduledFinished, id, "", data))
	}
	if !keep && id != "" {
		if err := r.web.DeleteChatHeadless(id); err != nil {
			log.Printf("scheduled run cleanup failed: %v", err)
		}
	}
}

func (r *scheduledRuns) appendScheduledRun(job cron.Job, result cron.Result) error {
	target, ok := r.registry.Get(result.RetainedChat.ID)
	if !ok || target.CreatedAt.Format(time.RFC3339Nano) != result.RetainedChat.CreatedAt {
		return fmt.Errorf("scheduled chat no longer exists")
	}
	answer := result.Answer
	if result.Failed {
		answer = strings.TrimSpace(answer + "\n\n" + result.Failure)
	}
	ask := events.Message{ID: "scheduled-ask-" + result.RunID, Role: "user", Content: job.Name + "\n\n" + job.Prompt, Category: "history"}
	reply := events.Message{ID: "scheduled-reply-" + result.RunID, Role: "assistant", Content: answer, Category: "history"}
	turn := events.New(events.MessageAppended, target.ID, result.RunID, events.MessageAppendData{Message: ask, Reply: &reply})
	if result.SentText != "" {
		turn.Body = result.SentText
	}
	if _, err := r.bus.PublishWithError(turn); err != nil {
		return fmt.Errorf("save scheduled turn: %w", err)
	}
	target.Append(ask, reply)
	return r.web.RetireScheduledChat(result.ChatID, target.ID)
}

func scheduledNoticeAnswer(content string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) > 2 {
		lines = lines[:2]
	}
	answer := strings.TrimSpace(strings.Join(lines, "\n"))
	runes := []rune(answer)
	if len(runes) > 300 {
		answer = string(runes[:300])
	}
	return answer
}

// modelClassLocked answers local or remote for the session's connection. It is
// deliberately coarse: the contract forbids the endpoint, the model name
// and the connection id from leaving, and this is what is left that is useful.
