package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/config"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/telemetry"
	"harness/internal/tools"
)

type queuedRun struct {
	s                    *session.Session
	runID, userMessageID string
	userMessage          events.Message
	source               string
	phonePairing         string
	owned                *ownedSubmission
	agentMail            bool
}

type activeRun struct {
	cancel                context.CancelFunc
	stopReason            string
	stopWaiting           bool
	runID                 string
	done                  chan struct{}
	userMessageID, source string
	returned              bool
	owned                 bool
	modelRetries          atomic.Int32
	titleConnection       string
	titleUser, titleReply string
	started               time.Time // item 36r: how long a run in session has been working
}

// resumeWaiter is an answered run waiting to take back the model slot it
// released while paused on a card.
type resumeWaiter struct {
	sessionID string
	ready     chan struct{}
}
type SubmitResult struct {
	RunID         string `json:"run_id"`
	Queued        bool   `json:"queued,omitempty"`
	Position      int    `json:"position,omitempty"`
	ScheduledText string `json:"-"`
}

type Scheduler struct {
	mu             sync.Mutex
	runner         *Runner
	registry       *session.Registry
	bus            *events.Bus
	cfg            func() config.Config
	active         map[string]*activeRun
	restarting     bool
	runEnded       func(chat *session.Session, runID, reason, detail string)
	queue          []queuedRun
	pending        map[string][]queuedRun
	unreachable    map[string]string // chat ID → the connection that failed
	stoppedRuns    map[string]bool
	naming         map[string]int
	captureSlots   map[string]int
	namingChats    map[string]bool
	helperSlots    map[helperSlot]int
	helperCapacity chan struct{}
	// a run paused on a card holds no model slot. paused marks it;
	// resuming lists answered runs waiting to take a slot back, served before
	// the queue.
	paused      map[string]bool
	resuming    []resumeWaiter
	ids         atomic.Int64
	agentIdle   func(string) []string
	runAnswered func(string)
}

// ReserveIDs moves the run-id counter past floor.
func (s *Scheduler) ReserveIDs(floor int64) { reserveCounter(&s.ids, floor) }

func NewScheduler(runner *Runner, registry *session.Registry, bus *events.Bus, cfg func() config.Config) *Scheduler {
	s := &Scheduler{runner: runner, registry: registry, bus: bus, cfg: cfg, active: map[string]*activeRun{}, pending: map[string][]queuedRun{}, unreachable: map[string]string{}, stoppedRuns: map[string]bool{}, paused: map[string]bool{}, naming: map[string]int{}, namingChats: map[string]bool{}}
	if runner != nil {
		s.helperSlots = make(map[helperSlot]int)
		s.helperCapacity = make(chan struct{})
		runner.scheduler = s
		runner.SetQueuedBoundary(s.takeQueuedAtBoundary)
		runner.SetMessageReturn(s.returnActiveMessage)
		runner.SetConnectionWaiter(s.waitConnectionFree) // item 345
	}
	if runner != nil && runner.gate != nil {
		runner.gate.setModelHooks(s.releaseForCard, s.reacquireAfterCard)
	}
	return s
}
func (s *Scheduler) SetAgentIdleCallback(callback func(string) []string) {
	s.mu.Lock()
	s.agentIdle = callback
	s.mu.Unlock()
}
func (s *Scheduler) SetRunAnsweredCallback(callback func(string)) {
	s.mu.Lock()
	s.runAnswered = callback
	s.mu.Unlock()
}
func (s *Scheduler) TryAgentIdle(agentID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agentActiveLocked(agentID) {
		return false
	}
	s.applyIdleChangesLocked(agentID)
	return true
}
func (s *Scheduler) agentActiveLocked(agentID string) bool {
	for sessionID := range s.active {
		if item, ok := s.registry.Get(sessionID); ok && item.Snapshot().AgentID == agentID {
			return true
		}
	}
	return false
}
func (s *Scheduler) notifyAgentIdleLocked(agentID string) {
	if agentID != "" && !s.agentActiveLocked(agentID) {
		s.applyIdleChangesLocked(agentID)
	}
}

func (s *Scheduler) applyIdleChangesLocked(agentID string) {
	if s.agentIdle == nil {
		return
	}
	for _, id := range s.agentIdle(agentID) {
		if item, ok := s.registry.Loaded(id); ok {
			s.releaseChangedModelLocked(item)
		}
	}
}

// RestoreQueue puts a restored chat's queued messages back in the queue, in the
// order they were accepted. the the messages were always durable —
// QueueUserAttachments writes them to the journal before they are queued — but their
// PLACE in the queue lived in this map, so a restart turned a queue of three into
// three ordinary history messages that nothing would ever send.
//
// They come back unsent. Opening the chat hands them back to the composer; no
// later message can release an older one.
func (s *Scheduler) RestoreQueue(item *session.Session) int {
	if item == nil {
		return 0
	}
	ids := item.QueuedMessageIDs()
	if len(ids) == 0 {
		return 0
	}
	known := map[string]events.Message{}
	for _, message := range item.MessagesCopy() {
		known[message.ID] = message
	}
	restored := make([]queuedRun, 0, len(ids))
	for _, id := range ids {
		message, ok := known[id]
		if !ok {
			// The message is not in the restored conversation: compaction may have
			// folded it, or it was removed. A queue entry with no message would
			// send nothing, so it is dropped rather than carried as a ghost.
			continue
		}
		restored = append(restored, queuedRun{s: item, userMessageID: id, userMessage: message})
	}
	if len(restored) == 0 {
		return 0
	}
	s.mu.Lock()
	s.pending[item.ID] = restored
	s.mu.Unlock()
	item.SetQueuedMessages(len(restored))
	state := item.Snapshot().Run
	state.Status = "idle"
	state.QueuePosition = len(restored)
	item.SetRun(state)
	return len(restored)
}

func (s *Scheduler) Submit(ctx context.Context, sessionID, text string) (SubmitResult, error) {
	return s.SubmitAttachments(ctx, sessionID, text, nil)
}
func (s *Scheduler) SubmitAttachments(ctx context.Context, sessionID, text string, attachments []events.Attachment) (SubmitResult, error) {
	requestID := ""
	if mail := agentMailFrom(ctx); mail != nil && mail.JobID != "" {
		requestID = "agent-" + mail.JobID
		if mail.Reply {
			requestID += "-reply"
		}
	}
	return s.submitAttachmentsFrom(ctx, sessionID, text, "", attachments, "", false, requestID)
}
func (s *Scheduler) SubmitAttachmentsFrom(ctx context.Context, sessionID, text string, attachments []events.Attachment, source string) (SubmitResult, error) {
	return s.submitAttachmentsFrom(ctx, sessionID, text, "", attachments, source, false, "")
}
func (s *Scheduler) SubmitAttachmentsFromReopening(ctx context.Context, sessionID, text string, attachments []events.Attachment, source string, requestIDs ...string) (SubmitResult, error) {
	requestID := ""
	if len(requestIDs) > 0 {
		requestID = requestIDs[0]
	}
	return s.submitAttachmentsFrom(ctx, sessionID, text, "", attachments, source, true, requestID)
}
func (s *Scheduler) SubmitScheduled(ctx context.Context, sessionID, prompt, shown string) (SubmitResult, error) {
	return s.submitAttachmentsFrom(ctx, sessionID, prompt, shown, nil, "scheduled", false, "")
}

