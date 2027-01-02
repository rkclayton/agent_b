package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"harness/internal/capture"
	"harness/internal/config"
	contextmgr "harness/internal/context"
	"harness/internal/cron"
	"harness/internal/delivery"
	"harness/internal/events"
	failures "harness/internal/failure"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

type runState struct {
	points                                    stoppingPoints // item 36n (i)
	releaseModel                              func()
	r                                         *Runner
	ctx                                       context.Context
	s                                         *session.Session
	runID                                     string
	runCfg                                    config.RunConfig
	produced                                  map[string]delivery.Source
	deliveryAnswer                            string
	publishFinalBudget                        bool
	turn                                      int
	answeredThisRun                           bool
	offeredTitle                              bool
	emptyReplyTaskNudges                      int
	usedTool, remindedAfterEmpty              bool
	lastTasksForEmptyReply                    []events.TaskItem
	lastNudgedOpenTasks                       []events.TaskItem
	startTasks                                []events.TaskItem // item 3c9: the list as the run found it; carried-over tasks are not reminded
	attachmentsAsTextTurn                     int
	sentImages                                []events.Attachment
	refusedImages                             map[pictureKey]string
	accountingRepairTried, templateRetryTried bool
	countedRetryTurn                          int

	compacted, recheckSummary bool
	compactionBefore          int
	recovery                  runRecovery
	processEvidence           map[string]string
	processTerminal           map[string]bool
	processOrder              []string
	showRecovery              bool
	guardLines                []string
	projectHints              map[string]bool
	guards                    *runGuards
	currentReasoning          map[string]bool
	connection                *config.Connection
	windowSource              string
	requestedWindow           int
	contextStop               func(int, string) (string, string, int)
	client                    *llm.Client
	enabled                   map[string]bool
	request                   llm.Request
	filing                    []contextmgr.Filing
	budget                    events.Budget
	requestEvent              events.Event
	response                  llm.Response
	callErr                   error
	partial                   string
	answerBegan               bool
	callCtx                   context.Context
	answerStarted             time.Time
	// item 34x: the first streamed token and the end of the call, so the time
	// the model spent generating is known apart from waiting and prefill.
	firstToken, answerEnded              time.Time
	outputTiming                         modelOutputTiming
	firstOutput                          time.Time // item 35u: the first streamed delta of any kind but progress
	capacityWaits                        int       // item 345: waits behind another chat on a busy server
	modelRetries                         *atomic.Int32
	speed                                helperSpeed // item 357
	toolCalls, durableToolCalls          []events.ToolCall
	interruptedChecked                   bool
	toolArgumentMS                       map[string]int
	assistant                            events.Message
	results                              []runToolResult
	helpers                              []*helperDelivery
	helperWake                           chan struct{}
	helperNotes                          []string
	hooks                                []config.Hook
	toolNames                            []string
	capabilities                         effectiveRequestCapabilities
	schemas                              []any
	body                                 map[string]any
	system                               string
	skillIndex                           string
	ownedSchedule                        bool
	occurrence                           *cron.Occurrence
	scheduled                            bool
	schemaReferences                     map[string]map[string]any
	budgetErr                            error
	budgetBusy                           bool
	pinReady, flightReady, deliveryReady bool
	shellReady, fileReady, budgetReady   bool
}

type runToolResult struct {
	existed         bool
	attachments     []events.Attachment
	call            events.ToolCall
	durableCall     events.ToolCall
	args            map[string]any
	argErr          error
	failureClass    string
	content         string
	afterContent    string
	ok              bool
	operatorContext bool
	category        string
	untrusted       bool
	metadata        map[string]any
	ms              int64
}

func (r *Runner) runInPhases(ctx context.Context, s *session.Session, runID string, modelRetries *atomic.Int32) (reason string, detail string, turns int) {
	x := &runState{r: r, ctx: ctx, s: s, runID: runID, startTasks: s.TaskItems(), publishFinalBudget: true, modelRetries: modelRetries, hooks: append([]config.Hook(nil), r.cfg().Hooks...)}
	defer func() {
		r.runHooks(context.Background(), s, runID, x.hooks, hookInput{event: "run_end", stopReason: reason})
	}()
	defer x.cleanupPin()
	defer func() {
		if x.releaseModel != nil {
			x.releaseModel()
		}
	}()
	defer x.cleanupFlight()
	defer func() { x.cleanupDelivery(&reason, &detail, turns) }()
	defer x.cleanupShellGrants()
	defer func() { x.cleanupRunProcesses(reason) }()
	defer func() {
		if s.ParentSessionID == "" {
			x.r.stopping.keep(s.ID, runID, x.points)
		}
	}()
	defer x.cleanupFileGrant()
	defer x.cleanupFinalBudget()
	defer func() {
		if len(x.helpers) > 0 {
			x.deliverHelpers(true)
		}
	}()
	if outcome := x.start(); outcome.stop {
		return outcome.reason, outcome.detail, outcome.turns
	}
	for {
		restart := false
		for _, phase := range []func() runOutcome{x.turnBoundary, x.buildRequest, x.fitWindow, x.callModel, x.readAnswer, x.finishOrRunTools, x.endTurn} {
			outcome := phase()
			if outcome.stop {
				return outcome.reason, outcome.detail, outcome.turns
			}
			if outcome.again {
				restart = true
				break
			}
		}
		if restart {
			continue
		}
	}
}

type runOutcome struct {
	again, stop    bool
	reason, detail string
	turns          int
}

var runGoOnOutcome = runOutcome{}
var runAgainOutcome = runOutcome{again: true}

// runStopReasons are the reasons this package's x.stop calls name (item 2wm). The stop-reason
// test reads them here and refuses an x.stop("…") whose reason is not in the table. Reasons
// that arrive computed — the aborted_mid_ ones from contextStop, the reply_empty
// ones, announced_action_and_stopped — the test reads from their own returns.
var runStopReasons = []string{"aborted_mid_run", "workspace_not_runnable", "connection_not_runnable", "skills_disabled", "done", "model_unreachable", "model_error", "model_stream_exhausted", "context_exhausted", "length", "malformed_turn", "cycle", "tasks_stuck"}

func (x *runState) stop(reason, detail string, turns int) runOutcome {
	return runOutcome{stop: true, reason: reason, detail: detail, turns: turns}
}