func (s *Scheduler) submitAttachmentsFrom(ctx context.Context, sessionID, text, shown string, attachments []events.Attachment, source string, reopen bool, requestID string) (SubmitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phonePairing, _ := ctx.Value(phoneOutputKey{}).(string)

	item, err := s.registry.BeginSubmission(sessionID, reopen)
	if err != nil {
		return SubmitResult{}, err
	}
	defer item.EndSubmission()
	if requestID != "" {
		found, err := s.registry.SubmittedRequest(sessionID, requestID)
		if err != nil {
			return SubmitResult{}, err
		}
		if found {
			return SubmitResult{}, nil
		}
	}
	var scheduledText string
	appendUser := func() (events.Message, error) {
		message, err := s.runner.QueueUserAttachments(ctx, item, text, attachments, requestID)
		if err != nil {
			return events.Message{}, err
		}
		if shown != "" {
			// Scheduled submissions have no attachments. Use the request's text renderer.
			scheduledText = renderedUserText(nil, item, message)
			item.KeepScheduledPrompt(message.ID, message.Content)
			message.Content = shown
			message.ScheduleName, _, _ = strings.Cut(shown, "\n\n")
		}
		message.AgentMail = agentMailFrom(ctx)
		message.PlaceLabel, _ = ctx.Value(placeLabelKey{}).(string)
		if active := s.active[sessionID]; active != nil && active.owned {
			item.ExcludeFromOwnedSchedule(message.ID)
		}
		if message.AgentMail != nil && requestID != "" {
			if err := s.runner.appendUserRecord(item, message); err != nil {
				return events.Message{}, fmt.Errorf("record agent message: %w", err)
			}
		} else {
			s.runner.AppendUser(item, message)
		}
		return message, nil
	}
	s.releaseChangedModelLocked(item)
	if _, active := s.active[sessionID]; agentMailFrom(ctx) != nil && (active || item.IsRunning() || s.unreachable[sessionID] != "" || len(s.pending[sessionID]) > 0) {
		// item 3cj: another agent's message has its own card, so it never joins a run under way
		return SubmitResult{}, ErrChatBusy
	}
	if s.unreachable[sessionID] != "" {
		message, err := appendUser()
		if err != nil {
			return SubmitResult{}, err
		}
		s.pending[sessionID] = append(s.pending[sessionID], queuedRun{s: item, userMessageID: message.ID, userMessage: message, source: source, phonePairing: phonePairing})
		position := len(s.pending[sessionID])
		item.SetQueuedMessages(position)
		state := item.Snapshot().Run
		state.Status = "idle"
		state.QueuePosition = position
		item.SetRun(state)
		s.bus.Publish(events.New(events.MessageQueued, sessionID, "", map[string]any{"message_id": message.ID, "position": position, "waiting_for": "model"}))
		return SubmitResult{Queued: true, Position: position}, nil
	}
	if _, active := s.active[sessionID]; active || item.IsRunning() {
		depth := s.cfg().Run.QueueDepth
		if depth > 0 && len(s.pending[sessionID]) >= depth {
			return SubmitResult{}, fmt.Errorf("queue full")
		}
		message, err := appendUser()
		if err != nil {
			return SubmitResult{}, err
		}
		s.pending[sessionID] = append(s.pending[sessionID], queuedRun{s: item, userMessageID: message.ID, userMessage: message, source: source, phonePairing: phonePairing})
		position := len(s.pending[sessionID])
		item.SetQueuedMessages(position)
		s.bus.Publish(events.New(events.MessageQueued, sessionID, "", map[string]any{"message_id": message.ID, "position": position}))
		if active := s.active[sessionID]; active != nil && active.stopReason != "" {
			s.returnPendingLocked(sessionID)
		}
		return SubmitResult{Queued: true, Position: position}, nil
	}
	runID, err := s.registry.AllocateRunID(s.ids.Load())
	if err != nil {
		return SubmitResult{}, fmt.Errorf("reserve run ID: %w", err)
	}
	if len(s.pending[sessionID]) > 0 {
		s.returnPendingLocked(sessionID)
	}
	message, err := appendUser()
	if err != nil {
		return SubmitResult{}, err
	}
	if s.admitLocked(item) {
		s.startLocked(queuedRun{s: item, runID: runID, userMessageID: message.ID, source: source, phonePairing: phonePairing})
		return SubmitResult{RunID: runID, ScheduledText: scheduledText}, nil
	}
	entry := queuedRun{s: item, runID: runID, userMessageID: message.ID, source: source, phonePairing: phonePairing, agentMail: message.AgentMail != nil}
	s.queue = append(s.queue, entry)
	position := len(s.queue)
	queueRunState(item, runID, position)
	s.bus.Publish(events.New(events.RunQueued, sessionID, runID, s.queuedDataLocked(item, runID, position)))
	return SubmitResult{RunID: runID, Queued: true, Position: position, ScheduledText: scheduledText}, nil
}

// Retry reuses the original user message, including its attachments and timestamp.
// Serialize the latest-run check with admission so a stale second click cannot undo a new run.
func (s *Scheduler) Retry(ctx context.Context, id, old, user string, files *tools.FileUndoStore) (SubmitResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.registry.BeginSubmission(id, false)
	if err != nil {
		return SubmitResult{}, err
	}
	defer item.EndSubmission()
	snap := item.Snapshot()
	if old == "" || snap.Run.LastRunID != old || item.IsRunning() || s.active[id] != nil || len(s.pending[id]) > 0 || !snap.Runnable {
		return SubmitResult{}, errors.New("Retry is only available for the latest completed answer.")
	}
	at := slices.IndexFunc(snap.Messages, func(m events.Message) bool { return m.ID == user && m.Role == "user" })
	if at < 0 {
		return SubmitResult{}, errors.New("The original message is no longer available.")
	}
	runID, err := s.registry.AllocateRunID(s.ids.Load())
	if err != nil {
		return SubmitResult{}, err
	}
	restored, err := files.UndoForRetry(id, old)
	if err != nil {
		return SubmitResult{}, err
	}
	if _, err = s.bus.PublishWithError(events.New(events.RunReplaced, id, old, map[string]any{"user_message_id": user, "undone": len(restored.Restored), "replacement": runID})); err != nil {
		return SubmitResult{}, err
	}
	item.ReplaceMessages(snap.Messages[:at+1])
	item.SetRun(session.RunState{Status: "idle"})
	pairing, _ := ctx.Value(phoneOutputKey{}).(string)
	entry := queuedRun{s: item, runID: runID, userMessageID: user, phonePairing: pairing}
	if pairing != "" {
		entry.source = "phone"
	}
	if s.admitLocked(item) {
		s.startLocked(entry)
		return SubmitResult{RunID: runID}, nil
	}
	s.queue = append(s.queue, entry)
	position := len(s.queue)
	queueRunState(item, runID, position)
	s.bus.Publish(events.New(events.RunQueued, id, runID, s.queuedDataLocked(item, runID, position)))
	return SubmitResult{RunID: runID, Queued: true, Position: position}, nil
}