func (x *runState) start() runOutcome {
	r := x.r
	messages := x.s.RunMessages()
	r.restoreOutputText(x.s, messages)
	x.ownedSchedule = x.s.OwnedSchedule()
	if x.ownedSchedule {
		x.occurrence = cron.CurrentOccurrence(x.ctx)
	}
	x.scheduled = session.IsScheduledRun(x.ctx)
	skillsDisabled := r.skillsDisabled(x.ctx, x.s)
	x.ctx = context.WithValue(x.ctx, skillAccessKey{}, skillsDisabled)
	if skillsDisabled && x.scheduled && x.s.ScheduledSkillsRequired() {
		return x.stop("skills_disabled", config.SkillsDisabledMessage, 0)
	}

	workspaceOK, workspaceReason, workspaceChanged := x.s.EnsureWorkspace()
	if workspaceChanged {
		snapshot := x.s.Snapshot()
		r.bus.Publish(events.New(events.SessionUpdated, x.s.ID, x.runID, map[string]any{
			"session_id": x.s.ID, "workspace_missing": snapshot.WorkspaceMissing,
			"runnable": snapshot.Runnable, "not_runnable_reason": snapshot.NotRunnableReason,
		}))
	}
	if !workspaceOK {
		return x.stop("workspace_not_runnable", workspaceReason, 0)
	}
	if refused := x.admitAgentMail(messages); refused.stop {
		return refused
	}
	x.s.ResetRunTouches()
	instructions, initialized, err := x.s.PrepareProject()
	if err != nil {
		return x.stop("workspace_not_runnable", "Could not load the selected folder's context: "+err.Error(), 0)
	}
	if initialized {
		snapshot := x.s.Snapshot()
		r.bus.Publish(events.New(events.SessionUpdated, x.s.ID, x.runID, map[string]any{
			"project_content": instructions.Block, "project_files": instructions.Files,
			"project_notes": instructions.Notes, "project_roots": snapshot.ProjectRoots,
			"memory_path": snapshot.MemoryPath, "memory_content": snapshot.MemoryContent,
		}))
		if len(instructions.Files) != 0 {
			r.bus.Publish(events.New(events.ProjectInstructions, x.s.ID, x.runID, map[string]any{
				"block": instructions.Block, "files": instructions.Files, "tokens": instructions.Tokens, "notes": instructions.Notes,
			}))
		}
	}
	// Pin the message this run is answering before anything can compact. From
	// here to the end of the history is the task, and it is never summarised,
	// elided or superseded away.
	x.s.SetRunPin(session.RunPinFromTail(messages))
	x.recovery = openRecovery(x.s)
	wasActive := x.recovery.active()
	x.recovery.begin(x.s.RunPin(), x.runID)
	if wasActive && !x.recovery.active() {
		x.saveRecovery()
	}
	x.recovery.compactionResults(x.s)
	x.showRecovery = x.recovery.needsRecovery() || x.recovery.resume && x.recovery.active()
	x.pinReady = true
	r.beginFlight(x.s.ID, x.runID)
	x.flightReady = true
	log.Printf("tool identity: current user session=%s run=%s", x.s.ID, x.runID)
	x.runCfg = r.cfg().Run
	x.contextStop = func(turn int, fallback string) (string, string, int) {
		x.deliverHelpers(true)
		return r.stopped(x.s, x.runID, turn, fallback, x.points)
	}
	x.produced = map[string]delivery.Source{}
	x.deliveryReady = true
	x.shellReady = true
	x.fileReady = true
	var ok bool
	x.connection, ok = r.currentConnection(x.s)
	if !ok {
		return x.stop("connection_not_runnable", "connection "+x.s.ConnectionID+" no longer exists", 0)
	}
	var windowErr error
	if r.managedModel != nil {
		x.releaseModel, windowErr = r.managedModel(x.ctx, x.connection, x.s.ID, x.runID)
		if windowErr != nil {
			return x.stop("model_unreachable", "Model did not start", 0)
		}
	}
	x.connection, x.windowSource, windowErr = r.resolveContextWindow(x.ctx, x.connection)
	if windowErr != nil {
		return x.stop("connection_not_runnable", windowErr.Error(), 0)
	}
	if block, counts, changed := x.s.RefreshProjectWindow(x.connection.Context.NCtx); changed {
		r.bus.Publish(events.New(events.ProjectInstructions, x.s.ID, x.runID, map[string]any{"block": block, "files": x.s.Snapshot().ProjectFiles, "tokens": counts, "refreshed": true}))
	}
	snapshot := x.s.Snapshot()
	if !snapshot.Runnable {
		return x.stop("connection_not_runnable", snapshot.NotRunnableReason, 0)
	}
	if !x.scheduled || !x.s.ScheduledSkillsRequired() {
		x.skillIndex = r.skillIndex(x.s, skillsDisabled)
	}
	x.budgetReady = true
	x.turn = 0
	x.answeredThisRun = false
	x.accountingRepairTried = false
	x.templateRetryTried = false
	x.guards = newRunGuards(x.runCfg.CycleWindow).withLoopKey(x.r.tools.LoopKey)
	x.currentReasoning = map[string]bool{}
	// While the chat stays open its history still shows what failed.
	if x.s.FirstRunHere() {
		x.journalRecovery()
	}
	// After handing off unfinished work, keep this run's evidence separately.
	if x.showRecovery && !x.recovery.resume && x.recovery.Task != x.s.RunPin() {
		x.recovery = runRecovery{Version: 1, Task: x.s.RunPin()}
		x.saveRecovery()
	}
	return runGoOnOutcome
}
func (x *runState) turnBoundary() runOutcome {
	r := x.r
	var ok bool
	var windowErr error
	if x.ctx.Err() != nil {
		return x.stop(x.contextStop(x.turn, "cancellation requested"))
	}
	x.deliverHelpers(false)
	if helper := helperDeliveryFrom(x.ctx); x.s.Role == "e" && helper != nil {
		select {
		case instruction := <-helper.instruction:
			message, _ := r.makeMessage(x.ctx, x.connection, "user", "Updated task from the parent:\n"+instruction, "history", x.turn)
			x.s.Append(message)
			r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": message}))
		default:
		}
	}
	if r.takeQueued != nil {
		r.takeQueued(x.s, x.runID)
	}
	x.turn++
	binding := x.s.Snapshot()
	connectionID := binding.ConnectionID
	x.connection, ok = r.connection(connectionID)
	if !ok {
		return x.stop("connection_not_runnable", "connection "+connectionID+" no longer exists", x.turn-1)
	}
	x.requestedWindow = x.connection.Context.NCtx
	x.connection, x.windowSource, windowErr = r.resolveContextWindow(x.ctx, x.connection)
	if windowErr != nil {
		return x.stop("connection_not_runnable", windowErr.Error(), x.turn-1)
	}
	localConnection := *x.connection
	settings := r.cfg()
	profile, found := settings.AgentByOwnerID(binding.OwnerID)
	if !config.ValidAgentOwnerID(binding.OwnerID) {
		profile, found = settings.Agent(binding.AgentID)
	}
	if found {
		localConnection = connectionWithProfileThinking(localConnection, *profile)
	}
	localConnection = connectionWithChatThinking(localConnection, x.s.Thinking())
	x.connection = &localConnection
	// 2wb: the turn whose server refused an attached part sends it as text, that turn only.
	if x.attachmentsAsTextTurn == x.turn {
		x.connection.AttachmentHandling = "extract"
	}
	// An invalid durable tool call is a history-shape problem, not an
	// accounting endpoint failure. Repair it before any template or tokenizer
	// request so the one accounting degrade boundary never has to leak an
	// endpoint error merely to trigger history repair.
	if !x.accountingRepairTried && r.repairMalformedToolCall(x.ctx, x.s, x.runID, x.connection, x.currentReasoning) {
		x.accountingRepairTried = true
		x.turn--
		return runAgainOutcome
	}
	x.client = llm.New(x.connection)
	state := x.s.Snapshot().Run
	state.Turn = x.turn
	x.s.SetRun(state)
	x.s.RefreshImageCapability(settings, x.connection)
	x.capabilities = r.effectiveRequestCapabilities(x.ctx, x.s, x.connection, settings, x.scheduled, x.occurrence != nil)
	x.enabled, x.toolNames = x.capabilities.enabled, x.capabilities.names
	x.schemas, x.schemaReferences = x.capabilities.schemas, x.capabilities.references
	x.points.offered(x.toolNames)
	x.system = ""
	x.budgetBusy = false
	// the trust flag is per TURN, so it clears here. A note is
	// suspect because of what was in the turn that wrote it, not because of
	// something three turns ago.
	x.s.BeginTurnTrust()
	return runGoOnOutcome
}
func (x *runState) buildRequest() runOutcome {
	r := x.r
	r.stage(x.s, x.runID, x.turn, "assemble", func() {
		records := x.s.RunMessages()
		facts := x.capabilities.EffectiveRequestFacts
		currentDate := facts.At.Format(time.DateOnly)
		render := func(project, skills string, layers ...string) string {
			return r.prompt.renderRequestParts(facts, true, x.connection, x.s, x.toolNames, project, skills, layers...)
		}
		skills := x.skillIndex
		systemBase := render("", "")
		systemProject := render(x.s.ProjectBlock, "")
		systemSkills := render(x.s.ProjectBlock, skills)
		workspaceMemory := x.s.WorkspaceMemory()
		systemWorkspaceMemory := render(x.s.ProjectBlock, skills, workspaceMemory, "")
		x.system = render(x.s.ProjectBlock, skills, workspaceMemory, x.s.AgentMemory())
		withoutToolSystems := r.withoutToolSystems(x.connection, x.s, x.enabled, workspaceMemory, &facts)
		allSchemas := r.tools.AllSchemas(x.connection.Context.NCtx)
		guidance := x.capabilities.guidance
		if x.scheduled {
			allSchemas = tools.CompactSchemaMap(allSchemas, x.schemas)
		}
		if guidance != "" {
			guidance = "\n\n" + guidance
			systemBase += guidance
			systemProject += guidance
			systemSkills += guidance
			systemWorkspaceMemory += guidance
			x.system += guidance
			for name, system := range withoutToolSystems {
				withoutToolSystems[name] = system + guidance
			}
		}
		x.system, x.budgetErr = r.withRecordDirectory(x.system, x.s)
		if x.budgetErr != nil {
			return
		}
		messages := []llm.Message{}
		requestRecords := make([]events.Message, 0, len(records))
		x.sentImages = x.sentImages[:0]
		current := runningTurnIDs(records, x.s.RunPin())
		// item 35b: an abort record is sent where it was journaled, after what the
		// stopped request had already sent, never ahead of it
		for _, message := range records {
			if strings.HasPrefix(message.PromptCalendar, "Recorded local date: "+currentDate) ||
				strings.HasPrefix(message.PromptCalendar, "Current date: "+currentDate) {
				message.PromptCalendar = ""
			}
			if message.PromptCalendar != "" {
				calendar := strings.Replace(message.PromptCalendar, "Current date:", "Recorded local date:", 1)
				messages = append(messages, llm.Message{Role: llm.RoleHarness, Content: calendar})
				requestRecords = append(requestRecords, events.Message{Role: llm.RoleHarness, Category: "history", Content: calendar})
				message.PromptCalendar = ""
			}
			if isHarnessAbortRecord(message) {
				message = abortRequestSummary(message)
			}
			message = r.revalidateRecall(x.ctx, x.s, message)
			if current[message.ID] && len(x.refusedImages) > 0 {
				message.Attachments = append([]events.Attachment(nil), message.Attachments...)
				for i, file := range message.Attachments {
					if fallback := x.refusedImages[x.pictureKey(file)]; fallback != "" {
						message.Attachments[i].Outcome = fallback
					}
				}
			}
			converted := requestMessageAt(x.connection, x.s, message, current[message.ID], &x.sentImages)
			if message.Category == contextmgr.RefreshedRead {
				message.Category = "history"
				if message.Role == "tool" {
					message.Category = "files"
				}
			}
			if preserveReasoning(x.connection) {
				converted.ReasoningContent = message.Reasoning
			}
			messages = append(messages, converted)
			requestRecords = append(requestRecords, message)
		}
		// Normalize request-only notes and their accounting records together.
		conversation, repairedRecords, _ := prepareRequestHistory(messages, requestRecords)
		if x.connection.Capabilities.ApplyTemplate {
			// Local templates can require all instruction roles before the conversation.
			conversation, repairedRecords = templateHistory(conversation, repairedRecords)
		}
		messages, x.budgetErr = llm.BuildMessageList(x.system, conversation)
		requestRecords = repairedRecords
		if x.budgetErr != nil {
			return
		}

		x.request = llm.Request{Messages: messages, Tools: x.schemas, ToolChoice: "auto", Thinking: x.connection.Reasoning.Enabled}
		x.filing = contextmgr.FilingBatch(requestRecords, x.connection.Context.NCtx)
		x.budget, x.budgetErr = r.budget.MeasureWithBusy(x.ctx, x.connection, x.s, x.capabilities.accounting, budgetInput{SystemBase: systemBase, SystemProject: systemProject, SystemSkills: systemSkills, SystemWorkspaceMemory: systemWorkspaceMemory, System: x.system, WithoutToolSystems: withoutToolSystems, Schemas: x.schemas, AllSchemas: allSchemas, Messages: messages[1:], Records: requestRecords}, false, func(err error) {
			x.budgetBusy = true
			r.bus.Publish(events.New(events.ModelBusy, x.s.ID, x.runID, map[string]any{"host": modelHost(x.connection), "kind": "busy", "detail": err.Error()}))
		})
		if x.budgetErr != nil {
			return
		}
		guardUsed := guardedPromptTokens(x.budget)
		x.request.MaxTokens = requestTokenLimit(x.budget, guardUsed)
		diagnosticRequest := x.request
		diagnosticRequest.Messages = diagnosticMessages(x.request.Messages)
		x.body = llm.BuildRequest(x.connection, diagnosticRequest, true)
		r.bus.Publish(events.New(events.BudgetEvent, x.s.ID, x.runID, x.budget))
		data := map[string]any{"turn": x.turn, "message_count": len(messages), "tool_count": len(x.schemas), "params": requestParams(x.connection, x.request.MaxTokens), "est_prompt_tokens": x.budget.UsedEst, "estimated": x.budget.Estimated}
		// what the flight recorder's invoke_agent span names, with
		// no text: the template's hash, the model's file name, the tools offered.
		data["connection_kind"], data["model_file"], data["n_ctx"] = connectionKind(x.connection), filepath.Base(filepath.ToSlash(x.connection.Model)), x.budget.NCtx
		if x.windowSource == "verified per-request window" {
			data["requested_window"], data["window_source"], data["guarded_prompt_tokens"], data["output_reserve"] = x.requestedWindow, x.windowSource, guardUsed, x.budget.Reserve
		}
		data["prompt_hash"], data["tools_offered"] = shortHash(systemBase), x.toolNames
		x.requestEvent = events.New(events.ModelRequest, x.s.ID, x.runID, data)
		x.requestEvent.Body = x.body
		r.promptViews.remember(x.s, r.inspection(x.s.PromptPreviewCopy(), x.connection, x.capabilities,
			x.system, strings.TrimSpace(guidance), skills, x.budget, "last_assembled", r.skillsDisabled(x.ctx, x.s)))
	})
	if x.budgetBusy && x.budgetErr == nil {
		r.bus.Publish(events.New(events.ModelReachable, x.s.ID, x.runID, map[string]any{"connection_id": x.connection.ID}))
	}
	if x.budgetErr != nil {
		if x.ctx.Err() != nil {
			return x.stop(x.contextStop(x.turn-1, "budget accounting canceled"))
		}
		r.operationalError(x.s, x.runID, "budget", x.budgetErr)
		if !x.accountingRepairTried && r.repairMalformedToolCall(x.ctx, x.s, x.runID, x.connection, x.currentReasoning) {
			x.accountingRepairTried = true
			x.turn--
			return runAgainOutcome
		}
		// rule 2: a refused template is repaired and tried once more;
		// only a second refusal stops the run, with its reason. The list is
		// normalised on every assembly, so the retry reassembles it.
		if !x.templateRetryTried && templateRefused(x.budgetErr) {
			x.templateRetryTried = true
			x.turn--
			return runAgainOutcome
		}
		if r.publishModelUnreachable(x.s, x.runID, x.connection, x.budgetErr) {
			x.publishFinalBudget = false
			return x.stop("model_unreachable", x.budgetErr.Error(), x.turn-1)
		}
		return x.stop("model_error", "budget accounting: "+x.budgetErr.Error(), x.turn-1)
	}
	return runGoOnOutcome
}