func queueRunState(item *session.Session, runID string, position int) {
	previous := item.Snapshot().Run
	item.SetRun(session.RunState{Status: "queued", RunID: runID, QueuePosition: position,
		LastStopReason: previous.LastStopReason, LastStopDetail: previous.LastStopDetail})
}

func (s *Scheduler) startLocked(entry queuedRun) {
	if entry.userMessage.ID != "" {
		s.runner.AppendUser(entry.s, entry.userMessage)
		entry.userMessage = events.Message{}
	}
	snapshot := entry.s.Snapshot()
	previous := snapshot.Run
	if entry.owned == nil && previous.LastStopReason != "" && previous.LastStopReason != "done" {
		host := ""
		if connection, ok := s.cfg().Connection(entry.s.ConnectionID); ok {
			host = modelHost(connection)
		}
		content := priorRunLine(previous.LastStopReason, previous.LastStopDetail, host)
		message := events.Message{ID: s.runner.id("m"), Role: "harness", Category: "history", Content: content, Tokens: estimatedTokenCount(content), Estimated: true}
		entry.s.Append(message)
		s.bus.Publish(events.New(events.MessageAppended, entry.s.ID, entry.runID, map[string]any{"message": message}))
	}
	parent := context.Background()
	if entry.owned != nil {
		parent = entry.owned.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	if entry.owned == nil && previous.LastStopReason != "" && previous.LastStopReason != "done" {
		ctx = context.WithValue(ctx, compactInterruptedRunKey{}, true)
	}
	ctx = tools.WithLoginSource(ctx, entry.source)
	if entry.phonePairing != "" {
		ctx = WithPhoneOutput(ctx, entry.phonePairing)
	}
	if entry.source == "scheduled" {
		ctx = session.WithScheduledRun(ctx)
		if entry.owned != nil {
			entry.s.KeepScheduledPrompt(entry.userMessageID, "")
			ctx = cron.WithOccurrence(ctx, entry.owned.Occurrence)
		}
	} else if entry.s.Origin == "scheduled" {
		entry.s.Unattended = false
	}
	active := &activeRun{cancel: cancel, runID: entry.runID, done: make(chan struct{}), userMessageID: entry.userMessageID, source: entry.source, started: time.Now(), owned: entry.owned != nil}
	if s.runner.renameSession != nil {
		active.titleConnection = firstTitleConnection(snapshot, entry.source)
		if active.titleConnection != "" {
			active.titleUser, _ = entry.s.TitleExchange()
		}
	}
	s.active[entry.s.ID] = active
	entry.s.SetRun(session.RunState{Status: "running", RunID: entry.runID})
	startData := map[string]any{"run_id": entry.runID, "connection_id": snapshot.ConnectionID, "user_message_id": entry.userMessageID, "work_clock": true}
	if entry.owned != nil {
		startData["local_queue_ms"] = time.Since(entry.owned.queuedAt).Milliseconds()
	}
	if _, err := s.bus.PublishWithError(events.New(events.RunStarted, entry.s.ID, entry.runID, startData)); err != nil {
		log.Printf("journal run start for chat %s connection %s: %v", entry.s.ID, snapshot.ConnectionID, err)
	}
	entry.s.ResetBoundaryHits()
	releaseFolder := entry.s.UseRunFolder()
	go func() {
		owned := OwnedScheduleResult{RunID: entry.runID}
		if entry.owned != nil {
			owned = s.prepareOwnedSchedule(ctx, entry)
		}
		reason, detail, turns := owned.Reason, owned.Detail, 0
		if reason == "" {
			runCtx := ctx
			stopDeadline := func() {}
			if entry.owned != nil && entry.owned.MaxTime > 0 {
				runCtx, stopDeadline = context.WithTimeout(ctx, entry.owned.MaxTime)
			}
			reason, detail, turns = s.runner.runWithRetries(runCtx, entry.s, entry.runID, &active.modelRetries)
			if entry.owned != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				reason, detail = "cron_timeout", "Scheduled run reached its time limit."
			}
			stopDeadline()
		}
		if entry.owned != nil && ctx.Err() != nil {
			reason = "cron_shutdown"
		}
		// the stop lists every card refused on this run.
		if hits := entry.s.BoundaryHits(); len(hits) > 0 {
			detail = strings.TrimSpace(detail + "\n" + strings.Join(hits, "\n"))
		}
		if entry.source == "scheduled" {
			if entry.owned != nil && owned.Started {
				if entry.owned.Occurrence != nil {
					if reason == "done" {
						owned.Answer, owned.Turn = entry.owned.Occurrence.Answer()
					}
				} else {
					owned.Answer = lastAssistantSummary(entry.s.RunMessages())
				}
				if quiet := entry.s.ScheduleSilent(); quiet != "" {
					owned.Answer = quiet
					for _, removed := range entry.s.RemoveMessages([]string{entry.userMessageID}) {
						s.bus.Publish(events.New(events.MessageRemoved, entry.s.ID, entry.runID, map[string]any{"id": removed.ID, "reason": "scheduled_silent"}))
					}
				}
			}
			entry.s.ClearScheduledPrompt(entry.userMessageID)
		}
		releaseFolder()
		s.finish(entry, reason, detail, turns)
		close(active.done)
		if s.runEnded != nil {
			s.runEnded(entry.s, entry.runID, reason, detail)
		}
		if entry.owned != nil {
			owned.Reason, owned.Detail = reason, detail
			owned.ModelRetries = int(active.modelRetries.Load())
			for _, message := range entry.s.RunMessages() {
				if message.Role == "assistant" && (strings.TrimSpace(message.Content) != "" || len(message.ToolCalls) != 0) {
					owned.Answered = true
					break
				}
			}
			entry.owned.done <- owned
		}
	}()
}

func priorRunLine(reason, detail, host string) string {
	// item 36r: an app that closed or ended is never "you stopped it"
	switch reason {
	case "app_closed":
		return "The prior run ended because the app was closed while it worked."
	case "app_ended":
		return "The prior run ended because the app ended while it worked (Windows shut down, or the app was ended or crashed): " + strings.TrimSpace(detail)
	case "model_stream_exhausted":
		return "The prior run stopped before the model response completed. Use the recorded tool results to continue."
	}
	if strings.HasPrefix(reason, "aborted_") {
		return "The prior run ended because you stopped it."
	}
	if reason == "model_unreachable" {
		return "The prior run ended because the model server " + host + " could not be reached: " + strings.TrimSpace(detail)
	}
	return "The prior run ended with " + strings.ReplaceAll(reason, "_", " ") + ": " + strings.TrimSpace(detail)
}
func (s *Scheduler) finish(entry queuedRun, reason, detail string, turns int) {
	s.mu.Lock()
	active := s.active[entry.s.ID]
	if active == nil || (active.runID != "" && active.runID != entry.runID) {
		s.mu.Unlock()
		return
	}
	delete(s.active, entry.s.ID)
	s.forgetPausedLocked(entry.s.ID)
	if active != nil && active.stopReason != "" {
		reason = active.stopReason
	}
	if reason == "model_unreachable" && entry.owned == nil {
		s.unreachable[entry.s.ID] = entry.s.ConnectionIDCopy()
	}
	state := session.RunState{Status: "idle", LastStopReason: reason, LastStopDetail: detail, LastRunID: entry.runID}
	entry.s.SetRun(state)
	s.publishRunStoppedLocked(entry.s.ID, entry.runID, reason, detail, turns, false, entry.source, active.modelRetries.Load())
	answered, answeredConnection := s.runAnswered, ""
	if answered != nil && reason == "done" && turns > 0 && entry.userMessageID != "" && entry.source != "scheduled" {
		if _, reply := entry.s.TitleExchange(); reply != "" {
			answeredConnection = entry.s.Snapshot().ConnectionID
		}
	}
	if waiting := s.pending[entry.s.ID]; len(waiting) > 0 && s.unreachable[entry.s.ID] == "" && active.stopReason == "" {
		runID, err := s.registry.AllocateRunID(s.ids.Load())
		if err != nil {
			log.Printf("reserve queued run ID: %v", err)
		} else {
			next := s.deliverPendingLocked(entry.s.ID)[0]
			next.runID = runID
			s.queue = append(s.queue, next)
		}
	}
	if active.titleReply != "" && active.titleConnection != "" {
		// The ordinary run has finished. Keep its connection slot for the
		// title request so queuing still honors the saved concurrency.
		s.startTitleLocked(entry.s, active)
	}
	s.notifyAgentIdleLocked(entry.s.Snapshot().AgentID)
	s.drainLocked()
	s.repositionLocked()
	s.mu.Unlock()
	if answeredConnection != "" {
		answered(answeredConnection)
	}
}

func (s *Scheduler) noteTitleReply(item *session.Session, runID, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[item.ID]
	if active == nil || active.runID != runID || active.titleConnection == "" || active.titleReply != "" {
		return
	}
	active.titleReply = reply
	if count, _, _ := s.connectionRunsLocked(active.titleConnection); count < s.connectionLimit(active.titleConnection) {
		s.startTitleLocked(item, active)
	}
}

func (s *Scheduler) startTitleLocked(item *session.Session, active *activeRun) {
	connection := active.titleConnection
	active.titleConnection = ""
	s.naming[connection]++
	s.namingChats[item.ID] = true
	go s.nameChat(item, active.runID, connection, active.titleUser, active.titleReply)
}

// A tool turn has returned its model request. Naming can use that run's slot
// before the next request when no separate slot was available during streaming.
func (s *Scheduler) nameBetweenRequests(ctx context.Context, item *session.Session, runID, reply string) {
	s.mu.Lock()
	active := s.active[item.ID]
	if active == nil || active.runID != runID || active.titleConnection == "" || active.titleReply == "" {
		s.mu.Unlock()
		return
	}
	connection, user := active.titleConnection, active.titleUser
	if strings.TrimSpace(reply) == "" {
		reply = active.titleReply
	}
	active.titleConnection = ""
	s.mu.Unlock()
	s.runner.nameAfterReply(ctx, item, runID, connection, user, reply)
}

// nameChat asks for the name and then gives back the connection slot its caller took.
func (s *Scheduler) nameChat(item *session.Session, runID, connection, user, reply string) {
	s.runner.nameAfterReply(context.Background(), item, runID, connection, user, reply)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.namingChats, item.ID)
	if s.naming[connection]--; s.naming[connection] == 0 {
		delete(s.naming, connection)
	}
	s.drainLocked()
	s.repositionLocked()
}

// NameRetained names, one after another, the chats whose naming failed in an earlier run of the app.
func (s *Scheduler) NameRetained(ctx context.Context) {
	for _, entry := range s.registry.ListEntries() {
		if ctx.Err() != nil {
			return
		}
		if !entry.TitleRetry || entry.Closed {
			continue
		}
		item, ok := s.registry.Get(entry.ID)
		if !ok {
			continue
		}
		user, reply := item.TitleExchange()
		connection := firstTitleConnection(item.Snapshot(), "")
		s.mu.Lock()
		if connection == "" || reply == "" || s.active[item.ID] != nil || s.namingChats[item.ID] || !s.admitLocked(item) {
			s.mu.Unlock()
			continue
		}
		s.naming[connection]++
		s.namingChats[item.ID] = true
		s.mu.Unlock()
		s.nameChat(item, "", connection, user, reply)
	}
}

func (s *Scheduler) connectionLimit(connectionID string) int {
	connection, ok := s.cfg().Connection(connectionID)
	if !ok {
		return 1
	}
	return s.runner.connectionLimit(connection)
}

func (s *Scheduler) RefreshCapacity() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainLocked()
	s.repositionLocked()
}

// connectionRunsLocked counts the runs a connection is serving and names the role of
// one of them, for "waiting for model · behind <role>".
func (s *Scheduler) connectionRunsLocked(connectionID string) (int, string, string) {
	count, role, holder := s.naming[connectionID]+s.captureSlots[connectionID], "", ""
	for sessionID := range s.active {
		if s.paused[sessionID] {
			continue
		}
		if item, ok := s.registry.Get(sessionID); ok && item.ConnectionID == connectionID {
			count++
			if holder == "" {
				role, holder = item.Role, item.ID
			}
		}
	}
	for slot, occupied := range s.helperSlots {
		if slot.connection == connectionID {
			count += occupied
			if holder == "" {
				role, holder = "e", slot.chat
			}
		}
	}
	return count, role, holder
}