func (x *runState) fitWindow() runOutcome {
	used := guardedPromptTokens(x.budget)
	exhausted := func(detail string) runOutcome {
		if x.windowSource == "verified per-request window" {
			detail = strings.TrimRight(detail, ".") + ". Shorten the message or choose a model with more context."
		}
		return x.stop("context_exhausted", detail, x.turn-1)
	}
	noProgress := x.compactionBefore > 0 && used >= x.compactionBefore
	if noProgress && x.request.MaxTokens <= 0 {
		return exhausted(fmt.Sprintf("Compaction did not reduce the %d-token prompt enough for the %d-token window", used, x.budget.NCtx))
	}
	if x.recheckSummary && !noProgress {
		if x.trimAfterSummary() {
			x.compactionBefore = used
			x.turn--
			return runAgainOutcome
		}
		x.recheckSummary = false
		if guardedPromptTokens(x.budget) >= x.budget.NCtx {
			return exhausted("fixed and retained messages exceed the model window after compaction")
		}
	} else if !noProgress {
		// item 36s (b): one rule at every window. The one rule's "does not fit" stop was acted on only
		// when the prompt left no room in the whole window, so at 16,384 a fixed prompt over the
		// ceiling was still sent; it stops here, before any request, with the same sentence.
		if fixed := fixedContextTokens(x.budget); x.budget.Ceiling > 0 && fixed >= x.budget.Ceiling {
			return exhausted(fmt.Sprintf("fixed prompt is %d tokens and does not fit the %d-token window", fixed, x.budget.Ceiling))
		}
		result := x.compactBeforeRequest()
		if result.Stop != "" && !(result.Changed && x.recheckSummary) && x.request.MaxTokens <= 0 {
			return exhausted(result.Stop)
		}
		if result.Changed {
			x.compacted = true
			x.compactionBefore = used
			x.turn--
			return runAgainOutcome
		}
	}
	if x.budget.NCtx > 0 && x.request.MaxTokens <= 0 {
		return exhausted(fmt.Sprintf("the estimated prompt needs %d tokens in a %d-token window", used, x.budget.NCtx))
	}
	x.recordPromptPrefix()
	x.compacted, x.recheckSummary, x.compactionBefore = false, false, 0
	x.r.bus.Publish(x.requestEvent)
	x.r.budget.MarkRequest(x.s.ID, x.budget.UsedEst)
	return runGoOnOutcome
}

func (x *runState) callModel() runOutcome {
	return x.callModelStep()
}