// TryCaptureSlot reserves unused model capacity for a document read. Chats
// already waiting for capacity are considered before the capture.
func (s *Scheduler) TryCaptureSlot(connectionID string) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restarting || s.runner == nil {
		return nil, false
	}
	s.drainLocked()
	if count, _, _ := s.connectionRunsLocked(connectionID); count >= s.connectionLimit(connectionID) {
		return nil, false
	}
	if s.captureSlots == nil {
		s.captureSlots = map[string]int{}
	}
	s.captureSlots[connectionID]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.captureSlots[connectionID]--
		if s.captureSlots[connectionID] == 0 {
			delete(s.captureSlots, connectionID)
		}
		s.drainLocked()
		s.repositionLocked()
	}, true
}

func (s *Scheduler) admitLocked(item *session.Session) bool {
	if s.restarting || s.namingChats[item.ID] && s.active[item.ID] == nil {
		return false
	}
	count, _, _ := s.connectionRunsLocked(item.ConnectionID)
	return count < s.connectionLimit(item.ConnectionID)
}

// drainLocked starts eligible queued runs in order. A person's message can
// take the slot ahead of queued mail on the same connection.
func (s *Scheduler) drainLocked() {
	if s.helperCapacity != nil {
		close(s.helperCapacity)
		s.helperCapacity = make(chan struct{})
	}
	// An answered run is mid-run: it takes a free slot before any queued run.
	for index := 0; index < len(s.resuming); {
		waiter := s.resuming[index]
		item, ok := s.registry.Get(waiter.sessionID)
		if ok && !s.admitLocked(item) {
			index++
			continue
		}
		s.resuming = append(s.resuming[:index], s.resuming[index+1:]...)
		delete(s.paused, waiter.sessionID)
		close(waiter.ready)
	}
	for id, active := range s.active {
		if active.titleConnection == "" || active.titleReply == "" {
			continue
		}
		count, _, _ := s.connectionRunsLocked(active.titleConnection)
		if count < s.connectionLimit(active.titleConnection) {
			if item, ok := s.registry.Loaded(id); ok {
				s.startTitleLocked(item, active)
			}
		}
	}
	for index := 0; index < len(s.queue); {
		next := s.queue[index]
		if next.owned != nil && (next.owned.ctx.Err() != nil || next.s.IsClosed()) {
			s.queue = append(s.queue[:index], s.queue[index+1:]...)
			next.owned.done <- OwnedScheduleResult{RunID: next.runID, Reason: "cron_shutdown"}
			continue
		}
		if s.active[next.s.ID] != nil {
			index++
			continue
		}
		if !s.admitLocked(next.s) {
			index++
			continue
		}
		chosen := index
		if next.agentMail {
			for i := index + 1; i < len(s.queue); i++ {
				candidate := s.queue[i]
				if candidate.s.ConnectionID == next.s.ConnectionID && !candidate.agentMail &&
					candidate.source != "scheduled" && candidate.owned == nil &&
					s.active[candidate.s.ID] == nil && s.admitLocked(candidate.s) {
					chosen, next = i, candidate
					break
				}
			}
		}
		s.queue = slices.Delete(s.queue, chosen, chosen+1)
		s.startLocked(next)
	}
}

// queuedDataLocked is run.queued's payload; behind names the role of the run
// holding the connection when the connection, not the global limit, is why it waits.
func (s *Scheduler) queuedDataLocked(item *session.Session, runID string, position int) map[string]any {
	data := map[string]any{"run_id": runID, "position": position}
	if count, role, holder := s.connectionRunsLocked(item.ConnectionID); count >= s.connectionLimit(item.ConnectionID) && holder != "" {
		data["behind_session_id"] = holder
		if role != "" {
			data["behind"] = "agent_" + role
		}
	}
	return data
}

// ConnectionBusy reports whether a connection is serving as many runs as it may, and
// the role of one of them.
func (s *Scheduler) ConnectionBusy(connectionID string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count, role, _ := s.connectionRunsLocked(connectionID)
	if count < s.connectionLimit(connectionID) {
		return false, ""
	}
	return true, "agent_" + role
}

func (s *Scheduler) deliverPendingLocked(sessionID string) []queuedRun {
	waiting := s.pending[sessionID]
	if len(waiting) == 0 {
		return nil
	}
	delete(s.pending, sessionID)
	ids := make([]string, 0, len(waiting))
	for _, entry := range waiting {
		ids = append(ids, entry.userMessageID)
	}
	moved := waiting[0].s.MoveMessagesToEnd(ids)
	waiting[0].s.SetQueuedMessages(0)
	waiting[0].s.SetQueuedMessageIDs(nil)
	for _, message := range moved {
		s.bus.Publish(events.New(events.MessageRemoved, sessionID, "", map[string]any{"id": message.ID, "reason": "queued_delivery"}))
		s.bus.Publish(events.New(events.MessageAppended, sessionID, "", map[string]any{"message": message}))
	}
	// The queue owns delivery. History replacement can leave a pending ID
	// out of moved, but it still needs a durable acknowledgement.
	for index := range waiting {
		s.bus.Publish(events.New(events.MessageQueued, sessionID, "", map[string]any{"message_id": waiting[index].userMessageID, "position": 0}))
		waiting[index].userMessage = events.Message{}
	}
	return waiting
}

func (s *Scheduler) returnPendingLocked(sessionID string) []queuedRun {
	waiting := s.pending[sessionID]
	if len(waiting) == 0 {
		return nil
	}
	delete(s.pending, sessionID)
	ids := make([]string, 0, len(waiting))
	for _, entry := range waiting {
		ids = append(ids, entry.userMessageID)
	}
	removed := waiting[0].s.RemoveMessages(ids)
	waiting[0].s.SetQueuedMessages(0)
	for _, message := range removed {
		s.bus.Publish(events.New(events.MessageRemoved, sessionID, "", map[string]any{"id": message.ID, "reason": "returned_to_composer"}))
		s.bus.Publish(events.New(events.MessageQueued, sessionID, "", map[string]any{"message_id": message.ID, "position": 0}))
	}
	return waiting
}

// WithdrawQueued removes a pending message while holding the same lock that
// hands the queue to a running turn. The caller gets the message as a draft.
func (s *Scheduler) WithdrawQueued(sessionID, messageID string) (events.Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	waiting := s.pending[sessionID]
	index := slices.IndexFunc(waiting, func(entry queuedRun) bool { return entry.userMessageID == messageID })
	if index < 0 {
		return events.Message{}, false
	}
	item := waiting[index].s
	state := item.Snapshot()
	if state.ReadOnlyHistory || state.Origin == "phone" && state.Owner == "phone" {
		return events.Message{}, false
	}
	removed := item.RemoveMessages([]string{messageID})
	if len(removed) == 0 {
		return events.Message{}, false
	}
	waiting = slices.Delete(waiting, index, index+1)
	if len(waiting) == 0 {
		delete(s.pending, sessionID)
	} else {
		s.pending[sessionID] = waiting
	}
	item.SetQueuedMessages(len(waiting))
	if s.unreachable[sessionID] != "" && state.Run.Status == "idle" {
		state.Run.QueuePosition = len(waiting)
		item.SetRun(state.Run)
	}
	s.bus.Publish(events.New(events.MessageRemoved, sessionID, "", map[string]any{"id": messageID, "reason": "queued_withdrawn"}))
	s.bus.Publish(events.New(events.MessageQueued, sessionID, "", map[string]any{"message_id": messageID, "position": 0}))
	return removed[0], true
}