func (x *runState) callModelStep() runOutcome {
	r := x.r
	if r.scheduler != nil && x.s.ParentSessionID != "" {
		release, err := x.reserveHelperModel()
		if err != nil {
			return x.stop(x.contextStop(x.turn, "waiting for a model slot canceled"))
		}
		defer release()
	}
	x.response = llm.Response{}
	x.callErr = nil
	x.partial = ""
	x.answerBegan, x.firstToken, x.firstOutput = false, time.Time{}, time.Time{}
	type argumentStream struct {
		bytes, runes int
		first, last  time.Time
		id           string
	}
	arguments := make(map[int]argumentStream)
	var partialText strings.Builder
	x.toolArgumentMS = nil
	var streamBusy atomic.Bool
	// a ceiling on ONE answer, never on a run or a chat. Zero,
	// which is what every existing configuration carries, means no ceiling.
	x.callCtx = x.ctx
	x.answerStarted = time.Now()
	if ceiling := answerCeiling(x.connection); ceiling > 0 {
		var cancelAnswer context.CancelFunc
		x.callCtx, cancelAnswer = context.WithTimeout(x.ctx, ceiling)
		defer cancelAnswer()
	}
	attemptCtx := x.callCtx
	cancelStreamRecovery := func() {}
	defer func() { cancelStreamRecovery() }()
	var streamFailure *llm.StreamFailure
	originalMessages := x.request.Messages
	attempts := 0
	r.stage(x.s, x.runID, x.turn, "call_model", func() {
		for attempt := 0; ; attempt++ {
			if err := attemptCtx.Err(); err != nil {
				x.callErr = err
				break
			}
			attempts++
			statusCtx, stopStatus := context.WithCancel(attemptCtx)
			x.outputTiming = modelOutputTiming{started: time.Now()}
			x.helperAnswerBegins()
			x.response, x.callErr = x.client.ChatStreamStatus(attemptCtx, x.request, func(delta llm.Delta) {
				if attemptCtx.Err() != nil {
					return
				}
				stopStatus()
				x.outputTiming.observe(delta)
				if delta.Kind != "progress" {
					if !x.answerBegan {
						x.firstOutput = time.Now()
					}
					x.answerBegan = true
					if x.firstToken.IsZero() && delta.Text != "" {
						x.firstToken = time.Now()
					}
				}
				r.addFlightDelta(x.s.ID, x.runID, delta)
				if delta.Kind != "progress" {
					x.helperDelta(delta.Text, time.Now())
				}
				if delta.Kind == "progress" {
					r.bus.Publish(events.New(events.ModelProgress, x.s.ID, x.runID, map[string]any{"turn": x.turn, "total": delta.Total, "cache": delta.Cache, "processed": delta.Processed}))
					return
				}
				if delta.Kind == "content" {
					partialText.WriteString(delta.Text)
					x.partial = partialText.String()
					x.s.UpdatePartial(x.partial)
				}
				data := map[string]any{"turn": x.turn, "kind": delta.Kind, "index": delta.Index, "text": durableModelDeltaText(delta.Kind, delta.Text)}
				if x.ownedSchedule && (delta.Kind == "content" || delta.Kind == "reasoning") {
					data["text"] = ""
				}
				if delta.Kind == "tool_call" {
					call := arguments[delta.Index]
					call.last = time.Now()
					if call.first.IsZero() {
						call.first = call.last
					}
					if delta.CallID != "" {
						call.id = delta.CallID
					}
					call.bytes += len(delta.Text)
					call.runes += utf8.RuneCountInString(delta.Text)
					arguments[delta.Index] = call
					data["call_id"], data["name"] = delta.CallID, delta.Name
					data["argument_bytes"] = call.bytes
					data["argument_tokens"] = int(math.Ceil(float64(call.runes) / 3.6))
				}
				r.bus.Publish(events.New(events.ModelDelta, x.s.ID, x.runID, data))
				if delta.Kind == "content" {
					x.offerTitle(delta.Text)
				}
			}, func() {
				streamBusy.Store(true)
				kind := x.connection.Capabilities.Server
				if kind == "" {
					kind = "unknown"
				}
				r.bus.Publish(events.New(events.ModelBusy, x.s.ID, x.runID, map[string]any{"host": modelHost(x.connection), "kind": "waiting", "detail": "connected; waiting for model response"}))
				// item 38f: each change the watcher sees is one journaled event naming the server
				// kind, the endpoint that answered, its state and when it was heard
				var last modelLoad
				waited := time.Now()
				go watchConnectionModelLoading(statusCtx, x.client, x.connection, 5*time.Second, func(load modelLoad) {
					if statusCtx.Err() != nil || load == last {
						return
					}
					last = load
					busyKind, detail := "waiting", "connected; waiting for model response"
					if load.State == "loading" {
						busyKind, detail = "loading", "loading model"
					}
					// the endpoint that answered names the server better than an unprobed record
					named := map[string]string{"models_status": "llama.cpp router", "running": "llama-swap", "health": "llama.cpp", "": kind}[load.Signal]
					r.bus.Publish(events.New(events.ModelBusy, x.s.ID, x.runID, map[string]any{"host": modelHost(x.connection), "detail": detail,
						"kind": busyKind, "server_kind": named, "signal": load.Signal, "state": load.State, "heard_at": time.Now().UTC().Format(time.RFC3339), "elapsed_ms": time.Since(waited).Milliseconds()}))
				})
			})
			x.answerEnded = time.Now()
			stopStatus()
			if x.callErr == nil {
				if malformed := llm.MissingOfferedCall(x.response, x.enabled); malformed != nil {
					x.callErr = malformed
				}
			}
			failure := llm.StreamFailureOf(x.callErr)
			if failure != nil {
				log.Printf("model stream: %s", failure.Diagnostic(attempts))
				if f := failure.CallFault; f != nil {
					x.recordCallFault(f, attempts)
				}
				if failure.Transient() {
					if streamFailure == nil {
						if timeout := time.Duration(x.connection.RequestTimeoutS) * time.Second; timeout > 0 {
							attemptCtx, cancelStreamRecovery = context.WithDeadline(x.callCtx, x.answerStarted.Add(timeout))
						}
					}
					streamFailure = failure
				}
			}
			if err := attemptCtx.Err(); err != nil {
				x.callErr = err
				break
			}
			// item 345 check 3: a busy server's explicit refusal of a request it had
			// not accepted, while another chat's run holds the same connection,
			// waits behind that run (visible, cancellable, bounded) and is sent again
			if streamFailure == nil && x.callErr != nil && !x.answerBegan && x.capacityWaits < capacityWaits &&
				r.connectionWaiter != nil && modelFailureClass(x.callErr) == failureCapacity {
				r.bus.Publish(events.New(events.ModelBusy, x.s.ID, x.runID, map[string]any{"host": modelHost(x.connection), "kind": "queued", "detail": "waiting for model · busy with another chat"}))
				if r.connectionWaiter(x.callCtx, x.s.ID, x.connection.ID, capacityWaitLimit) {
					if x.callCtx.Err() != nil {
						x.callErr = x.callCtx.Err()
						return
					}
					x.capacityWaits++
					r.bus.Publish(events.New(events.ModelRetry, x.s.ID, x.runID, map[string]any{"turn": x.turn, "reason": "model_connection", "class": failureCapacity, "attempt": x.capacityWaits + 1, "max_attempts": capacityWaits + 1, "partial": false, "delay_ms": 0}))
					x.partial, x.firstToken = "", time.Time{}
					x.s.UpdatePartial("")
					clear(arguments)
					attempt--
					continue
				}
			}
			kind := llm.TransportKindOf(x.callErr)
			tries := len(r.modelRetryDelays) + 1
			if streamFailure.Transient() {
				tries = min(tries, 3)
			}
			// Tools dispatch only after a complete response. Broken streamed calls
			// have not reached dispatch, so resending cannot run a tool twice.
			if x.callErr == nil || (x.answerBegan && !failure.Transient()) || attempt+1 >= tries ||
				(streamFailure.Transient() && attempts >= tries) || !retryableModelCall(x.callErr) {
				break
			}
			// A reply consisting only of unoffered calls retries before per-call
			// feedback. Give the helper the refusal on that same retry.
			if x.s.ParentSessionID != "" && failure != nil && failure.CallFault != nil && failure.CallFault.Fault == "unoffered" {
				line := "The requested tool is outside this helper's plan."
				if failure.CallFault.Name == "talk_to_agent" {
					line = "talk_to_agent: name was not offered to this helper."
				}
				x.request.Messages = append(originalMessages[:len(originalMessages):len(originalMessages)], llm.Message{Role: llm.RoleDeveloper, Content: line}, llm.Message{Role: llm.RoleDeveloper, Content: llm.ContinueNote})
			}
			next := attempt + 2
			if streamFailure.Transient() {
				next = attempts + 1
			}
			if x.modelRetries != nil {
				x.modelRetries.Add(1)
			}
			reason := string(kind)
			if reason == "" {
				reason = "server_unavailable"
			}
			detail := fmt.Sprintf("model unreachable · trying again · try %d of %d", next, tries)
			if failure.Transient() {
				reason = string(failure.Kind)
				cause := "empty stream"
				if failure.Kind == llm.StreamInterrupted {
					cause = "stream interrupted"
				} else if failure.Kind == llm.StreamIncompleteCall {
					cause = "incomplete tool call"
				}
				detail = fmt.Sprintf("%s · retrying (%d/%d)", cause, next, tries)
			}
			retryData := map[string]any{"turn": x.turn, "reason": "model_connection", "class": reason, "attempt": next, "max_attempts": tries, "partial": x.answerBegan, "delay_ms": r.modelRetryDelays[attempt].Milliseconds()}
			// item 381: what ended the attempt, and how long it waited with nothing back
			retryEvent := events.New(events.ModelRetry, x.s.ID, x.runID, retryData)
			var transport *llm.TransportError
			if errors.As(x.callErr, &transport) {
				code := failures.Code(transport.Err)
				retryData["local_cause"] = code
				if code == "unknown" {
					retryData["error_type"] = fmt.Sprintf("%T", transport.Err)
				} else {
					detail = fmt.Sprintf("Model connection: %s · retrying (%d/%d)", failures.Lookup(code).Reason, next, tries)
				}
				idle := transport.IdleMS
				retryEvent.RetryIdleMS = &idle
				retryData["cause"], retryData["waited_ms"], retryData["first_byte_wait_s"] = transport.Cause(), transport.WaitMS, transport.WaitMS/1000
				retryData["reused_connection"], retryData["idle_s"] = transport.Reused, transport.IdleMS/1000
			}
			if status, _ := serverRefusal(x.callErr); status > 0 {
				retryData["status"] = status // item 38g
			}
			r.bus.Publish(retryEvent)
			r.bus.Publish(events.New(events.ModelBusy, x.s.ID, x.runID, map[string]any{"host": modelHost(x.connection), "kind": "retry", "detail": detail}))
			x.partial, x.answerBegan, x.firstToken = "", false, time.Time{}
			partialText.Reset()
			x.s.UpdatePartial("")
			clear(arguments)
			r.setFlightStage(x.s.ID, x.runID, x.turn, "assemble")
			r.setFlightStage(x.s.ID, x.runID, x.turn, "call_model")
			timer := time.NewTimer(r.modelRetryDelays[attempt])
			select {
			case <-attemptCtx.Done():
				timer.Stop()
				x.callErr = attemptCtx.Err()
				return
			case <-timer.C:
			}
		}
		x.s.UpdatePartial("")
	})
	if streamBusy.Load() && x.callErr == nil {
		r.bus.Publish(events.New(events.ModelReachable, x.s.ID, x.runID, map[string]any{"connection_id": x.connection.ID}))
	}
	if x.callErr != nil {
		if x.ctx.Err() != nil {
			return x.stop(x.contextStop(x.turn, "model call canceled"))
		}
		// a server's refusal as its status and its own type word,
		// never its message; published before any retry, so a refusal the run
		// recovers from is still counted.
		if status, kind := serverRefusal(x.callErr); status > 0 {
			r.bus.Publish(events.New(events.ModelRefused, x.s.ID, x.runID, map[string]any{"status": status, "error_type": kind, "connection_kind": connectionKind(x.connection)}))
		}
		// the answer, not the run, hit its ceiling. Same treatment
		// as a token truncation — name the ceiling and keep what was produced.
		if x.callCtx.Err() != nil && answerCeiling(x.connection) > 0 {
			truncated := x.response
			if strings.TrimSpace(truncated.Content) == "" {
				truncated.Content = x.partial
			}
			r.keepTruncatedAnswer(x.ctx, x.s, x.runID, x.connection, truncated, x.turn, x.currentReasoning)
			return x.stop("length", answerCeilingDetail(x.connection, time.Since(x.answerStarted)), x.turn)
		}
		if sentence, matched := sizeRefusalSentence(x.callErr); matched {
			if tokenWindowRefusal(x.callErr) {
				if x.retryCountedRefusal() {
					return runAgainOutcome
				}
				x.recovery.Compact = x.compactionFailure("request", x.callErr, false)
				x.saveRecovery()
			}
			detail := fmt.Sprintf("%s\nEstimated prompt %d tokens · requested reply %d tokens", sentence, x.budget.UsedEst, x.request.MaxTokens)
			return x.stop("model_error", detail, x.turn)
		}
		if kind := attachedPartKind(x.request); kind != "" && x.attachmentsAsTextTurn != x.turn && attachedPartRefusal(x.callErr) {
			if kind == "image" && len(x.sentImages) > 0 {
				x.recordRefusedImages(r)
			} else {
				x.attachmentsAsTextTurn = x.turn
				r.bus.Publish(events.New(events.ModelRetry, x.s.ID, x.runID, map[string]any{"turn": x.turn, "reason": "attachment_as_text", "kind": kind, "attempt": 1, "max_attempts": 1}))
			}
			x.turn--
			return runAgainOutcome
		}
		if streamFailure.Transient() && (attemptCtx.Err() != nil || retryableModelCall(x.callErr)) {
			cause := "Model stream interrupted"
			if streamFailure.Kind == llm.StreamEmpty {
				cause = "Model stream was empty"
			}
			unit := "attempts"
			if attempts == 1 {
				unit = "attempt"
			}
			if f := streamFailure.CallFault; f != nil {
				reason := "model_error"
				if f.Fault == "unoffered" || f.Fault == "announced" {
					reason = "malformed_turn"
				}
				return x.stop(reason, fmt.Sprintf("%s failed after %d %s because %s.", x.connection.Model, attempts, unit, f.Explanation()), x.turn)
			}
			detail := fmt.Sprintf("%s after %d %s.", cause, attempts, unit)
			return x.stop("model_stream_exhausted", detail, x.turn)
		}
		if r.publishModelUnreachable(x.s, x.runID, x.connection, x.callErr) {
			if !x.answerBegan && !x.answeredThisRun && r.returnMessage != nil && r.returnMessage(x.s, x.runID) {
				x.callErr = fmt.Errorf("%w\nyour message is back in the box", x.callErr)
			}
			x.publishFinalBudget = false
			detail := x.callErr.Error()
			if code := failures.Code(x.callErr); code != "unknown" {
				detail = failures.Lookup(code).Message("Model connection", x.callErr) + "\n" + detail
			}
			return x.stop("model_unreachable", detail, x.turn)
		}
		if !x.answerBegan && !x.answeredThisRun && r.returnMessage != nil && r.returnMessage(x.s, x.runID) {
			x.callErr = fmt.Errorf("%w\nyour message is back in the box", x.callErr)
		}
		detail := x.callErr.Error()
		// item 345 check 3: the class of failure, in words, ahead of the server's own
		if sentence := failureSentence(modelFailureClass(x.callErr)); sentence != "" {
			detail = sentence + "\n" + detail
		}
		// item 38g: a server error says which server, what was sent against which window, and how
		// many attempts were made, ahead of the server's own sentence
		if status, _ := serverRefusal(x.callErr); status >= 500 {
			unit := "attempts"
			if attempts == 1 {
				unit = "attempt"
			}
			detail = fmt.Sprintf("%s (%s) answered HTTP %d after %d %s · sent about %d prompt tokens to a %d-token window\n%s",
				x.connection.Label, x.connection.Model, status, attempts, unit, x.budget.UsedEst, x.connection.Context.NCtx, detail)
		}
		return x.stop("model_error", detail, x.turn)
	}
	if len(arguments) > 0 {
		x.toolArgumentMS = make(map[string]int, len(arguments))
		for index, call := range arguments {
			id := call.id
			if id == "" && index >= 0 && index < len(x.response.ToolCalls) {
				id = x.response.ToolCalls[index].ID
			}
			if id != "" {
				x.toolArgumentMS[id] = int(call.last.Sub(call.first).Milliseconds())
			}
		}
	}
	return runGoOnOutcome
}

func (x *runState) recordCallFault(f *llm.CallFault, attempt int) {
	// Journal only. The recorder emits the existing fixed malformed_tool_turn class.
	data := map[string]any{"turn": x.turn, "attempt": attempt, "class": string(llm.StreamIncompleteCall), "fault": f.Fault, "argument_bytes": f.ArgumentBytes}
	if f.Name != "" {
		data["name"] = fmt.Sprintf("%.128s", f.Name)
	}
	if f.JSONKind != "" {
		data["json_kind"], data["position"] = f.JSONKind, f.Position
	}
	x.r.bus.Publish(events.New(events.ModelToolCallFault, x.s.ID, x.runID, data))
	if f.Fault == "unoffered" {
		for _, call := range x.response.ToolCalls {
			x.r.bus.Publish(events.New(events.ToolUnoffered, x.s.ID, x.runID, map[string]any{"turn": x.turn, "name": call.Function.Name}))
		}
	}
}

func (x *runState) offerTitle(reply string) {
	if x.offeredTitle || x.r.scheduler == nil || strings.TrimSpace(reply) == "" {
		return
	}
	x.offeredTitle = true
	x.r.scheduler.noteTitleReply(x.s, x.runID, reply)
}

func (x *runState) readAnswer() runOutcome {
	r := x.r
	r.budget.RecordUsage(x.s.ID, x.response.Usage.PromptTokens, x.response.Usage.CachedTokens)
	r.promptViews.measured(x.s, x.response.Usage.PromptTokens)
	if r.modelAnswered != nil {
		r.modelAnswered(x.connection.ID)
	}
	x.toolCalls = make([]events.ToolCall, 0, len(x.response.ToolCalls))
	for _, call := range x.response.ToolCalls {
		arguments := call.Function.Arguments
		if args, err := r.tools.DecodeModelArgs(call.Function.Name, arguments); err == nil {
			original, _ := tools.DecodeArgs(arguments)
			if !reflect.DeepEqual(args, original) {
				if encoded, err := json.Marshal(args); err == nil {
					arguments = string(encoded)
				}
			}
		}
		x.toolCalls = append(x.toolCalls, events.ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: arguments})
	}
	x.points.afterReply(x.response.Content, len(x.toolCalls), x.shareOfUsable())
	rawToolCalls := append([]events.ToolCall(nil), x.toolCalls...)
	if len(rawToolCalls) > 0 || strings.TrimSpace(x.response.Content) != "" {
		x.remindedAfterEmpty = false
	}
	if len(rawToolCalls) > 0 {
		x.usedTool = true
		x.emptyReplyTaskNudges, x.lastTasksForEmptyReply = 0, nil
	}
	x.s.RecordModelTurn()
	x.answeredThisRun = true
	var guardLines []string
	for _, call := range x.toolCalls {
		if !x.enabled[call.Name] {
			r.bus.Publish(events.New(events.ToolUnoffered, x.s.ID, x.runID, map[string]any{"turn": x.turn, "name": call.Name}))
		}
	}
	x.toolCalls, guardLines = guardModelToolCalls(x.toolCalls, x.enabled)
	// item 35b: written after this step's tool results, which are not sent yet, so
	// the request adds them to the last result instead of moving them ahead of text
	// the server has already read
	x.guardLines = guardLines
	visibleReasoning := llm.VisibleReasoning(x.response.Reasoning)
	reasoningTokens, reasoningTokensEstimated := r.count(x.ctx, x.connection, visibleReasoning)
	if x.response.Usage.ReasoningTokens > 0 {
		reasoningTokens, reasoningTokensEstimated = x.response.Usage.ReasoningTokens, false
	}
	x.durableToolCalls = sanitizedToolCalls(x.toolCalls)
	silent := x.ownedSchedule && len(x.toolCalls) == 0 && x.occurrence.NothingToReport()
	if silent {
		x.s.SetScheduleSilent(cmp.Or(strings.TrimSpace(x.response.Content), cron.SilentReply))
		x.response.Content = ""
	}
	responseData := map[string]any{"turn": x.turn, "finish_reason": x.response.FinishReason, "content": x.response.Content, "reasoning_tokens": reasoningTokens, "reasoning_tokens_estimated": reasoningTokensEstimated, "tool_calls": x.durableToolCalls, "usage": map[string]any{"prompt_tokens": x.response.Usage.PromptTokens, "completion_tokens": x.response.Usage.CompletionTokens, "cached_tokens": nullable(x.response.Usage.CachedTokens)}, "timings": x.response.Timings, "duration_ms": x.response.DurationMS}
	if x.occurrence != nil || x.ownedSchedule && len(x.toolCalls) > 0 {
		responseData["content"] = ""
	}
	if !x.firstOutput.IsZero() && !x.firstOutput.Before(x.answerStarted) {
		responseData["request_first_ms"] = x.firstOutput.Sub(x.answerStarted).Milliseconds()
	}
	if ms, source := generationMS(x.response.Timings, x.firstToken, x.answerEnded); ms > 0 {
		responseData["generation_ms"], responseData["generation_source"] = ms, source
	}
	responseEvent := events.New(events.ModelResponse, x.s.ID, x.runID, responseData)
	responseEvent.ModelTiming = x.outputTiming.result(x.response.Content, x.answerEnded)
	responseEvent.Raw = redactToolCallHeaders(string(x.response.Raw), rawToolCalls)
	r.bus.Publish(responseEvent)
	x.offerTitle(x.response.Content)
	if x.s.Role == "e" && x.s.ParentSessionID != "" {
		r.recordHelperAnswer(x.s.ID, x.turn, x.answerStarted, x.firstOutput, x.answerEnded, x.response.Usage)
		if helper := helperDeliveryFrom(x.ctx); helper != nil {
			helper.mu.Lock()
			helper.answers++
			if text := strings.TrimSpace(x.response.Content); text != "" {
				runes := []rune(text)
				helper.findings = string(runes[:min(len(runes), 4000)])
			}
			helper.work = "Reading the model's answer"
			helper.mu.Unlock()
		}
		r.bus.Publish(events.New(events.DelegatedUsage, x.s.ParentSessionID, x.runID, map[string]any{"child_id": x.s.ID, "ref": helperReference(x.s), "connection_id": x.connection.ID, "usage": responseData["usage"], "tool_calls": x.durableToolCalls}))
	}
	r.stage(x.s, x.runID, x.turn, "parse", func() {})
	if silent {
		return x.stop("done", "", x.turn)
	}
	if x.response.FinishReason == "length" && len(x.toolCalls) > 0 {
		return x.stop("length", "The model's tool call was cut off", x.turn)
	}
	if len(x.toolCalls) > 0 || (x.response.FinishReason != "length" && strings.TrimSpace(x.response.Content) != "") {
		contextmgr.FileResults(x.s, r.bus, x.runID, x.filing)
		x.filing = nil
	}
	if len(x.toolCalls) > 0 && r.scheduler != nil {
		r.scheduler.nameBetweenRequests(x.ctx, x.s, x.runID, x.response.Content)
	}
	if len(x.toolCalls) == 0 && x.response.FinishReason != "tool_calls" {
		if x.response.FinishReason == "length" {
			// the cap is named with its value and where it
			// is set, and what the model did produce is kept in the transcript
			// marked truncated, so the Continue action on the stop card has
			// something to continue from instead of the run being thrown away.
			detail := truncationDetail(x.connection, x.response, x.request.MaxTokens)
			x.points.advice = lengthContextAdvice(x.connection, x.response, x.request.MaxTokens)
			if x.points.advice == nil {
				x.points.advice = repetitionAdvice(x.connection, x.response, x.request)
			}
			if x.occurrence == nil {
				r.keepTruncatedAnswer(x.ctx, x.s, x.runID, x.connection, x.response, x.turn, x.currentReasoning)
			}
			return x.stop("length", detail, x.turn)
		}
		finalContent := x.response.Content
		carried := slices.Clone(x.startTasks)
		tasks := slices.DeleteFunc(x.s.TaskItems(), func(task events.TaskItem) bool {
			at := slices.Index(carried, task)
			if at >= 0 {
				carried = slices.Delete(carried, at, at+1)
			}
			return at >= 0
		})
		open := make([]events.TaskItem, 0, len(tasks))
		for _, task := range tasks {
			if task.Status != "done" {
				open = append(open, task)
			}
		}
		stopReason, stopDetail := "done", ""
		emptyReply := strings.TrimSpace(finalContent) == ""
		shouldNudge := len(open) > 0 && (emptyReply || !slices.Equal(x.lastNudgedOpenTasks, open))
		if emptyReply && len(open) == 0 {
			if x.usedTool && !x.remindedAfterEmpty {
				const line = "Your last reply held no answer and no tool call. Go on with the next step, or give your answer."
				message, _ := r.makeMessage(x.ctx, x.connection, llm.RoleHarness, line, "task_nudge", x.turn)
				if x.ctx.Err() != nil {
					return x.stop(x.contextStop(x.turn, "cancellation requested"))
				}
				x.s.Append(message)
				r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": message}))
				x.remindedAfterEmpty = true
				x.points.RepliesWithoutToolCall++
				return runAgainOutcome
			}
			if reasoning := strings.TrimSpace(visibleReasoning); reasoning != "" {
				finalContent = reasoning + "\n\n[answer taken from the model's reasoning]"
				stopReason, stopDetail = "reply_empty_reasoning_shown", "reply empty — reasoning shown"
			} else {
				finalContent = "[model returned an empty reply]"
				stopReason, stopDetail = "reply_empty", "reply empty — no reasoning available"
			}
		}
		r.stage(x.s, x.runID, x.turn, "append", func() {
			if emptyReply && len(open) > 0 {
				return
			}
			if x.occurrence != nil && (!shouldNudge || stopReason != "done") {
				if stopReason == "done" {
					x.occurrence.KeepAnswer(finalContent, x.turn)
				}
				return
			}
			message, _ := r.makeMessage(x.ctx, x.connection, "assistant", finalContent, "history", x.turn)
			message.Reasoning = x.response.Reasoning
			message.ScheduledDraft = x.occurrence != nil

			x.currentReasoning[message.ID] = true
			x.s.Append(message)
			r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": message}))
		})
		if stopReason != "done" {
			return x.stop(stopReason, stopDetail, x.turn)
		}
		if len(x.helpers) > 0 {
			if !x.deliverHelpers(false) {
				if err := x.yieldToHelpers(func() {
					for x.ctx.Err() == nil && !x.deliverHelpers(false) {
						x.waitForHelper(x.helpers)
					}
				}); err != nil {
					return x.stop(x.contextStop(x.turn, "waiting for helpers canceled"))
				}
			}
			return runAgainOutcome
		}
		if shouldNudge {
			if x.ctx.Err() != nil {
				return x.stop(x.contextStop(x.turn, "cancellation requested"))
			}
			names := make([]string, len(open))
			for i, task := range open {
				names[i] = strconv.QuoteToGraphic(task.Text)
			}
			line := fmt.Sprintf("Tasks still open: %s. There is room to go on. Carry on, mark them done, or stop if the person asked you to; use ask if you need an answer.", strings.Join(names, ", "))
			message, _ := r.makeMessage(x.ctx, x.connection, llm.RoleHarness, line, "task_nudge", x.turn)
			if x.ctx.Err() != nil {
				return x.stop(x.contextStop(x.turn, "cancellation requested"))
			}
			x.s.Append(message)
			r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": message}))
			x.lastNudgedOpenTasks = open
			x.emptyReplyTaskNudges++
			if emptyReply {
				switch {
				case slices.Equal(x.lastTasksForEmptyReply, tasks):
					return x.stop("tasks_stuck", "The task list stayed the same through two reminders.", x.turn)
				case x.emptyReplyTaskNudges >= 3:
					return x.stop("tasks_stuck", "The model made no tool call through three reminders.", x.turn)
				}
			}
			x.lastTasksForEmptyReply = tasks
			x.points.RepliesWithoutToolCall++
			return runAgainOutcome
		}
		x.deliveryAnswer = finalContent
		x.compactAtRunEnd()
		return x.stop("done", "", x.turn)
	}
	x.assistant, _ = r.makeMessage(x.ctx, x.connection, "assistant", x.response.Content, "history", x.turn)
	x.assistant.Reasoning = x.response.Reasoning

	x.currentReasoning[x.assistant.ID] = true
	x.assistant.ToolCalls = x.durableToolCalls
	x.assistant.Tokens += events.ToolCallTokens(x.assistant.ToolCalls)
	x.assistant.Estimated = true
	x.assistant.ScheduledDraft = x.ownedSchedule
	return runGoOnOutcome
}
func (x *runState) finishOrRunTools() runOutcome {
	return x.finishOrRunToolsStep()
}