func (s *Scheduler) returnActiveMessage(item *session.Session, runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[item.ID]
	snapshot := item.Snapshot()
	if active == nil || active.runID != runID || active.returned || active.source == "phone" || active.source == "scheduled" || snapshot.Origin == "scheduled" || (snapshot.Role != "" && snapshot.Role != "b") {
		return false
	}
	state := snapshot.Run
	state.Status = "stopping"
	item.SetRun(state)
	s.bus.Publish(events.New(events.RunStopping, item.ID, runID, map[string]any{"reason": "model failure"}))
	item.SetQueuedMessages(1)
	item.SetQueuedMessageIDs([]string{active.userMessageID})
	s.bus.Publish(events.New(events.MessageQueued, item.ID, runID, map[string]any{"message_id": active.userMessageID, "position": 1}))
	removed := item.RemoveMessages([]string{active.userMessageID})
	item.SetQueuedMessages(0)
	item.SetQueuedMessageIDs(nil)
	if len(removed) == 0 {
		return false
	}
	s.bus.Publish(events.New(events.MessageRemoved, item.ID, runID, map[string]any{"id": active.userMessageID, "reason": "returned_to_composer"}))
	s.bus.Publish(events.New(events.MessageQueued, item.ID, runID, map[string]any{"message_id": active.userMessageID, "position": 0}))
	active.returned = true
	return true
}

func (s *Scheduler) takeQueuedAtBoundary(item *session.Session, runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[item.ID]
	if active == nil || active.runID != runID || active.stopReason != "" || s.unreachable[item.ID] != "" {
		return
	}
	s.deliverPendingLocked(item.ID)
}

// ReleaseModel releases only model-unreachable holds after a successful probe.
// A manual Stop hold remains in force until the operator explicitly sends again.
func (s *Scheduler) ReleaseModel(connectionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for sessionID, held := range s.unreachable {
		if held != connectionID {
			continue
		}
		item, ok := s.registry.Loaded(sessionID)
		if !ok || item.IsClosed() {
			delete(s.unreachable, sessionID)
			continue
		}
		if item.ConnectionIDCopy() == connectionID {
			s.releaseModelHoldLocked(item, connectionID)
		}
	}
}

// ModelChanged releases a hold left by a different connection. The waiting
// run, rather than the route change, establishes whether the new model answers.
func (s *Scheduler) ModelChanged(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item, ok := s.registry.Loaded(sessionID); ok {
		s.releaseChangedModelLocked(item)
	}
}

func (s *Scheduler) releaseChangedModelLocked(item *session.Session) {
	if held := s.unreachable[item.ID]; held != "" && held != item.ConnectionIDCopy() {
		s.releaseModelHoldLocked(item, "")
	}
}

func (s *Scheduler) releaseModelHoldLocked(item *session.Session, reachableConnection string) {
	sessionID := item.ID
	ready := len(s.pending[sessionID]) > 0 && s.active[sessionID] == nil && !item.IsRunning() && !item.IsClosed()
	var runID string
	if ready {
		var err error
		runID, err = s.registry.AllocateRunID(s.ids.Load())
		if err != nil {
			log.Printf("reserve resumed run ID: %v", err)
			return
		}
	}
	delete(s.unreachable, sessionID)
	if reachableConnection != "" {
		s.bus.Publish(events.New(events.ModelReachable, sessionID, "", map[string]any{"connection_id": reachableConnection}))
	}
	if !ready {
		return
	}
	next := s.deliverPendingLocked(sessionID)[0]
	next.runID = runID
	if s.admitLocked(item) {
		s.startLocked(next)
		return
	}
	s.queue = append(s.queue, next)
	queueRunState(item, next.runID, len(s.queue))
	s.bus.Publish(events.New(events.RunQueued, sessionID, next.runID, s.queuedDataLocked(item, next.runID, len(s.queue))))
}

// HoldModel records reachability discovered outside a running request, such as
// the initial budget measurement, so submissions wait for the same recovery
// event as an in-run dial failure.
func (s *Scheduler) HoldModel(sessionID, connectionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item, ok := s.registry.Loaded(sessionID); ok && !item.IsClosed() && item.ConnectionIDCopy() == connectionID {
		s.unreachable[sessionID] = connectionID
	}
}
func (s *Scheduler) repositionLocked() {
	for index, entry := range s.queue {
		state := entry.s.Snapshot().Run
		state.QueuePosition = index + 1
		entry.s.SetRun(state)
	}
}
func (s *Scheduler) Stop(sessionID string, all bool) []string {
	return s.stopReason(sessionID, all, "", nil)
}

func (s *Scheduler) StopWithDraft(sessionID string, all bool) ([]string, *events.Message) {
	var draft *events.Message
	stopped := s.stopReason(sessionID, all, "", &draft)
	return stopped, draft
}

// ReturnQueued gives the messages a restart left waiting back to the composer. It is asked for
// by a page that saw an idle chat with messages waiting; by now a run may be delivering them,
// and that run is left alone.
func (s *Scheduler) ReturnQueued(sessionID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[sessionID] != nil || slices.ContainsFunc(s.queue, func(entry queuedRun) bool { return entry.s.ID == sessionID }) {
		return []string{}
	}
	if len(s.returnPendingLocked(sessionID)) == 0 {
		return []string{}
	}
	return []string{sessionID}
}

func (s *Scheduler) StopReason(sessionID, reason string) []string {
	return s.stopReason(sessionID, false, reason, nil)
}