func (x *runState) runRawTool(item *runToolResult) {
	r := x.r
	start := time.Now()
	ctx, hooks := x.ctx, x.hooks
	if item.call.Name == "delegate" && item.args["action"] != nil {
		ctx = tools.WithDelegateControl(ctx, x.controlHelper)
	}
	referenceOnly := x.schemaReferences[item.call.Name] != nil && item.args["reference_only"] == true
	if item.argErr != nil {
		item.content = "error: " + item.argErr.Error()
		item.failureClass = ClassInvalidArgs
		item.metadata = map[string]any{"refusal": failures.Refusal(item.argErr)}
	} else if referenceOnly {
		if len(item.args) != 1 {
			item.content = "error: send reference_only by itself to read the tool's arguments"
			item.metadata = map[string]any{"refusal": "reference_only"}
			item.failureClass = ClassInvalidArgs
		} else {
			item.content = r.tools.CompactReference(item.call.Name, x.schemaReferences[item.call.Name], x.s.ReadGrant != "" || item.call.Name == "image", x.connection.Context.NCtx)
			item.ok = item.content != ""
		}
	} else if before := r.runHooks(ctx, x.s, x.runID, hooks, hookInput{event: "before_tool", tool: item.call.Name, arguments: item.args}); before.refusal != "" {
		item.content = before.refusal
		item.failureClass = ClassDenied
	} else {
		background := item.call.Name == "delegate" && helperDeliveryFrom(ctx) != nil
		if !background {
			r.setFlightTool(x.s.ID, x.runID, x.turn, item.durableCall, item.args)
		}
		if item.call.Name == "write_file" || item.call.Name == "edit_file" {
			item.existed = true
			if path, ok := item.args["path"].(string); ok {
				if resolved, err := tools.Resolve(x.s.Workspace, path); err == nil {
					_, err = os.Lstat(resolved)
					item.existed = !os.IsNotExist(err)
				}
			}
		}
		outcome := r.executeTool(ctx, x.s, x.runID, item.call.ID, item.call.Name, item.args)
		item.content, item.ok, item.operatorContext = outcome.Content, outcome.OK, outcome.UserContext
		item.category, item.untrusted, item.metadata = outcome.Category, outcome.Untrusted, outcome.Metadata
		item.attachments = outcome.Attachments
		item.failureClass = outcome.FailureClass
		if item.ok && item.call.Name == "read_file" {
			path, _ := item.args["path"].(string)
			if captureAttachment(path) == "record" && untrustedAttachmentRead(x.s, item.args) {
				item.content = capture.FrameText(item.content)
				item.untrusted = true
			}
		}
		if status, _ := item.metadata["status"].(int); item.ok && item.call.Name == "call_service" &&
			status >= 200 && status < 300 && len(item.call.ID) <= 160 && len(item.content) <= tools.HelperResultBytes &&
			item.metadata["file"] == nil && !compactStructuredResult(item) && strings.HasPrefix(item.content, "{") {
			id, _ := json.Marshal(item.call.ID)
			item.content = `{"result_id":` + string(id) + "," + item.content[1:]
			if x.s.ReadGrant != "" {
				r.keepHelperResultContent(x.s.ID, item.call.ID, item.content)
			}
		}
		if item.ok && (x.enabled["visualization"] || x.enabled["call_service"]) && len(item.call.ID) <= 160 &&
			(item.call.Name == "read_file" || item.call.Name == "fetch_url") && !strings.HasPrefix(item.content, "[visualization JSON]\n") {
			if _, valid := tools.VisualizationResult(item.call.Name, item.content); valid {
				item.content = "Visualization result_id: " + item.call.ID + "\n" + item.content
			}
		}
		if !background && item.args["visualization_only"] != true && !compactStructuredResult(item) {
			r.setFlightToolOutput(x.s.ID, x.runID, item.content)
		}
		if compactStructuredResult(item) {
			item.untrusted = true
		}
		if item.ok {
			attachmentRead := item.call.Name == "read_file" && untrustedAttachmentRead(x.s, item.args)
			if attachmentRead || item.call.Name == "read_file" && savedToolResultRead(item.args) {
				item.untrusted = true
			}
			// item 359 (his ruling, 2026-12-07): a reply from a service saved in his settings —
			// typed there by him, or proposed by the agent and approved on his card — does not
			// mark the chat as having read outside content; every other source does
			own := item.call.Name == "call_service" && ownService(r.cfg(), item.args)
			if own {
				if item.metadata == nil {
					item.metadata = map[string]any{}
				}
				item.metadata["own_service"] = true
			}
			ownRead := item.call.Name == "read_file" && item.metadata["user_attachment_read"] == true
			if !own && !ownRead && (item.untrusted || item.call.Name == "call_service" && item.metadata["status"] != nil) {
				// the command confirmation names this source; reading an
				// attachment keeps the attachment's own name, recorded when it
				// arrived, rather than its extracted text's file.
				source := ""
				if !attachmentRead {
					source = outsideSource(item.call.Name, item.args)
					if savedToolResultRead(item.args) {
						source = "a saved tool result"
					}
				}
				x.s.MarkOutsideContent(source)
				if source != "" {
					if item.metadata == nil {
						item.metadata = map[string]any{}
					}
					item.metadata["outside_source"] = source
				}
			}
		}
		if item.untrusted {
			x.s.MarkUntrustedInTurn()
		}
	}
	if item.argErr == nil && !referenceOnly {
		after := r.runHooks(ctx, x.s, x.runID, hooks, hookInput{event: "after_tool", tool: item.call.Name, arguments: item.args, success: item.ok})
		for _, output := range after.output {
			if compactStructuredResult(item) && item.ok {
				item.afterContent += "\n\n" + output
			} else {
				item.content += "\n\n" + output
			}
		}
	}
	// item 363: the step's time is the time it ran; a wait for the person is its own figure
	elapsed, waited := time.Since(start), r.gate.takeWaited(x.s.ID, item.call.ID)
	item.ms = max(0, elapsed-waited).Milliseconds()
	if waited > 0 {
		if item.metadata == nil {
			item.metadata = map[string]any{}
		}
		item.metadata["approval_wait_ms"] = waited.Milliseconds()
	}
}