func (s *Scheduler) stopReason(sessionID string, all bool, requestedReason string, draft **events.Message) []string {
	s.mu.Lock()
	stopped := []string{}
	idleAgents := map[string]bool{}
	type waitRun struct {
		id     string
		active *activeRun
		item   *session.Session
		reason string
	}
	waits := []waitRun{}
	var stoppedMail []waitRun
	for id, active := range s.active {
		if all || id == sessionID {
			if draft != nil && active.stopWaiting {
				stopped = append(stopped, id)
				continue
			}
			active.stopWaiting = true
			reason := requestedReason
			if reason == "" {
				reason = s.runner.abortReason(id, active.runID)
			}
			active.stopReason = reason
			s.returnPendingLocked(id)
			item, _ := s.registry.Get(id)
			if item != nil {
				item.MarkStopping()
			}
			s.bus.Publish(events.New(events.RunStopping, id, active.runID, map[string]any{"reason": reason}))
			active.cancel()
			stopped = append(stopped, id)
			waits = append(waits, waitRun{id: id, active: active, item: item, reason: reason})
		}
	}
	kept := s.queue[:0]
	for _, entry := range s.queue {
		if all || entry.s.ID == sessionID {
			if entry.owned != nil {
				entry.owned.done <- OwnedScheduleResult{RunID: entry.runID, Reason: "cron_shutdown"}
				stopped = append(stopped, entry.s.ID)
				continue
			}
			idleAgents[entry.s.Snapshot().AgentID] = true
			s.returnPendingLocked(entry.s.ID)
			reason := requestedReason
			if reason == "" {
				reason = "done"
			}
			s.bus.Publish(events.New(events.RunStopping, entry.s.ID, entry.runID, map[string]any{"reason": reason}))
			if requestedReason == "" {
				for _, message := range entry.s.RemoveMessages([]string{entry.userMessageID}) {
					s.bus.Publish(events.New(events.MessageRemoved, entry.s.ID, entry.runID, map[string]any{"id": message.ID, "reason": "returned_to_composer"}))
					if !all && draft != nil {
						*draft = &message
					}
				}
			}
			entry.s.SetRun(session.RunState{Status: "idle", LastStopReason: reason, LastStopDetail: "stopped before dispatch", LastRunID: entry.runID})
			if entry.agentMail {
				stoppedMail = append(stoppedMail, waitRun{id: entry.runID, item: entry.s, reason: reason})
			}
			s.publishRunStoppedLocked(entry.s.ID, entry.runID, reason, "stopped before dispatch", 0, false, entry.source)
			stopped = append(stopped, entry.s.ID)
		} else {
			kept = append(kept, entry)
		}
	}
	if !all && s.active[sessionID] == nil && len(s.pending[sessionID]) > 0 {
		s.returnPendingLocked(sessionID)
		stopped = append(stopped, sessionID)
	}
	s.queue = kept
	s.repositionLocked()
	for agentID := range idleAgents {
		s.notifyAgentIdleLocked(agentID)
	}
	s.mu.Unlock()
	if s.runEnded != nil {
		for _, entry := range stoppedMail {
			s.runEnded(entry.item, entry.id, entry.reason, "stopped before dispatch")
		}
	}
	finish := func(waiting waitRun) {
		timer := time.NewTimer(cancellationBound)
		select {
		case <-waiting.active.done:
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
			detail := abortDetail(true)
			s.runner.recordAbort(waiting.item, waiting.active.runID, waiting.reason, detail)
			s.forceFinish(waiting.id, waiting.active, detail)
		}
	}
	// The page needs the queued draft immediately. Service shutdown and
	// synchronous callers still wait for cancellation to finish.
	for _, waiting := range waits {
		if draft != nil {
			go finish(waiting)
		} else {
			finish(waiting)
		}
	}
	return stopped
}

func (s *Scheduler) forceFinish(sessionID string, expected *activeRun, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.active[sessionID]
	if active != expected {
		return
	}
	delete(s.active, sessionID)
	s.forgetPausedLocked(sessionID)
	item, _ := s.registry.Get(sessionID)
	if item == nil {
		return
	}
	priorRun := item.Snapshot().Run
	turn := priorRun.Turn
	state := session.RunState{Status: "idle", LastStopReason: active.stopReason, LastStopDetail: detail, LastRunID: active.runID}
	item.SetRun(state)
	s.publishRunStoppedLocked(sessionID, active.runID, active.stopReason, detail, turn, false, active.source, active.modelRetries.Load())
	s.notifyAgentIdleLocked(item.Snapshot().AgentID)
	s.drainLocked()
	s.repositionLocked()
}

func (s *Scheduler) publishRunStoppedLocked(sessionID, runID, reason, detail string, turns int, queueHeld bool, source string, retries ...int32) bool {
	key := sessionID + "\x00" + runID
	if s.stoppedRuns[key] {
		return false
	}
	s.stoppedRuns[key] = true
	data := map[string]any{"run_id": runID, "reason": reason, "terminal_reason": canonicalTerminalReason(reason), "detail": detail, "turns": turns, "queue_held": queueHeld}
	if len(retries) != 0 {
		data["retries"] = int(retries[0])
	}
	if source == "scheduled" {
		data["notification_suppressed"] = true
	}
	// the model CLASS, never the model name, endpoint or connection id.
	// "was this a local model or somebody's API" is the only distinction a
	// diagnostic needs, and it is the only one that can leave.
	if connection := s.runConnectionLocked(sessionID); connection != nil {
		data["model_class"] = "remote"
		if isLoopbackEndpoint(connection.BaseURL) {
			data["model_class"] = "local"
		}
		// item 3cs: words from closed lists, never the name they were read from
		data["model_family"], data["size_band"] = telemetry.ModelFamily(connection.Model), telemetry.ModelSizeBand(connection.Model)
		data["context_band"], data["server_kind"] = telemetry.ContextBand(connection.Context.NCtx), telemetry.ServerKind(connection.Capabilities.Server, connection.Protocol)
	}
	// a reason outside the declared set is DETECTABLE rather than
	// silent. This is at the EMISSION point, which is the one place that can know
	// the product produced it -- a reader cannot tell a new reason from an old
	// one, and (d) forbids making readers stricter anyway.
	//
	// It is a log line and a field, not a refusal: a run that finished is not
	// worth failing over a vocabulary slip, and an operator reading the journal
	// should see the reason AND that nobody declared it.
	if !events.DeclaredStopReason(reason) {
		data["stop_reason_declared"] = false
		log.Printf("run.stopped carried an undeclared reason %q for run %s; add it to events.StopReasons or find what emits it", reason, runID)
	}
	// item 36n (i): where the run could have stopped, counts and percents only
	if s.runner != nil {
		if points, ok := s.runner.stopping.take(sessionID, runID); ok {
			data["stopping_points"] = points.record()
			if reason == "length" && points.advice != nil {
				data["model_advice"] = points.advice
			}
			data["tools_called"] = points.toolsCalledRecord() // item 36s (e)
			if strings.HasPrefix(reason, "aborted_") && points.HelpersKept+points.HelpersCancelled > 0 {
				data["helpers_kept"] = points.HelpersKept
				data["helpers_cancelled"] = points.HelpersCancelled
			}
		}
	}
	if item, ok := s.registry.Get(sessionID); ok {
		item.CardIdentity(data)
	}
	payload := events.WithHuman(events.RunStopped, data)
	delete(payload, "scheduled_answer")
	s.bus.Publish(events.New(events.RunStopped, sessionID, runID, payload))
	return true
}