func (x *runState) runRawTools() {
	r := x.r
	for start := 0; start < len(x.results); {
		end := start + 1
		if x.results[start].call.Name != "delegate" && r.tools.Reads(x.results[start].call.Name, x.results[start].args) {
			for end < len(x.results) && x.results[end].call.Name != "delegate" && r.tools.Reads(x.results[end].call.Name, x.results[end].args) {
				end++
			}
		}
		for base := start; base < end; base += 4 {
			limit := min(end, base+4)
			var wait sync.WaitGroup
			for index := base; index < limit; index++ {
				item := &x.results[index]
				data := map[string]any{"turn": x.turn, "call_id": item.call.ID, "name": item.call.Name, "args": sanitizedToolArguments(item.call.Name, item.args), "args_invalid": item.argErr != nil}
				data["effect"] = r.tools.Effect(item.call.Name, item.args)
				if item.call.Name == "image" {
					data["effect"] = tools.ImageEffect(x.capabilities.image, item.args)
				}
				if ms, ok := x.toolArgumentMS[item.call.ID]; ok {
					data["argument_ms"] = ms
				}
				r.bus.Publish(events.New(events.ToolCallEvent, x.s.ID, x.runID, data))
				if x.startHelper(item) {
					continue
				}
				if x.s.ParentSessionID != "" {
					r.countHelperCall(x.s.ID)
					if helper := helperDeliveryFrom(x.ctx); helper != nil {
						helper.mu.Lock()
						helper.calls++
						helper.work = "Running " + item.call.Name
						if helper.calls-helper.lastCalls >= tools.DelegateCheckInCalls {
							wakeHelper(helper.wake)
						}
						helper.mu.Unlock()
					}
					r.bus.PublishTransient(events.New(events.DelegatedUsage, x.s.ParentSessionID, x.runID, map[string]any{"child_id": x.s.ID, "ref": helperReference(x.s), "status": "running", "tool": item.call.Name, "target": shortActivityTarget(item.args), "turn": x.turn, "live": true}))
				}
				wait.Add(1)
				go func(item *runToolResult) { defer wait.Done(); x.runRawTool(item) }(item)
			}
			wait.Wait()
		}
		// item 36n (i): counted here, in call order, once the group has run; reads run at once
		share := x.shareOfUsable()
		for index := start; index < end; index++ {
			x.points.afterTool(x.results[index].call.Name, x.results[index].args, x.results[index].ok, share)
		}
		// item 36s: a tool sent short gets its whole reference with its first result in the chat,
		// in call order, whether the call drew, answered or was refused
		sent := map[string]bool{}
		for index := start; index < end; index++ {
			item := &x.results[index]
			// a helper reading through one grant sees only that grant's schema, never the whole reference
			if name := item.call.Name; !x.scheduled && item.args["reference_only"] != true && x.s.ReadGrant == "" && r.tools.ShortFormed(name) && !sent[name] && !chatHoldsReference(x.s, name) {
				sent[name] = true
				reference := "\n\n" + r.tools.Reference(name, x.connection.Context.NCtx)
				if compactStructuredResult(item) && item.ok {
					item.afterContent += reference
				} else {
					item.content = strings.TrimRight(item.content, "\n") + reference
				}
			}
		}
		start = end
	}
}

// chatHoldsReference reports whether a result the model still holds carries the tool's reference;
// one a compaction removed or stubbed no longer does.
func chatHoldsReference(s *session.Session, name string) bool {
	marker := tools.ReferenceMarker(name)
	for _, message := range s.RunMessages() {
		if message.Role == "tool" && !message.Elided && strings.Contains(message.Content, marker) {
			return true
		}
	}
	return false
}