func (s *Scheduler) runConnectionLocked(sessionID string) *config.Connection {
	item, ok := s.registry.Get(sessionID)
	if !ok {
		return nil
	}
	connectionID := item.Snapshot().ConnectionID
	if connectionID == "" {
		return nil
	}
	for _, connection := range s.cfg().Connections {
		if connection.ID == connectionID {
			return &connection
		}
	}
	return nil
}

// isLoopbackEndpoint is the same question the fetch guard asks, asked once here
// rather than reached for across a package boundary for one string.
func isLoopbackEndpoint(baseURL string) bool {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if host == "" {
		host = baseURL
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return strings.HasPrefix(host, "127.")
}

func canonicalTerminalReason(reason string) string {
	switch reason {
	case "done":
		return "done"
	case "reply_empty_reasoning_shown":
		return "reply-empty-reasoning-shown"
	case "aborted_mid_run", "aborted_mid_tool", "aborted_mid_model", "user_stop", "cancellation_requested":
		return "cancelled-by-operator"
	case "wall_clock", "cron_timeout", "context_exhausted", "context_ceiling":
		return "limit"
	// malformed_turn joins these. s own scan found it
	// LIVE and undeclared -- the model returned finish_reason tool_calls with no
	// calls twice and the run stopped with a reason nothing named, so the
	// accounting called it a harness defect. It is the model s output that was
	// malformed, so it belongs here.
	case "model_error", "model_stream_exhausted", "model_unreachable", "length", "malformed_turn", "announced_action_and_stopped":
		return "model-error"
	case "tool_errors":
		return "tool-errors"
	// these are DECLARED reasons that fell through to
	// "harness-error", which is a wrong answer rather than a missing one. A run
	// that stopped because the model repeated itself, or that could not start
	// because its connection is not runnable, is not a defect in the harness --
	// and calling it one sends anybody reading the accounting looking for a bug
	// that is not there.
	case "cron_shutdown", "app_closed", "app_ended":
		return "application-closed"
	case "cycle", "tasks_stuck":
		return "cycle"
	case "reply_empty":
		return "reply-empty"
	case "connection_not_runnable":
		return "connection-not-runnable"
	case "workspace_not_runnable":
		return "workspace-not-runnable"
	case "skills_disabled":
		return "skills-disabled"
	default:
		return "harness-error"
	}
}

// releaseForCard is called when a run pauses on a card: the run keeps its place
// in active but gives up its model slot, and whatever it was holding back runs
func (s *Scheduler) releaseForCard(sessionID, runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if active := s.active[sessionID]; active == nil || active.runID != runID || s.paused[sessionID] {
		return
	}
	s.paused[sessionID] = true
	s.drainLocked()
	s.repositionLocked()
}

// reacquireAfterCard is called once a card is answered and before the run goes
// on: it takes back a model slot, waiting behind the runs now holding them if
// there is none free. Cancellation (Stop) ends the wait.
func (s *Scheduler) reacquireAfterCard(ctx context.Context, sessionID, runID string) error {
	s.mu.Lock()
	active := s.active[sessionID]
	if active == nil || active.runID != runID || !s.paused[sessionID] {
		s.mu.Unlock()
		return nil
	}
	item, ok := s.registry.Get(sessionID)
	if !ok || (len(s.resuming) == 0 && s.admitLocked(item)) {
		delete(s.paused, sessionID)
		s.mu.Unlock()
		return nil
	}
	waiter := resumeWaiter{sessionID: sessionID, ready: make(chan struct{})}
	s.resuming = append(s.resuming, waiter)
	// cold review: an earlier waiter blocked on another model must not
	// hold this one back when its own model has a free slot.
	s.drainLocked()
	select {
	case <-waiter.ready:
		s.mu.Unlock()
		return nil
	default:
	}
	position := len(s.resuming)
	state := item.Snapshot().Run
	state.Status, state.QueuePosition = "queued", position
	item.SetRun(state)
	data := s.queuedDataLocked(item, active.runID, position)
	data["resuming"] = true
	s.bus.Publish(events.New(events.RunQueued, sessionID, active.runID, data))
	s.mu.Unlock()
	select {
	case <-waiter.ready:
	case <-ctx.Done():
		s.mu.Lock()
		for index, candidate := range s.resuming {
			if candidate.ready == waiter.ready {
				s.resuming = append(s.resuming[:index], s.resuming[index+1:]...)
				break
			}
		}
		s.mu.Unlock()
		return ctx.Err()
	}
	state = item.Snapshot().Run
	state.Status, state.QueuePosition = "running", 0
	item.SetRun(state)
	s.bus.Publish(events.New(events.RunResumed, sessionID, active.runID, map[string]any{"run_id": active.runID}))
	return nil
}

// forgetPausedLocked drops a finished run's pause and any wait to re-acquire.
func (s *Scheduler) forgetPausedLocked(sessionID string) {
	delete(s.paused, sessionID)
	for index, waiter := range s.resuming {
		if waiter.sessionID == sessionID {
			s.resuming = append(s.resuming[:index], s.resuming[index+1:]...)
			break
		}
	}
}

// RunInSession is one run the app would end by closing (item 36r): working, waiting on him for an
// approval or an answer, or compacting. A scheduled run counts; a helper works inside its parent's run.
type RunInSession struct {
	SessionID string
	Label     string
	Working   time.Duration
}

func (s *Scheduler) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.active) > 0
}

func (s *Scheduler) RunsInSession() []RunInSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := make([]RunInSession, 0, len(s.active))
	for id, active := range s.active {
		run := RunInSession{SessionID: id}
		if item, ok := s.registry.Get(id); ok {
			run.Label = item.Snapshot().Label
		}
		if !active.started.IsZero() {
			run.Working = time.Since(active.started)
		}
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].Working > runs[j].Working })
	return runs
}

// HoldForRestart reserves an idle scheduler for a portable update. Submissions
// arriving during the handoff are still journaled and queued for the next start.
func (s *Scheduler) HoldForRestart() (release func(), idle bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.active) != 0 || s.restarting {
		return nil, false
	}
	s.restarting = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.restarting = false
		s.drainLocked()
		s.repositionLocked()
	}, true
}

// EndForAppClose stops every run, working or queued, with reason app_closed, and returns once
// each has written its record (bounded by the cancellation bound).
func (s *Scheduler) EndForAppClose() []string {
	return s.stopReason("", true, "app_closed", nil)
}

func (s *Scheduler) Active(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[sessionID]
	if ok {
		return true
	}
	for _, q := range s.queue {
		if q.s.ID == sessionID {
			return true
		}
	}
	return false
}