func (x *runState) finishOrRunToolsStep() runOutcome {
	r := x.r
	keepStoppedBatch := false
	x.results = []runToolResult{}
	r.stage(x.s, x.runID, x.turn, "dispatch", func() {
		for index, call := range x.toolCalls {
			keepStoppedBatch = keepStoppedBatch || call.Name == "delegate"
			var args map[string]any
			decoded, err := r.tools.DecodeModelArgs(call.Name, call.Arguments)
			if err == nil {
				args = decoded
			} else {
				args = map[string]any{}
			}
			x.results = append(x.results, runToolResult{call: call, durableCall: x.durableToolCalls[index], args: args, argErr: err})
		}
	})
	r.stage(x.s, x.runID, x.turn, "execute", func() {
		// 1 means the window is unknown and nothing is clamped;
		// 0 means no room is left, which clamps every later window read.
		remainingResultTokens := -1
		if x.budget.NCtx > 0 {
			remainingResultTokens = max(0, x.budget.NCtx-x.budget.Reserve-x.budget.UsedEst-toolResultContextMargin)
		}
		x.runRawTools()
		for index := range x.results {
			item := &x.results[index]
			x.countHelperResult(*item)
			if item.argErr == nil {
				if item.ok {
					fileMetadata := producedFileMetadata(x.s, item.call.Name, item.args)
					item.metadata = mergeResultMetadata(item.metadata, fileMetadata)
					item.metadata = mergeResultMetadata(item.metadata, browserScreenshotMetadata(x.s, item.call.Name, item.content))
					pictureRead(x.s, x.connection, item)
					x.recordToolOutput(item)
				}
			}
			stopped := x.ctx.Err() != nil
			if stopped && keepStoppedBatch {
				markHelperStopped(item)
				if item.content == "" {
					item.content = "Cancelled before a result was available."
				}
			}
			if stopped && !keepStoppedBatch {
				if item.call.Name == "search" && item.metadata["search_status"] != nil || item.metadata["file_changes"] != nil {
					data := toolResultEventData(x.turn, item.call.ID, item.call.Name, item.content, item.failureClass, item.ok, item.operatorContext, item.untrusted, item.ms, 0, item.metadata)
					r.bus.Publish(events.New(events.ToolResult, x.s.ID, x.runID, data))
				}
				continue
			}
			r.retainVisualizationInput(x.s, item)
			item.content += item.afterContent
			item.content = tools.OutputText(item.content, r.outputSaver(x.s))
			resultTokens := r.textTokens(x.ctx, x.connection, item.content)
			allowance := remainingResultTokens
			if allowance >= 0 {
				allowance /= len(x.results) - index
			}
			allowance = resultAllowance(x.budget, allowance)
			if !stopped {
				item.content, item.ok, item.metadata, resultTokens = r.fitWindowResult(
					x.ctx, x.s, x.connection, item.call.Name, item.args, item.content, item.ok, item.metadata, resultTokens, allowance, item.operatorContext,
				)
			}
			if remainingResultTokens >= 0 {
				remainingResultTokens = max(0, remainingResultTokens-resultTokens)
			}
			data := toolResultEventData(x.turn, item.call.ID, item.call.Name, item.content, item.failureClass, item.ok, item.operatorContext, item.untrusted, item.ms, resultTokens, item.metadata)
			if x.s.Role == "e" && x.s.ParentSessionID != "" {
				class, _ := data["class"].(string)
				r.recordHelperTool(x.s.ID, tools.DelegateToolStep{Name: item.call.Name, MS: item.ms, OK: item.ok, Class: class, Bytes: len(item.content), Tokens: resultTokens})
			}
			x.s.IncrementToolCall(item.call.Name)
			r.bus.Publish(events.New(events.ToolResult, x.s.ID, x.runID, data))
			x.publishGeneratedImages(item)
		}
	})
	if x.ctx.Err() != nil && !keepStoppedBatch {
		return x.stop(x.contextStop(x.turn, "tool execution canceled"))
	}
	r.stage(x.s, x.runID, x.turn, "append", func() {
		x.s.Append(x.assistant)
		r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": x.assistant}))
		recoveryChanged := false
		var photoFiles []events.Attachment
		for _, item := range x.results {
			if item.ok && item.call.Name == "read_file" && r.skills != nil {
				if path, ok := item.args["path"].(string); ok {
					r.skills.Read(path, x.s.AgentIDCopy())
				}
			}
			category := item.category
			if category == "" {
				category = "results"
			}
			if item.call.Name == "read_file" && item.category == "" {
				category = "files"
			}
			message, _ := r.makeMessage(x.ctx, x.connection, "tool", item.content, category, x.turn)
			message.ToolCallID = item.call.ID
			message.Name = item.call.Name
			message.UserAttachmentRead = item.ok && item.call.Name == "read_file" && item.metadata["user_attachment_read"] == true && item.afterContent == ""
			message.SavedResult, _ = item.metadata["saved_path"].(string)
			message.ProtectedResult = item.operatorContext || len(item.attachments) > 0 || item.metadata["picture"] != nil
			message.OK = boolPointer(item.ok)
			photoFiles = append(photoFiles, item.attachments...)
			if file, ok := item.metadata["file"].(map[string]any); ok && x.connection.NativeImageInput() {
				path, _ := file["path"].(string)
				bytes, _ := file["bytes"].(int64)
				if strings.EqualFold(filepath.Ext(path), ".png") {
					message.Attachments = []events.Attachment{{Path: path, Bytes: bytes}}
				}
			}
			if picture, ok := item.metadata["picture"].(map[string]any); ok {
				path, _ := picture["path"].(string)
				bytes, _ := picture["bytes"].(int64)
				message.Attachments = []events.Attachment{{Path: path, Bytes: bytes, UserAttached: message.UserAttachmentRead}}
			}
			x.s.Append(message)
			r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": message}))
			recoveryChanged = x.recordToolRecovery(item, message.ID) || recoveryChanged
			if item.ok && item.call.Name == "remember" && strings.HasPrefix(item.content, "ok: noted;") {
				r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, "Memory was saved for new chats; this chat's system prompt remains unchanged.")
			}
		}
		if len(photoFiles) != 0 {
			photo, err := r.QueueUserAttachments(x.ctx, x.s, "", photoFiles)
			if err == nil {
				photo.Turn = x.turn
				x.s.Append(photo)
				r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, map[string]any{"message": photo}))
			}
		}
		if recoveryChanged {
			x.saveRecovery()
		}
		for _, line := range x.guardLines {
			r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, line)
		}
		x.guardLines = nil
	})
	if x.ctx.Err() != nil {
		return x.stop(x.contextStop(x.turn, "tool execution canceled"))
	}
	for _, item := range x.results {
		eventArgs := sanitizedToolArguments(item.call.Name, item.args)
		var reason, detail, prior string
		if outcome, ok := item.metadata["command_outcome"].(tools.CommandOutcome); ok && outcome.RetryKey != "" {
			x.tellProjectGuidance(outcome)
			reason, detail, prior = x.guards.ObserveCommand(item.call.ID, outcome, x.recovery.priorCommandEvidence(outcome, x.runID))
		} else if item.call.Name != "process" {
			reason, detail, prior = x.guards.Observe(item.call.ID, item.call.Name, eventArgs, item.content, item.ok)
		}
		if reason == "steer" {
			r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, detail)
			r.bus.Publish(events.New(events.CycleDetected, x.s.ID, x.runID, map[string]any{"stage": "steer", "call_id": item.call.ID, "name": item.call.Name, "line": detail}))
			continue
		}
		if reason == "cycle" {
			r.bus.Publish(events.New(events.CycleDetected, x.s.ID, x.runID, map[string]any{"call_id": item.call.ID, "name": item.call.Name, "args": eventArgs, "prior_call_id": prior}))
			decision, err := r.gate.WaitCycleDecision(x.ctx, x.s, x.runID, item.call.ID+"-cycle", map[string]any{"tool": item.call.Name, "detail": detail})
			if err != nil {
				if x.ctx.Err() != nil {
					return x.stop(x.contextStop(x.turn, "approval wait canceled"))
				}
				return x.stop("cycle", err.Error(), x.turn)
			}
			if decision == "continue" {
				if r.gate.noticeOnly(x.s) {
					r.appendHarnessLine(x.ctx, x.connection, x.s, x.runID, x.turn, cycleNotice(x.turn))
				}
				x.guards.ResetCycle()
				continue
			}
			return x.stop("cycle", detail, x.turn)
		}
		if reason != "" {
			return x.stop(reason, detail, x.turn)
		}
	}
	return runGoOnOutcome
}
func (x *runState) endTurn() runOutcome {
	r := x.r
	r.stage(x.s, x.runID, x.turn, "compact", func() {
		// after a refused window the elide runs even on a cold
		// prefill, so a second refusal means nothing elidable was left.
	})
	return runGoOnOutcome
}
func (x *runState) cleanupFinalBudget() {
	if !x.budgetReady || !x.publishFinalBudget {
		return
	}
	if x.ctx.Err() == nil {
		x.r.PublishBudget(x.ctx, x.s)
		return
	}
	go func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(x.ctx), 30*time.Second)
		defer cancel()
		x.r.PublishBudget(closing, x.s)
	}()
}
func (x *runState) cleanupFileGrant() {
	if x.fileReady {
	}
}
func (x *runState) cleanupShellGrants() {
	if x.shellReady {
		x.r.lapseShellGrants(x.s, x.runID)
	}
}
func (x *runState) cleanupDelivery(reason, detail *string, turns int) {
	if !x.deliveryReady {
		return
	}
	x.r.stage(x.s, x.runID, turns, "append", func() {
		if x.occurrence != nil {
			if *reason == "done" && x.ctx.Err() == nil {
				sources := deliveryCandidates(x.produced, x.deliveryAnswer)
				artifacts := make([]cron.Artifact, 0, len(sources))
				for _, source := range sources {
					artifacts = append(artifacts, cron.Artifact{Path: source.Path, Bytes: source.Bytes, Digest: source.SHA256, Explicit: source.Explicit, Existing: source.Existing, Offline: source.Page != nil, Page: source.Page})
				}
				x.occurrence.KeepArtifacts(artifacts)
			}
			return
		}
		if x.r.deliver != nil {
			x.r.deliver(x.s, x.runID, deliveryCandidates(x.produced, x.deliveryAnswer))
		}
	})
}
func (x *runState) cleanupFlight() {
	if x.flightReady {
		x.r.endFlight(x.s.ID, x.runID)
	}
}
func (x *runState) cleanupPin() {
	if x.pinReady {
		x.s.SetRunPin("")
	}
}

// generationMS is the time the model spent generating one answer (item 34x):
// the server's own figure where it reported one, else from the first streamed
// token to the end of the call — never waiting, prefill, tools or approvals.
func generationMS(timings llm.Timings, first, ended time.Time) (int64, string) {
	if value, ok := timings["predicted_ms"].(float64); ok && value > 0 {
		return int64(math.Round(value)), "server"
	}
	if first.IsZero() || ended.Before(first) {
		return 0, ""
	}
	return ended.Sub(first).Milliseconds(), "measured"
}
