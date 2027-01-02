package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	attachmentfile "harness/internal/attachment"
	"harness/internal/config"
	contextmgr "harness/internal/context"
	"harness/internal/credential"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/failure"
	"harness/internal/llm"
	"harness/internal/permissionpolicy"
	"harness/internal/runner"
	"harness/internal/session"
	"harness/internal/tools"
)

type hookInput struct {
	event, tool, stopReason string
	arguments               map[string]any
	success                 bool
}
type hookOutcome struct {
	refusal string
	output  []string
}
type hookBuffer struct {
	data []byte
	max  int
}

func (b *hookBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if left := b.max - len(b.data); left > 0 {
		b.data = append(b.data, p[:min(left, len(p))]...)
	}
	return n, nil
}

func (r *Runner) runHooks(ctx context.Context, s *session.Session, runID string, hooks []config.Hook, in hookInput) (out hookOutcome) {
	if len(hooks) == 0 {
		return out
	}
	for _, hook := range hooks {
		if hook.Event != in.event || (in.event != "run_end" && hook.Tool != "" && hook.Tool != "*" && hook.Tool != in.tool) {
			continue
		}
		input := map[string]any{"event": in.event, "chat_id": s.ID}
		if in.event == "run_end" {
			input["stop_reason"] = in.stopReason
		} else {
			input["tool"], input["arguments"] = in.tool, in.arguments
		}
		if in.event == "after_tool" {
			input["success"] = in.success
		}
		encoded, _ := json.Marshal(input)
		encoded = append(encoded, '\n')
		timeout := hook.TimeoutS
		if timeout == 0 {
			timeout = 10
		}
		hookCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		stdout, stderr := &hookBuffer{max: 8004}, &hookBuffer{max: 2004}
		started := time.Now()
		exit, err := tools.RunOperatorHook(hookCtx, r.cfg().Shell, hook.Command, encoded, stdout, stderr)
		cancel()
		r.bus.Publish(events.New(events.HookRan, s.ID, runID, map[string]any{"event": in.event, "tool": in.tool, "exit": exit, "duration_ms": time.Since(started).Milliseconds(), "timed_out": errors.Is(err, context.DeadlineExceeded)}))
		if err != nil || (exit != 0 && !(in.event == "before_tool" && exit == 2)) {
			log.Printf("hook %s tool=%s exit=%d error=%v", in.event, in.tool, exit, err)
		}
		if in.event == "before_tool" && exit == 2 {
			text, _ := cutHookText(string(stderr.data), 500)
			out.refusal = "error: hook refused " + in.tool + ": " + text
			return out
		}
		if in.event == "after_tool" && len(stdout.data) > 0 {
			text, cut := cutHookText(string(stdout.data), 2000)
			label := "[hook output]"
			if cut {
				label = "[hook output; cut to 2,000 characters]"
			}
			out.output = append(out.output, label+"\n"+text)
		}
	}
	return out
}

func cutHookText(value string, limit int) (string, bool) {
	runes := []rune(strings.ToValidUTF8(value, "�"))
	if len(runes) <= limit {
		return string(runes), false
	}
	return string(runes[:limit]), true
}

type Runner struct {
	containedMu        sync.Mutex
	contained          map[string]*runner.ToolClient
	scheduler          *Scheduler
	admitMail          func(context.Context, *session.Session, string, events.Message) string
	photoPairing       func() string
	recordDirectory    func(string, string) (string, error)
	stopping           stoppingStore // item 36n (i): a finished run's stopping-point counts
	bus                *events.Bus
	tools              *tools.Registry
	prompt             *PromptRenderer
	connection         func(string) (*config.Connection, bool)
	cfg                func() config.Config
	gate               *Gate
	budget             *Budgeter
	prefixMu           sync.Mutex
	prefixes           [32]promptPrefix
	promptViews        promptInspectionStore
	compact            *contextmgr.Compactor
	deliver            func(*session.Session, string, []delivery.Source) delivery.Result
	shellGrantMu       sync.Mutex
	shellGrants        map[string][]shellRunGrant
	shellSessionGrants map[string][]shellSessionGrant
	policyGrantMu      sync.Mutex
	policyChatGrants   map[string]map[string]bool
	flights            *flightBook
	renameSession      func(string, string, string) error
	modelUnreachable   func(string, string)
	modelAnswered      func(string)
	managedModel       func(context.Context, *config.Connection, string, string) (func(), error)
	ids                atomic.Int64
	reportedSlots      func(*config.Connection) (int, bool)
	reportedWindow     func(*config.Connection) int
	trustFolders       func([]string) error
	skills             SkillHost
	takeQueued         func(*session.Session, string)
	returnMessage      func(*session.Session, string) bool
	modelRetryDelays   []time.Duration
	delegateFiles      *tools.FileCoordinator
	delegateMu         sync.Mutex
	delegateActive     map[string]int
	delegateCalls      map[string]int
	delegateWake       chan struct{}
	delegateApprovals  map[string]chan struct{}
	delegateApproved   map[string]bool
	helperResults      map[string][]keptHelper   // guarded by delegateMu
	helperSteps        map[string]*helperStepLog // by helper session id; guarded by delegateMu
	// item 345: waits for another chat's run on a busy connection
	connectionWaiter func(ctx context.Context, sessionID, connectionID string, limit time.Duration) bool
}

var resolveNamedPath = tools.ResolveNamedPath

const promptPrefixSample = 32 << 10

type prefixTool struct {
	name   string
	digest [sha256.Size]byte
}

// Compare whole definitions even when the sample ends inside the first one.
// The registry fixes the maximum number and order of offered tools.
func changedTool(before, after []prefixTool) string {
	for i := 0; i < min(len(before), len(after)); i++ {
		if before[i] != after[i] {
			if len(before) > len(after) {
				return before[i].name
			}
			return after[i].name
		}
	}
	if len(before) > len(after) {
		return before[len(after)].name
	}
	if len(after) > len(before) {
		return after[len(before)].name
	}
	return ""
}

type promptPrefix struct {
	system                        [sha256.Size]byte
	tools                         []prefixTool
	owner, route, digest, folders [sha256.Size]byte
	sample                        []byte
	size                          int
}

type promptPrefixWriter struct {
	all, previous   hash.Hash
	size, remaining int
	sample          []byte
}

func (w *promptPrefixWriter) Write(data []byte) (int, error) {
	w.all.Write(data)
	covered := min(len(data), w.remaining)
	w.previous.Write(data[:covered])
	w.remaining -= covered
	w.sample = append(w.sample, data[:min(len(data), promptPrefixSample-len(w.sample))]...)
	w.size += len(data)
	return len(data), nil
}

// Compare canonical prompt inputs, since the remote chat template and
// tokenizer may be unknown. Keep only a bounded sample for locating changes.
func (x *runState) recordPromptPrefix() {
	data, ok := x.requestEvent.Data.(map[string]any)
	if !ok {
		return
	}
	owner := sha256.Sum256([]byte(x.s.ID))
	x.r.prefixMu.Lock()
	var prior promptPrefix
	for _, slot := range x.r.prefixes {
		if slot.owner == owner {
			prior = slot
			break
		}
	}
	x.r.prefixMu.Unlock()
	input := promptPrefixWriter{all: sha256.New(), previous: sha256.New(), remaining: prior.size, sample: make([]byte, 0, promptPrefixSample)}
	encoder := json.NewEncoder(&input)
	messages := x.request.Messages
	if len(messages) > 0 && messages[0].Role == llm.RoleSystem {
		_ = encoder.Encode(messages[0])
		messages = messages[1:]
	}
	var system [sha256.Size]byte
	input.all.Sum(system[:0])
	offered := make([]prefixTool, 0, len(x.request.Tools))
	// Write the canonical JSON array once, hashing each encoded element
	// before it leaves scope. No schema or message text beyond the sample.
	if x.request.Tools == nil {
		_ = encoder.Encode(nil)
	} else {
		input.Write([]byte("["))
		for i, tool := range x.request.Tools {
			if i > 0 {
				input.Write([]byte(","))
			}
			raw, err := json.Marshal(tool)
			if err != nil {
				data["prompt_prefix"] = "Tool encoding failed"
				return
			}
			input.Write(raw)
			entry := prefixTool{digest: sha256.Sum256(raw)}
			if i < len(x.toolNames) {
				entry.name = x.toolNames[i]
			}
			offered = append(offered, entry)
		}
		input.Write([]byte("]\n"))
	}
	for _, message := range messages {
		_ = encoder.Encode(message)
	}
	routing, _ := json.Marshal([]any{x.connection.ID, x.connection.BaseURL, x.connection.Model, x.connection.Protocol, x.request.Thinking, x.body["chat_template_kwargs"]})
	folders, _ := json.Marshal(x.r.cfg().Shell.TrustedFolders)
	next := promptPrefix{system: system, tools: offered, owner: owner, route: sha256.Sum256(routing), folders: sha256.Sum256(folders), size: input.size, sample: input.sample}
	input.all.Sum(next.digest[:0])
	x.r.prefixMu.Lock()
	slot := len(x.r.prefixes) - 1
	for index := range x.r.prefixes {
		if x.r.prefixes[index].owner == owner {
			slot = index
			break
		}
	}
	copy(x.r.prefixes[1:slot+1], x.r.prefixes[:slot])
	x.r.prefixes[0] = next
	x.r.prefixMu.Unlock()

	if prior.owner != owner {
		data["prompt_prefix"] = "No previous request available"
		return
	}
	if prior.route != next.route {
		data["prompt_prefix"], data["prompt_prefix_token_estimate"] = "Model, connection or thinking changed", 0
		return
	}
	var shared [sha256.Size]byte
	input.previous.Sum(shared[:0])
	if input.remaining == 0 && shared == prior.digest {
		data["prompt_prefix"] = "Previous prompt inputs matched"
		return
	}
	offset := 0
	for offset < min(len(prior.sample), len(input.sample)) && prior.sample[offset] == input.sample[offset] {
		offset++
	}
	tool := changedTool(prior.tools, next.tools)
	part := "History changed"
	switch {
	case x.compacted:
		part = "Context compacted"
	case prior.system != next.system && prior.folders != next.folders:
		part = "Trusted folders setting changed"
	case prior.system != next.system:
		part = "System text changed"
	case tool != "":
		part = "Offered tools changed"
		data["prompt_prefix_tool"] = tool
	}
	data["prompt_prefix"] = part
	data["prompt_prefix_token_estimate"] = estimatedTokenCount(strings.ToValidUTF8(string(input.sample[:offset]), ""))
	if offset == promptPrefixSample {
		data["prompt_prefix_position"] = "At or after the comparison sample"
	}
}

type SkillHost interface {
	Index(string) string
	Read(string, string)
}

const minimumOutputFloor = 4096

func NewRunner(bus *events.Bus, registry *tools.Registry, prompt *PromptRenderer, connection func(string) (*config.Connection, bool), cfg func() config.Config) *Runner {
	if prompt != nil {
		prompt.SetTrustedFolders(func() []config.TrustedFolder { return cfg().Shell.TrustedFolders })
	}
	gate := NewGate(bus, cfg)
	gate.connection = connection
	return &Runner{bus: bus, tools: registry, prompt: prompt, connection: connection, cfg: cfg, gate: gate, budget: NewBudgeter(), compact: contextmgr.New(bus), flights: newFlightBook(), modelRetryDelays: []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}, delegateActive: map[string]int{}, delegateCalls: map[string]int{}, delegateWake: make(chan struct{}), delegateApprovals: map[string]chan struct{}{}, delegateApproved: map[string]bool{}}
}
func (r *Runner) Configure(cfg config.Config) {
	r.tools.Configure(cfg)
	r.budget.InvalidateToolCosts()
}

func (r *Runner) refreshAgent(s *session.Session) (*config.Connection, bool) {
	snapshot := s.Snapshot()
	if snapshot.AgentID == "" {
		if !config.ValidAgentOwnerID(snapshot.OwnerID) {
			s.ClearInheritedAgentMemory()
		}
		return r.connection(snapshot.ConnectionID)
	}
	cfg := r.cfg()
	var agentID string
	agent, ok := cfg.AgentByOwnerID(snapshot.OwnerID)
	role := snapshot.Role
	if role == "" {
		role = "b"
	}
	if !ok && config.ValidAgentOwnerID(snapshot.OwnerID) {
		connection, found := r.connection(snapshot.ConnectionID)
		if !found {
			return nil, false
		}
		notice, rebound := s.KeepDeletedAgent(*connection)
		if notice || rebound {
			data := map[string]any{"session_id": snapshot.ID, "connection_id": connection.ID, "b_connection": connection.Label}
			if notice {
				data["notice"] = session.DeletedAgentNotice
				data["notice_kind"] = "agent_deleted"
			}
			r.bus.Publish(events.New(events.SessionUpdated, snapshot.ID, "", data).WithSessionPrompt(snapshot.PromptAddendum))
		}
		return connection, true
	}
	changedProfile := false
	if ok {
		agentID = agent.StableID()
	} else {
		s.ClearInheritedAgentMemory()
		agentID = cfg.DefaultAgentID()
		agent, ok = cfg.Agent(agentID)
		changedProfile = ok && agentID != snapshot.AgentID
		if !ok {
			// Direct runner fixtures can provide a connection without a complete Config.
			return r.connection(snapshot.ConnectionID)
		}
	}
	connection, ok := cfg.AgentConnection(agentID, role)
	if snapshot.ConnectionID != "" && (!ok || connection.ID != snapshot.ConnectionID) {
		connection, ok = r.connection(snapshot.ConnectionID)
	}
	if !ok {
		return nil, false
	}
	s.ApplyAgentConfig(agentID, *agent, *connection)
	if changedProfile {
		r.bus.Publish(events.New(events.SessionUpdated, snapshot.ID, "", map[string]any{"session_id": snapshot.ID, "agent_id": agentID, "owner_id": "", "agent_memory_content": "", "agent_memory_path": "", "connection_id": connection.ID, "notice": "Agent binding unavailable; using agent_b."}).WithSessionPrompt(agent.Prompt))
	} else if snapshot.PromptAddendum != agent.Prompt {
		r.bus.Publish(events.New(events.SessionUpdated, snapshot.ID, "", map[string]any{"session_id": snapshot.ID}).WithSessionPrompt(agent.Prompt))
	}
	return connection, true
}

func (r *Runner) currentConnection(s *session.Session) (*config.Connection, bool) {
	return r.connection(s.Snapshot().ConnectionID)
}

func connectionWithProfileThinking(connection config.Connection, profile config.Agent) config.Connection {
	control := connection.Reasoning.Control
	if control == "auto" {
		control = connection.Capabilities.ReasoningControl
	}
	connection.Reasoning.Enabled = connection.Reasoning.Enabled && control != "" && control != "none"
	if profile.Effort != "" && slices.Contains(connection.Reasoning.ValidEfforts, profile.Effort) {
		connection.Reasoning.Effort = profile.Effort
	}
	return connection
}

// connectionWithChatThinking applies the chat's own thinking level (item 3by) to one step's copy of
// the connection. A level the model does not offer is ignored. On a server that takes a thinking
// budget, low, medium and high send a quarter, half and all of the model's ceiling.
func connectionWithChatThinking(connection config.Connection, level string) config.Connection {
	if level == "" || !slices.Contains(connection.ThinkingLevels(), level) {
		return connection
	}
	connection.Reasoning.Enabled = level != "off"
	if level == "off" {
		return connection
	}
	if slices.Contains(connection.Reasoning.ValidEfforts, level) {
		connection.Reasoning.Effort = level
	}
	connection.Reasoning.MaxTokens = connection.Reasoning.TokenCap() * map[string]int{"low": 1, "medium": 2, "high": 4}[level] / 4
	return connection
}

func (r *Runner) Gate() *Gate { return r.gate }
func (r *Runner) SetDeliverer(fn func(*session.Session, string, []delivery.Source) delivery.Result) {
	r.deliver = fn
}
func (r *Runner) SetSessionRenamer(fn func(string, string, string) error) { r.renameSession = fn }
func (r *Runner) SetModelUnreachable(fn func(string, string))             { r.modelUnreachable = fn }
func (r *Runner) SetModelAnswered(fn func(string))                        { r.modelAnswered = fn }
func (r *Runner) SetManagedModel(fn func(context.Context, *config.Connection, string, string) (func(), error)) {
	r.managedModel = fn
}

func (r *Runner) SetReportedSlots(fn func(*config.Connection) (int, bool)) { r.reportedSlots = fn }
func (r *Runner) SetReportedWindow(fn func(*config.Connection) int)        { r.reportedWindow = fn }

func (r *Runner) connectionLimit(connection *config.Connection) int {
	if connection.MaxConcurrent > 0 {
		return connection.MaxConcurrent
	}
	// item 356: Evaluate's measured number, when he typed none
	if connection.Measurement != nil && connection.Measurement.RunsAtOnce > 0 {
		return connection.Measurement.RunsAtOnce
	}
	if r != nil && r.reportedSlots != nil {
		if slots, checked := r.reportedSlots(connection); checked {
			return max(1, slots)
		}
	}
	return max(1, connection.Capabilities.ReportedParallelCapacity())
}
func (r *Runner) SetTrustedFolderWriter(fn func([]string) error)          { r.trustFolders = fn }
func (r *Runner) SetSkillHost(host SkillHost)                             { r.skills = host }
func (r *Runner) SetQueuedBoundary(fn func(*session.Session, string))     { r.takeQueued = fn }
func (r *Runner) SetMessageReturn(fn func(*session.Session, string) bool) { r.returnMessage = fn }
func (r *Runner) BindDelegate(tool *tools.Delegate) {
	tool.SetRunner(r.runDelegate)
	tool.SetHelperTools(r.describeHelperTools)
}
func (r *Runner) SetDelegateFileCoordinator(value *tools.FileCoordinator) { r.delegateFiles = value }

func (r *Runner) id(prefix string) string { return fmt.Sprintf("%s-%d", prefix, r.ids.Add(1)) }

func helperReference(child *session.Session) string {
	return "helper-" + strings.TrimPrefix(child.ID, child.ParentSessionID+"-delegate-e-")
}

func (r *Runner) runDelegate(ctx context.Context, parent *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
	started := time.Now()
	parentState := parent.Snapshot()
	// the plan is checked before any connection approval or helper turn
	plan, err := r.planHelper(parent, request)
	if err != nil {
		return tools.DelegateResult{}, err
	}
	connectionID, connectionLabel, err := r.delegateConnection(ctx, parent, request.Connection)
	if err != nil {
		return tools.DelegateResult{}, err
	}
	if chosen, ok := r.cfg().Connection(connectionID); ok && !chosen.Capabilities.ToolCalls && (len(request.Tools) > 0 || plan.Grant != "") {
		return tools.DelegateResult{}, fmt.Errorf("the helper cannot have its tools: connection %s does not call tools", connectionLabel)
	}
	release, err := r.acquireDelegate(ctx, parent.ID, parentState.Run.RunID, connectionID)
	if err != nil {
		return tools.DelegateResult{}, err
	}
	defer release()
	workspace := parentState.WorkspaceDir
	var copy *helperCopy
	if request.Write {
		copy, err = newHelperCopy(workspace, delegateCopyFiles, delegateCopyBytes)
		if err != nil {
			return tools.DelegateResult{}, err
		}
		defer copy.Close()
		workspace = copy.Root
	}
	parentRoom := max(0, parentState.Budget.NCtx-guardedPromptTokens(parentState.Budget))
	childID := parent.ID + "-delegate-" + r.id("e")
	if helper := helperDeliveryFrom(ctx); helper != nil {
		childID = parent.ID + "-delegate-e-" + strings.TrimPrefix(helper.ref, "helper-")
		helper.mu.Lock()
		helper.started = time.Now()
		helper.lastAt = helper.started
		helper.mu.Unlock()
		wakeHelper(helper.wake)
	}
	child := &session.Session{
		ID: childID, Label: "delegate", Role: "e", AgentID: parentState.AgentID, OwnerID: parentState.OwnerID,
		ParentSessionID: parent.ID,
		ConnectionID:    connectionID, Workspace: workspace,
		SkillsRoot: parent.SkillsRoot, SkillStateRoot: parent.SkillStateRoot,
		AgentSkillsBase: parent.AgentSkillsBase,
		NetworkBoundary: parentState.NetworkBoundary, NetworkBoundarySet: true,
		MediaCapabilities: parentState.MediaCapabilities, MediaCapabilitiesSet: true, Runnable: true,
		Run: session.RunState{Status: "idle"}, Unattended: parent.Unattended, ToolsEnabled: map[string]bool{},
		ToolCalls: map[string]int{}, LastSeen: map[string]time.Time{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{},
		ReadGrant: plan.Grant,
	}
	child.AttachmentOwner = parent
	child.SetPermissions(parent.Permissions())
	for _, name := range plan.Tools {
		child.ToolsEnabled[name] = true
	}
	if request.Write {
		child.Scratch, child.IsolatedHelper = true, true
	}
	if parent.ExternalContentSeen() {
		child.MarkOutsideContent(parent.OutsideSource())
	}
	ref := helperReference(child)
	task := request.Task
	if len(request.Evidence) > 0 {
		earlier, err := r.helperEvidence(parent.ID, request.Evidence)
		if err != nil {
			return tools.DelegateResult{}, err
		}
		task = earlier + "\n\nTask:\n" + task
	}
	// 2rt check 13: the status that ends the activity is the settled outcome,
	// never an unconditional "completed".
	if helperDeliveryFrom(ctx) == nil {
		r.bus.Publish(events.New(events.DelegatedUsage, parent.ID, "", map[string]any{"child_id": child.ID, "ref": ref, "status": "running"}))
	}
	result := tools.DelegateResult{Ref: ref, Tools: plan.Tools, Grant: plan.GrantLabel}
	r.openHelperSteps(child.ID)
	defer r.closeHelperSteps(child.ID)
	if request.Connection != "" {
		result.Connection = connectionLabel
	}
	settle := func(outcome, reason string) {
		result.Outcome, result.Reason = outcome, reason
		result.Transcript = child.MessagesCopy()
		result.Checks, result.MoreChecks = tools.DelegateChecks(result.Transcript)
		result.DurationMS = time.Since(started).Milliseconds()
		result.ToolCalls = r.helperCallCount(child.ID)
		result.Untrusted = child.ExternalContentSeen()
		result.Steps, result.StepsDropped = r.helperStepsOf(child.ID)
		result.Tokens, result.Rate = helperTotals(result.Steps)
		if result.Summary == "" {
			result.Summary = lastAssistantSummary(result.Transcript)
		}
		r.keepHelperResult(parent.ID, result)
		if helperDeliveryFrom(ctx) == nil {
			r.bus.Publish(events.New(events.DelegatedUsage, parent.ID, "", map[string]any{"child_id": child.ID, "ref": ref, "status": outcome, "tool_calls": result.ToolCalls, "checks": len(result.Checks), "tokens": result.Tokens, "rate": result.Rate}))
		}
	}
	connection, ok := r.currentConnection(child)
	if !ok {
		err := fmt.Errorf("delegate connection %s is unavailable", child.ConnectionID)
		settle(tools.DelegateFailed, err.Error())
		return result, err
	}
	message, _ := r.makeMessage(ctx, connection, "user", task, "history", 0)
	child.Append(message)
	r.bus.Publish(events.New(events.MessageAppended, child.ID, "", map[string]any{"message": message, "parent_session_id": parent.ID}))
	ctx = context.WithValue(ctx, operatorReviewOwnerKey{}, operatorReviewOwner{chat: parent, runID: parentState.Run.RunID})
	reason, detail, _ := r.Run(ctx, child, r.id("delegate"))
	// keepUnfinished keeps what a stopped or failed writing helper wrote, aside in the
	// chat's folder, and says where: its copy is removed when it returns (item 35c)
	keepUnfinished := func() {
		if copy == nil {
			return
		}
		changed, aside, err := r.keepStoppedHelper(parent, child.ID, ref, copy)
		if err != nil {
			log.Printf("delegate: a stopped helper's files could not be kept: %v", err)
			return
		}
		if len(changed) > 0 {
			result.Files, result.Kept = helperFiles(aside, changed), aside
			result.Summary = realPaths(lastAssistantSummary(child.MessagesCopy()), copy.Root, aside)
		}
	}
	if ctx.Err() != nil && (reason != "done" || copy != nil) {
		keepUnfinished()
		result.Partial = true
		settle(tools.DelegateCancelled, "stopped before it finished")
		return result, ctx.Err()
	}
	if reason != "done" {
		keepUnfinished()
		err := fmt.Errorf("delegate stopped: %s: %s", reason, detail)
		settle(tools.DelegateFailed, reason+": "+detail)
		result.Partial = true
		return result, err
	}
	transcript := child.MessagesCopy()
	summary := lastAssistantSummary(transcript)
	if summary == "" {
		summary = "No summary was produced before the child stopped."
		result.Partial = true
	}
	if tokens, _ := r.count(ctx, connection, summary); ctx.Err() == nil && !result.Partial && parentRoom > 0 && tokens > parentRoom {
		message, _ := r.makeMessage(ctx, connection, "user", fmt.Sprintf("Tool access is now withdrawn. Rewrite your final answer within %d tokens and end on a complete sentence; do not request or call another tool.", parentRoom), "history", 0)
		child.Append(message)
		child.DisableTools()
		child.SetRun(session.RunState{Status: "idle"})
		if finalReason, finalDetail, _ := r.Run(ctx, child, r.id("delegate-fit")); finalReason != "done" {
			err := fmt.Errorf("delegate shorten stopped: %s: %s", finalReason, finalDetail)
			settle(tools.DelegateFailed, finalReason+": "+finalDetail)
			return result, err
		}
		summary = "[helper answer shortened to fit the parent context]\n" + lastAssistantSummary(child.MessagesCopy())
		result.Partial = true
	}
	result.Summary = summary
	if copy != nil {
		var err error
		result.Applied, result.Collided, result.Scratch, err = r.finishHelperCopy(ctx, parent, child.ID, ref, copy)
		if err != nil {
			keepUnfinished()
			settle(tools.DelegateFailed, "its files could not be applied: "+err.Error())
			return result, err
		}
		// item 35c: the result names where the files are now, not the removed copy
		place := copy.Source
		if len(result.Collided) > 0 {
			place, result.Kept = result.Scratch, result.Scratch
			result.Files = helperFiles(place, result.Collided)
		} else {
			result.Files = helperFiles(place, result.Applied)
		}
		result.Summary = realPaths(result.Summary, copy.Root, place)
		if len(result.Collided) > 0 {
			settle(tools.DelegateCollided, "its files were kept aside because the workspace changed meanwhile")
			return result, nil
		}
	}
	settle(tools.DelegateDone, "")
	return result, nil
}

func lastAssistantSummary(transcript []events.Message) string {
	for index := len(transcript) - 1; index >= 0; index-- {
		if transcript[index].Role == "assistant" && strings.TrimSpace(transcript[index].Content) != "" {
			return strings.TrimSpace(transcript[index].Content)
		}
	}
	return ""
}

// ReserveIDs moves the id counter past floor, so ids minted after a restart
// never repeat one a restored chat already holds.
func (r *Runner) ReserveIDs(floor int64) { reserveCounter(&r.ids, floor) }

func reserveCounter(counter *atomic.Int64, floor int64) {
	for {
		current := counter.Load()
		if current >= floor || counter.CompareAndSwap(current, floor) {
			return
		}
	}
}
func (r *Runner) AddUser(ctx context.Context, s *session.Session, text string) (events.Message, error) {
	return r.AddUserAttachments(ctx, s, text, nil)
}
func (r *Runner) AddUserAttachments(ctx context.Context, s *session.Session, text string, attachments []events.Attachment, requestIDs ...string) (events.Message, error) {
	message, err := r.QueueUserAttachments(ctx, s, text, attachments, requestIDs...)
	if err != nil {
		return events.Message{}, err
	}
	r.AppendUser(s, message)
	return message, nil
}
func (r *Runner) QueueUser(ctx context.Context, s *session.Session, text string) (events.Message, error) {
	return r.QueueUserAttachments(ctx, s, text, nil)
}
func (r *Runner) QueueUserAttachments(ctx context.Context, s *session.Session, text string, attachments []events.Attachment, requestIDs ...string) (events.Message, error) {
	connection, ok := r.refreshAgent(s)
	if !ok {
		return events.Message{}, fmt.Errorf("connection not found")
	}
	attachments = prepareNativeAttachmentsWithBudget(connection, s.Workspace, attachments, remainingNativeAttachmentBudget(connection, s.Workspace, s.MessagesCopy()))
	message := events.Message{ID: r.id("m"), Role: "user", Content: text, Category: "history", Attachments: append([]events.Attachment(nil), attachments...)}
	if s.Origin != "scheduled" && !session.IsScheduledRun(ctx) {
		now := r.prompt.calendarTime()
		message.PromptCalendar = fmt.Sprintf("Recorded local date: %s. Timezone: %s.", now.Format(time.DateOnly), promptTimezone(now))
	}
	if len(requestIDs) > 0 {
		message.RequestID = requestIDs[0]
	}
	tokens, estimated := r.count(ctx, connection, renderedUserText(connection, s, message))
	for _, attachment := range attachments {
		kind := attachmentKind(attachment)
		if attachment.Outcome == "" && nativeAttachment(connection, kind) && kind == attachmentfile.Image {
			tokens += int(nativeAttachmentCost(connection, s.Workspace, attachment))
		}
	}
	message.Tokens, message.Estimated = tokens, estimated
	return message, nil
}
func (r *Runner) AppendUser(s *session.Session, message events.Message) {
	_ = r.appendUserRecord(s, message)
}
func (r *Runner) appendUserRecord(s *session.Session, message events.Message) error {
	startNotice := s.AppendUser(message)
	// the chat takes its name from this message if it has none yet.
	// Once, from the user's own words, and never again by the harness.
	r.nameFromFirstMessage(s, message.Content)
	data := map[string]any{"message": message}
	if startNotice != "" {
		data["start_notice"] = startNotice
	}
	_, err := r.bus.PublishWithError(events.New(events.MessageAppended, s.ID, "", data))
	return err
}

func (r *Runner) Run(ctx context.Context, s *session.Session, runID string) (reason string, detail string, turns int) {
	return r.runWithRetries(ctx, s, runID, nil)
}

func (r *Runner) runWithRetries(ctx context.Context, s *session.Session, runID string, modelRetries *atomic.Int32) (reason string, detail string, turns int) {
	if s.Role != "e" {
		defer func() {
			r.delegateMu.Lock()
			delete(r.delegateCalls, s.ID+"\x00"+runID)
			r.delegateMu.Unlock()
		}()
	}
	return r.runInPhases(ctx, s, runID, modelRetries)
}

var messageLimitPattern = regexp.MustCompile(`(?i)(conversation too long:\s*\d+ messages\s*\(limit\s*(\d+)\)?|[^\r\n\"]*message[^\r\n\"]*limit[^\r\n\"]*)`)

// Recognize the server's size sentence independently of its HTTP status.
// Unrelated errors retain their ordinary handling.
func messageLimitError(err error) (int, string, bool) {
	if err == nil {
		return 0, "", false
	}
	match := messageLimitPattern.FindStringSubmatch(modelErrorMessage(err))
	if len(match) == 0 {
		return 0, "", false
	}
	limit := 0
	if len(match) > 2 {
		fmt.Sscanf(match[2], "%d", &limit)
	}
	if limit <= 1 {
		return 0, "", false
	}
	return limit, strings.TrimSpace(match[1]), true
}

// the byte cap a server names in its refusal. Two currencies appear in
// the user's own evidence -- `prompt too large: 401628 bytes (limit 400000)`
// and `conversation too long: 61 messages (limit 60)` -- and this reads the first.
var byteLimitPattern = regexp.MustCompile(`(?i)([^\r\n"]*?(?:too large|too long|exceeds)[^\r\n"]*?\d+\s*bytes[^\r\n"]*?\(limit\s*(\d+)\))`)

func byteLimitError(err error) (int, string, bool) {
	if err == nil {
		return 0, "", false
	}
	match := byteLimitPattern.FindStringSubmatch(modelErrorMessage(err))
	if len(match) < 3 {
		return 0, "", false
	}
	limit := 0
	fmt.Sscanf(match[2], "%d", &limit)
	if limit <= 1 {
		return 0, "", false
	}
	return limit, strings.TrimSpace(strings.Trim(match[1], `\"`)), true
}

func harnessOwnedChatPath(relative string) bool {
	clean := strings.ToLower(filepath.ToSlash(filepath.Clean(relative)))
	return clean == "chat.json" || clean == ".chat.json.tmp" ||
		clean == "attachments" || strings.HasPrefix(clean, "attachments/") ||
		clean == savedToolResultDir || strings.HasPrefix(clean, savedToolResultDir+"/")
}

func producedFileMetadata(s *session.Session, name string, args map[string]any) map[string]any {
	if name != "write_file" && name != "edit_file" {
		return nil
	}
	requested, _ := args["path"].(string)
	if requested == "" {
		return nil
	}
	root, err := s.WriteRoot(requested)
	if err != nil {
		return nil
	}
	resolved, err := tools.Resolve(root, requested)
	if err != nil {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == "." || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil
	}
	if session.SamePath(root, s.Workspace) {
		if evidence := delivery.VerifyOutput(root, relative, "workspace"); evidence != nil {
			return map[string]any{"file": evidence}
		}
	}
	return map[string]any{"file": map[string]any{"path": filepath.ToSlash(relative), "bytes": info.Size()}}
}

// pictureRead (item 384): read_file named a picture. A model that reads images is shown it on
// the tool's message, the way a browser screenshot is; any other model is told so in one line.
func pictureRead(s *session.Session, connection *config.Connection, item *runToolResult) {
	if item.call.Name != "read_file" || !strings.HasPrefix(item.content, tools.PicturePrefix) {
		return
	}
	requested := strings.TrimPrefix(item.content, tools.PicturePrefix)
	if cut := strings.LastIndex(requested, " ("); cut > 0 {
		requested = requested[:cut]
	}
	if !connection.NativeImageInput() {
		item.content = requested + " is a picture, and this model cannot see pictures."
		return
	}
	resolved, err := tools.Resolve(s.Workspace, requested)
	info, statErr := os.Stat(resolved)
	if err != nil || statErr != nil {
		item.content = requested + " is a picture outside this chat's folder, so it cannot be shown."
		return
	}
	item.metadata = mergeResultMetadata(item.metadata, map[string]any{"picture": map[string]any{"path": filepath.ToSlash(requested), "bytes": info.Size()}})
}

func browserScreenshotMetadata(s *session.Session, name, content string) map[string]any {
	if name != "shell" {
		return nil
	}
	const prefix = "browser screenshot: "
	line := strings.TrimSpace(content)
	if !strings.HasPrefix(line, prefix) {
		return nil
	}
	requested := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if !strings.EqualFold(filepath.Ext(requested), ".png") {
		return nil
	}
	resolved, err := tools.Resolve(s.Workspace, requested)
	if err != nil {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return map[string]any{"file": map[string]any{"path": filepath.ToSlash(requested), "bytes": info.Size()}}
}

func mergeResultMetadata(current, added map[string]any) map[string]any {
	if len(added) == 0 {
		return current
	}
	if current == nil {
		current = map[string]any{}
	}
	for key, value := range added {
		current[key] = value
	}
	return current
}

func toolResultEventData(turn int, callID, name, content, failureClass string, ok, operatorContext, untrusted bool, ms int64, tokens int, metadata map[string]any) map[string]any {
	data := map[string]any{
		"turn": turn, "call_id": callID, "name": name, "ok": ok,
		"operator_context": operatorContext, "untrusted": untrusted, "ms": ms,
		"bytes": len(content), "tokens": tokens, "preview": preview(content),
	}
	// a failed tool result carries a CLASS from a closed
	// vocabulary, so telemetry has something to send that is not free text. A
	// successful call has no class and the field is absent, not empty.
	if !ok {
		if !tools.ValidFailureClass(failureClass) {
			failureClass = ClassInternal
		}
		data["class"] = failureClass
		word, _ := metadata["refusal"].(string)
		if failure.ValidRefusal(name, word) {
			data["refusal"] = word
		} else if failureClass == ClassInvalidArgs {
			data["refusal"] = "other"
		}
	}
	for key, value := range metadata {
		if key != "class" && key != "refusal" {
			data[key] = value
		}
	}
	return data
}

func (r *Runner) executeTool(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) (final tools.CallOutcome) {
	save := r.outputSaver(s)
	ctx = tools.WithOutputSaver(ctx, save)
	defer func() {
		final.Content = tools.OutputText(final.Content, save)
		if raw, ok := final.Metadata["raw_output"].(string); ok {
			final.Metadata["raw_output"] = tools.OutputText(raw, save)
		}
	}()
	if name == "process" && args["action"] != "start" && tools.ProcessAction(args) == "start" {
		args = cloneMetadata(args)
		args["action"] = "start"
	}
	switch name {
	case "write_file", "edit_file", "shell", "run_script":
		var observed func() []tools.FileChange
		ctx, observed = tools.WithFileChanges(ctx)
		defer func() {
			changes := observed()
			if final.OK && (name == "write_file" || name == "edit_file") && changes == nil && final.Metadata["file_changes"] == nil {
				changes = []tools.FileChange{}
			}
			if final.OK && changes != nil {
				final.Metadata = mergeResultMetadata(final.Metadata, map[string]any{"file_changes": changes})
			}
		}()
	}
	if outputs, ok := args["deliverables"].([]any); ok && (name == "shell" || name == "run_script") {
		before := declaredOutputs(s.Workspace, outputs, r.cfg().Shell.TrustedFolders...)
		defer func() {
			if final.OK && ctx.Err() == nil {
				final.Metadata = mergeResultMetadata(final.Metadata, completedOutputs(before))
			}
		}()
	}
	processStart := name == "process" && args["action"] == "start"
	shellStart := name == "shell" || processStart
	if shellStart || name == "run_script" {
		choice := &commandDecision{name: name, args: args}
		ctx = context.WithValue(ctx, commandDecisionKey{}, choice)
		defer func() {
			if choice.denied && !final.OK {
				if final.Metadata["harness_note"] != nil {
					final.Content = commandDeniedByPerson + "\n" + final.Content
				} else {
					final.Content = commandDeniedByPerson
				}
			}
		}()
	}
	if name == "shell" || name == "run_script" || name == "search" || name == "search_text" || name == "image" {
		ctx = r.withToolProgress(ctx, s, runID, name, func() map[string]any { return args })
	}
	if path, ok := args["path"].(string); ok {
		if resolved := resolveNamedPath(path); resolved != path {
			args = cloneMetadata(args)
			args["path"] = resolved
		}
	}
	cfg := r.cfg()
	policy := permissionpolicy.Read()
	mode := s.Permissions()
	if !policy.Permits(mode) || policy.Locked && mode != policy.Initial() {
		return tools.CallOutcome{FailureClass: ClassDenied, Content: "Chat permissions are set by policy. Choose the permitted mode."}
	}
	eventArgs := sanitizedToolArguments(name, args)
	if name == "shell" || name == "run_script" || processStart && tools.DirectCommandText(args) != "" {
		ctx = r.reviewOperatorInvocation(ctx, s, runID, callID)
	}
	if cfg.Credentials.AskBeforeUse {
		text, _ := json.Marshal(eventArgs)
		callText := name + " " + string(text)
		if command, ok := args["command"].(string); ok {
			callText = command
		}
		ctx = tools.WithCredentialApproval(ctx, func(wait context.Context, entry credential.Entry, destination string) error {
			return r.gate.WaitCredential(wait, s, runID, callID, entry, destination, callText)
		})
	}
	if name == "call_service" {
		eventArgs["approval_action"] = callServiceApprovalAction(args)
		if service, ok := cfg.Services[fmt.Sprint(args["service"])]; ok && service.BaseURL != "" {
			eventArgs["approval_host"] = service.BaseURL
		} else if target, ok := args["service"].(string); ok {
			if parsed, err := url.Parse(target); err == nil && parsed.Host != "" {
				eventArgs["approval_host"] = parsed.Host
			}
		}
	}
	command, _ := args["command"].(string)
	if name == "call_service" || (name == "shell" && tools.DirectSSHCommand(command)) {
		ctx = tools.WithCredentialSetup(ctx, func(wait context.Context, needed *tools.CredentialNeeded, changed <-chan struct{}) error {
			return r.awaitCredentialSetup(wait, s, runID, needed, changed)
		})
	}
	path, _ := args["path"].(string)
	skillRead := (name == "read_file" || name == "list_dir" || name == "search" || name == "search_text" || name == "find_files") && s.IsSkillPath(path)
	captureRead := (name == "read_file" || name == "search") && s.IsCaptureIndex(path)
	if (skillRead || isSkillReference(path)) && r.skillsDisabled(ctx, s) {
		return tools.CallOutcome{FailureClass: ClassDenied, Content: config.SkillsDisabledMessage}
	}
	skillPath, skillName, skillMutation := tools.SkillMutation(name, args, s)
	if skillMutation {
		eventArgs["skill"] = skillName
		eventArgs["skill_path"] = skillPath
		decision, err := r.gate.WaitPolicyDecision(ctx, s, runID, callID, name, eventArgs)
		if err != nil {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: "error: call canceled"}
		}
		if !approvalGranted(decision) {
			return tools.CallOutcome{FailureClass: ClassDenied, Content: scheduledPolicyDenial(ctx, s)}
		}
	}
	if name == "ask" {
		return r.askTool(ctx, s, runID, callID, name, args)
	}
	if name == "ask_photo" {
		return r.askPhoto(ctx, s, runID, callID, args)
	}
	if name == "ask_network" {
		return r.askNetwork(ctx, s, runID, callID, args)
	}
	if mode == permissionpolicy.Contained && containedLocalService(name, args, cfg) {
		if args["run_as_user"] == true {
			return r.containedRunAsUser(ctx, s, runID, callID, name, args, policy)
		}
		return tools.CallOutcome{FailureClass: ClassDenied, Content: "This local connector requires an explicit Run as you request."}
	}
	if mode == permissionpolicy.Contained && containedTool(name) && !skillRead && !captureRead {
		if args["run_as_user"] == true {
			return r.containedRunAsUser(ctx, s, runID, callID, name, args, policy)
		}
		return r.containedCall(ctx, s, runID, callID, name, args, cfg)
	}
	if refused := r.approveTool(ctx, s, runID, callID, name, args, eventArgs, cfg, shellStart, processStart, skillMutation); refused != nil {
		return *refused
	}
	// A skill change already received an explicit answer above. Skip and
	// Contained retain their own execution paths.
	if mode == permissionpolicy.Ask && !skillMutation && (name == "write_file" || name == "edit_file") {
		if pending, needed := tools.OutsideFileMutation(ctx, s, path, cfg.Shell.TrustedFolders); needed {
			if !pending.OperatorOverrideAvailable {
				return pending
			}
			return r.operatorOverride(ctx, s, runID, callID, name, path, args, cfg, false, pending)
		}
	}
	var outcome tools.CallOutcome
	if skillRead || captureRead {
		outcome = r.callFileAsOperator(ctx, s, name, args)
	} else {
		outcome = r.callDetailed(ctx, s, name, args)
	}
	if !outcome.OperatorOverrideAvailable {
		return outcome
	}
	return r.operatorOverride(ctx, s, runID, callID, name, path, args, cfg, shellStart, outcome)
}

func (r *Runner) awaitCredentialSetup(ctx context.Context, s *session.Session, runID string, needed *tools.CredentialNeeded, changed <-chan struct{}) error {
	data := map[string]any{"kind": needed.Kind, "origin": needed.Origin, "name": needed.Name}
	if needed.ServiceSignIn {
		data["service_sign_in"] = true
	}
	r.bus.Publish(events.New(events.CredentialNeeded, s.ID, runID, data))
	if session.IsScheduledRun(ctx) {
		return fmt.Errorf("credential setup needs a response in Settings")
	}
	state := s.Snapshot().Run
	state.Status = "paused"
	s.SetRun(state)
	if r.gate.released != nil && ctx.Err() == nil {
		r.gate.released(s.ID, runID)
	}
	start := time.Now()
	r.setFlightStage(s.ID, runID, state.Turn, "wait_user")
	r.bus.Publish(events.New(events.Stage, s.ID, runID, map[string]any{"stage": "wait_user", "state": "enter", "turn": state.Turn, "credential_setup": true}))
	select {
	case <-changed:
	case <-ctx.Done():
	}
	r.bus.Publish(events.New(events.Stage, s.ID, runID, map[string]any{"stage": "wait_user", "state": "exit", "turn": state.Turn, "ms": time.Since(start).Milliseconds(), "credential_setup": true}))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r.gate.reacquire != nil {
		if err := r.gate.reacquire(ctx, s.ID, runID); err != nil {
			return err
		}
	}
	state.Status = "running"
	s.SetRun(state)
	return nil
}

// withToolProgress publishes a shell or script's output lines as transient progress, at most
// one each 250 ms, and to the parent chat when this is a delegated helper. args reads the
// call's arguments as they are when a line arrives, after executeTool has resolved them.
func (r *Runner) withToolProgress(ctx context.Context, s *session.Session, runID, name string, args func() map[string]any) context.Context {
	lastPublished := time.Time{}
	var progressMu sync.Mutex
	return tools.WithOutputObserver(ctx, func(line string) {
		progressMu.Lock()
		defer progressMu.Unlock()
		if time.Since(lastPublished) < 250*time.Millisecond || strings.ContainsRune(line, 0) {
			return
		}
		lastPublished = time.Now()
		r.bus.PublishTransient(events.New(events.ToolProgress, s.ID, runID, map[string]any{"name": name, "line": line}))
		if s.ParentSessionID != "" {
			r.bus.PublishTransient(events.New(events.DelegatedUsage, s.ParentSessionID, runID, map[string]any{"child_id": s.ID, "ref": helperReference(s), "status": "running", "tool": name, "target": shortActivityTarget(args()), "turn": s.Snapshot().Run.Turn, "live": true}))
		}
	})
}

// askTool puts the model's question to the operator and returns the answer.
func (r *Runner) askTool(ctx context.Context, s *session.Session, runID, callID, name string, args map[string]any) tools.CallOutcome {
	question, choices, err := r.tools.Question(s, name, args)
	if err != nil {
		return tools.CallOutcome{Content: "error: " + err.Error()}
	}
	answer, err := r.gate.WaitQuestion(ctx, s, runID, callID, question, choices)
	if err != nil {
		return tools.CallOutcome{Content: "error: question canceled"}
	}
	return tools.CallOutcome{Content: answer, OK: true}
}

// approveTool asks for whatever approval the call needs and records the grants an answer
// gives; it returns the outcome that ends the call when it is refused, else nil.
func (r *Runner) approveTool(ctx context.Context, s *session.Session, runID, callID, name string, args, eventArgs map[string]any, cfg config.Config, shellStart, processStart, skillMutation bool) *tools.CallOutcome {
	decision := "approve"
	var gateErr error
	isolatedMutation := s.IsolatedHelper && (name == "write_file" || name == "edit_file" || name == "shell" || name == "run_script")
	var proposedConnector tools.ConnectorChange
	var connectorChange bool
	if name == "call_service" {
		var err error
		proposedConnector, connectorChange, err = tools.ParseConnectorChange(args)
		if err != nil {
			return &tools.CallOutcome{Content: "error: " + err.Error()}
		}
	}
	if skillMutation {
		// Every skill mutation has already received its own decision above. A
		// chat- or run-scoped answer never turns into a standing skill grant.
	} else if isolatedMutation {
		// The helper changes only its disposable copy. The parent's ordinary
		// write approval is asked once, immediately before a clean return applies.
	} else if connectorChange {
		if err := r.connectorCardArgs(ctx, cfg, eventArgs, proposedConnector); err != nil {
			return &tools.CallOutcome{Content: "error: " + err.Error()}
		}
		decision, gateErr = r.gate.WaitPolicyDecision(ctx, s, runID, callID, name, eventArgs)
	} else if shellStart && r.hasShellGrant(s.ID, runID, shellGrantPolicy, "") {
		// The operator already approved shell calls for this run or chat.
	} else if name == "process" && !processStart && cfg.Approval.Mode != config.ApprovalModeAll {
		// Managing a process already approved for this run is not a new execution.
	} else if !r.hasPolicyChatGrant(s.ID, policyChatKey(name, args)) && r.tools.PolicyApprovalRequired(name, cfg.Approval.Mode, args) {
		decision, gateErr = r.gate.WaitPolicyDecision(ctx, s, runID, callID, name, eventArgs)
	} else if r.hasPolicyChatGrant(s.ID, policyChatKey(name, args)) {
		// The operator already allowed this policy-governed action for the chat.
	} else {
		decision, gateErr = r.gate.WaitDecision(ctx, s, runID, callID, name, eventArgs)
	}
	if gateErr != nil {
		// rules: Approval interrupted
		return &tools.CallOutcome{FailureClass: ClassDenied, Content: "error: call canceled"}
	}
	if !approvalGranted(decision) {
		return &tools.CallOutcome{FailureClass: ClassDenied, Content: scheduledPolicyDenial(ctx, s)}
	}
	if shellStart && decision == "run" {
		r.grantShellRun(s, runID, shellRunGrant{Rule: shellGrantPolicy, Identity: "operator"})
	}
	if shellStart && decision == "session" {
		r.grantShellSession(s, runID, shellRunGrant{Rule: shellGrantPolicy, Identity: "operator"})
	}
	if decision == "session" && !connectorChange && !skillMutation {
		r.grantPolicyChat(s.ID, policyChatKey(name, args))
	}
	return nil
}

// connectorCardArgs puts a connector proposal's credential, origins and OpenAPI operations on its card.
func (r *Runner) connectorCardArgs(ctx context.Context, cfg config.Config, eventArgs map[string]any, proposedConnector tools.ConnectorChange) error {
	// a proposal that BINDS A CREDENTIAL, or that moves a bound
	// connector to another address, says so on this card in those words — the
	// credential's name and the exact origin it would be sent to. Nothing binds or
	// moves silently, and the card is the existing one.
	if strings.HasPrefix(strings.TrimSpace(proposedConnector.Service.Auth), "stored:") || strings.HasPrefix(strings.TrimSpace(proposedConnector.Service.Auth), "entra:") {
		auth := strings.TrimSpace(proposedConnector.Service.Auth)
		kind := "stored"
		if strings.HasPrefix(auth, "entra:") {
			kind = "entra"
		}
		eventArgs["connector_credential"] = strings.TrimSpace(strings.TrimPrefix(auth, kind+":"))
		eventArgs["connector_credential_kind"] = kind
		if proposedConnector.Entra != nil {
			eventArgs["connector_entra_tenant"] = proposedConnector.Entra.Tenant
			eventArgs["connector_entra_client_id"] = proposedConnector.Entra.ClientID
			eventArgs["connector_entra_scopes"] = proposedConnector.Entra.Scopes
		}
		if origin, originErr := credential.NormalizeOrigin(proposedConnector.Service.BaseURL); originErr == nil {
			eventArgs["connector_origin"] = origin
			if existing, present := cfg.Services[proposedConnector.Name]; present {
				if previous, previousErr := credential.NormalizeOrigin(existing.BaseURL); previousErr == nil && previous != origin {
					eventArgs["connector_previous_origin"] = previous
				}
			}
		} else {
			return originErr
		}
	}
	// a proposal that names an OpenAPI document is shown on THIS card,
	// with the operations it would enable and what the document says its own auth
	// wants. The fetch happens once and is read again when the operator approves.
	if proposedConnector.Service.OpenAPI != nil {
		_, document, loadErr := tools.LoadServiceDocument(ctx, proposedConnector.Service.OpenAPI.Source)
		if loadErr != nil {
			return loadErr
		} else if enabled, enabledErr := document.Enabled(proposedConnector.Service.OpenAPI.Operations); enabledErr != nil {
			return enabledErr
		} else {
			lines := make([]string, 0, len(enabled))
			for _, operation := range enabled {
				lines = append(lines, operation.Line())
			}
			eventArgs["connector_operations"] = lines
			eventArgs["connector_document_auth"] = document.Auth
		}
	}
	return nil
}

// operatorOverride offers a refused call to the operator's identity, and reruns it
// once as the operator when he allows it.
func (r *Runner) operatorOverride(ctx context.Context, s *session.Session, runID, callID, name, path string, args map[string]any, cfg config.Config, shellStart bool, outcome tools.CallOutcome) tools.CallOutcome {
	command, _ := args["command"].(string)
	if command == "" {
		command = tools.DirectCommandText(args)
	}
	subject := "tool call"
	scope := "rerun this exact tool call once"
	if shellStart || name == "run_script" {
		subject = "command"
		scope = "rerun this exact command once"
	}
	overrideID := callID + ":operator"
	overrideArgs := map[string]any{
		"identity": "Current Windows user",
		"reason":   outcome.OperatorOverrideReason,
		"scope":    scope,
	}
	if command != "" {
		overrideArgs["command"] = command
		raw, _ := json.Marshal(args)
		overrideArgs["command_scope"] = fmt.Sprintf("%x", sha256.Sum256(raw))
		if args["environment"] != nil {
			overrideArgs["environment"] = "[redacted]"
		}
	}
	if path != "" {
		overrideArgs["path"] = path
	}
	outsideFolders, _ := outcome.Metadata["outside_folders"].([]string)
	if len(outsideFolders) > 0 {
		overrideArgs["outside_folders"] = outsideFolders
	}
	outsideCard, _ := outcome.Metadata["outside_folder_card"].(bool)
	if outsideCard {
		overrideArgs["outside_folder_card"] = true
	}
	// cold review: run_script has no command or path argument, so
	// its card showed nothing of what would run as the operator.
	if source, _ := args["source"].(string); name == "run_script" && source != "" {
		overrideArgs["source"] = source
		if language, _ := args["language"].(string); language != "" {
			overrideArgs["language"] = language
		}
	}
	overrideDecision := "deny"
	var overrideErr error
	reviewedWorkspace := ""
	reuseReview := false
	if outsideCard && r.hasOutsideChatGrant(s.ID, outsideFolders) {
		overrideDecision = "once"
	} else {
		if (name == "shell" || name == "run_script" || name == "process" && tools.DirectCommandText(args) != "") && cfg.Shell.ConfirmUntrustedOperator() && s.ExternalContentSeen() && !untrustedConfirmOff(ctx, s) {
			reviewedWorkspace, _ = s.WorkspaceLocation()
			if requested, ok := args["working_directory"].(string); ok && requested != "" && tools.DirectCommandText(args) != "" {
				if !filepath.IsAbs(requested) {
					requested = filepath.Join(reviewedWorkspace, requested)
				}
				reviewedWorkspace = filepath.Clean(requested)
			}
			for key, value := range operatorReviewArgs(name, reviewedWorkspace, args) {
				overrideArgs[key] = value
			}
			reuseReview = true
		}
		if reuseReview {
			overrideDecision, overrideErr = r.waitOperatorReview(ctx, s, runID, overrideID, name+".operator_override", overrideArgs)
		} else {
			overrideDecision, overrideErr = r.gate.WaitBoundaryDecision(ctx, s, runID, overrideID, name+".operator_override", overrideArgs)
		}
	}
	if overrideErr != nil {
		outcome.OK, outcome.UserContext = false, false
		outcome.FailureClass = ClassDenied
		outcome.Metadata = withHarnessNote(outcome.Metadata, "outside-folder access canceled")
		outcome.Content = withModelNote(outcome.Content, "outside-folder access canceled")
		return outcome
	}
	if !approvalGranted(overrideDecision) {
		log.Printf("%s outside-folder access denied: session=%s call=%s command=%q path=%q", name, s.ID, callID, command, path)
		outcome.OK, outcome.UserContext = false, false
		outcome.FailureClass = ClassDenied
		outcome.Metadata = withHarnessNote(outcome.Metadata, "outside-folder access was offered and denied by the user")
		outcome.Content = withModelNote(outcome.Content, "outside-folder access was offered and denied by the user")
		return outcome
	}
	if reuseReview {
		ctx = tools.WithReviewedOperatorCall(ctx, name, reviewedWorkspace, args)
	}
	if outsideCard && tools.DirectCommandText(args) != "" {
		ctx = tools.WithDirectFolderApproval(ctx, args)
	}
	outsideScope, trustNote := overrideDecision, ""
	if len(outsideFolders) > 0 {
		// a yes is acted on. A folder that cannot be kept as
		// trusted still runs this once; the note says it was not kept.
		// item 36d: never silent — the card's line, the journal and the harness note say why
		if outsideScope == "folder" {
			var err error = config.NewTrustFailure("unavailable", nil, "")
			if r.trustFolders != nil {
				err = r.trustFolders(outsideFolders)
			}
			if err != nil {
				outsideScope = "folder not kept"
				var failure *config.TrustFailure
				if !errors.As(err, &failure) {
					failure = config.NewTrustFailure("save", err, "")
				}
				trustNote = failure.Reason()
				log.Printf("outside-folder trust not kept: session=%s call=%s step=%s class=%s", s.ID, callID, failure.Step, failure.Class)
				if r.bus != nil {
					r.bus.Publish(events.New(events.ApprovalDecided, s.ID, runID, map[string]any{"call_id": overrideID, "decision": "folder_not_kept", "trust_step": failure.Step, "trust_failure": failure.Class, "reason": trustNote}))
				}
			}
		}
		if outsideCard && overrideDecision == "session" {
			if s.Permissions() == "skip" {
				for _, folder := range outsideFolders {
					if !r.grantPolicyChat(s.ID, outsideFolderChatGrant+"\x00"+folder) {
						outsideScope = "folder not kept"
						trustNote = "not kept (chat approval limit)"
					}
				}
			} else {
				r.grantPolicyChat(s.ID, outsideFolderChatGrant)
			}
		}
		if outsideCard || strings.HasPrefix(outsideScope, "folder") {
			overrideDecision = "once"
		}
	}
	log.Printf("SECURITY: %s outside-folder access approved: session=%s call=%s command=%q path=%q", name, s.ID, callID, command, path)
	override := r.tools.CallAsOperatorOutcome(ctx, s, name, args)
	overrideContent := override.Content
	outcome.FailureClass = override.FailureClass
	if override.OK {
		if strings.TrimSpace(overrideContent) == "" {
			overrideContent = "the tool completed with no output"
		}
		outcome.Content, outcome.OK, outcome.UserContext = overrideContent, true, true
		note := "outside-folder access succeeded; exact " + subject + " rerun once"
		if outsideCard || strings.HasPrefix(outsideScope, "folder") {
			scope := map[string]string{"approve": "just once", "once": "just once", "session": "for this chat", "folder": "always allowed", "folder not kept": "just once; the folder was " + trustNote}[outsideScope]
			note = "outside-folder access allowed (" + scope + ")"
		}
		outcome.Metadata = withHarnessNote(outcome.Metadata, note)
		return outcome
	}
	// A shell or script that started as the operator and returned a non-zero
	// exit is an execution failure, not a failed identity override. Preserve the
	// interpreter's own error without teaching the model that the retry itself
	// could not be made. Launch/identity failures do not have this shape and keep
	// the harness note below.
	if (shellStart || name == "run_script") && strings.HasPrefix(overrideContent, "error: command failed\nexit=") {
		outcome.Content, outcome.OK, outcome.UserContext = overrideContent, false, true
		return outcome
	}
	outcome.Content, outcome.OK, outcome.UserContext = overrideContent, false, true
	outcome.Metadata = withHarnessNote(outcome.Metadata, "outside-folder access was attempted but failed")
	outcome.Content = withModelNote(outcome.Content, "outside-folder access was attempted but failed")
	return outcome
}

func callServiceApprovalAction(args map[string]any) string {
	if system, ok := args["credential_lookup"].(string); ok {
		return "Look up saved credential metadata for " + system
	}
	service, _ := args["service"].(string)
	method, _ := args["method"].(string)
	path, _ := args["path"].(string)
	if operation, _ := args["operation"].(string); strings.TrimSpace(operation) != "" {
		return fmt.Sprintf("Service %s operation %s", service, operation)
	}
	return fmt.Sprintf("Service %s %s %s", service, strings.ToUpper(method), path)
}

func guardModelToolCalls(calls []events.ToolCall, offered map[string]bool) ([]events.ToolCall, []string) {
	kept, lines := make([]events.ToolCall, 0, len(calls)), []string{}
	seen := map[string]bool{}
	for _, call := range calls {
		if !offered[call.Name] {
			lines = append(lines, "dropped tool call "+call.Name+": name was not offered")
			continue
		}
		key := call.Name + "\x00" + call.Arguments
		if seen[key] {
			lines = append(lines, "collapsed duplicate "+call.Name+" tool call")
			continue
		}
		seen[key] = true
		kept = append(kept, call)
	}
	return kept, lines
}

// withModelNote tells the model what happened to a call that did not succeed
// (cold review): a denied, canceled or failed override is an error,
// not file content, and a model that is not told retries and prompts again. A
// successful rerun's content stays exactly what the tool returned.
func withModelNote(content, note string) string {
	return content + "\n\n[harness: " + note + "]"
}

// withHarnessNote records what the harness did around a tool call as a result
// field, rendered as its own harness line. prepended to the content,
// the note was read by the model as the first line of the file it had asked for.
func withHarnessNote(metadata map[string]any, note string) map[string]any {
	next := cloneMetadata(metadata)
	if next == nil {
		next = map[string]any{}
	}
	next["harness_note"] = note
	return next
}

func (r *Runner) callFileAsOperator(ctx context.Context, s *session.Session, name string, args map[string]any) tools.CallOutcome {
	outcome := r.tools.CallAsOperatorOutcome(ctx, s, name, args)
	if outcome.OK && strings.TrimSpace(outcome.Content) == "" {
		outcome.Content = "the tool completed with no output"
	}
	outcome.UserContext = true
	return outcome
}

func (r *Runner) callDetailed(ctx context.Context, s *session.Session, name string, args map[string]any) (outcome tools.CallOutcome) {
	return r.tools.CallDetailed(ctx, s, name, args)
}

func (r *Runner) stage(s *session.Session, runID string, turn int, name string, fn func()) {
	r.stageReason(s, runID, turn, name, "", fn)
}

// stageReason is stage with the reason the status line names (item 3c0: "merge_summaries").
func (r *Runner) stageReason(s *session.Session, runID string, turn int, name, reason string, fn func()) {
	start := time.Now()
	r.setFlightStage(s.ID, runID, turn, name)
	enter := map[string]any{"stage": name, "state": "enter", "turn": turn, "ms": 0}
	if reason != "" {
		enter["reason"] = reason
	}
	r.bus.Publish(events.New(events.Stage, s.ID, runID, enter))
	if s.ParentSessionID != "" {
		r.bus.PublishTransient(events.New(events.DelegatedUsage, s.ParentSessionID, runID, map[string]any{"child_id": s.ID, "ref": helperReference(s), "status": "running", "stage": name, "turn": turn, "live": true}))
	}
	fn()
	r.bus.Publish(events.New(events.Stage, s.ID, runID, map[string]any{"stage": name, "state": "exit", "turn": turn, "ms": time.Since(start).Milliseconds()}))
}
func shortActivityTarget(args map[string]any) string {
	for _, key := range []string{"path", "pattern", "command", "executable", "service", "task"} {
		if value, _ := args[key].(string); strings.TrimSpace(value) != "" {
			value = strings.Join(strings.Fields(value), " ")
			if len(value) > 80 {
				value = value[:77] + "…"
			}
			return value
		}
	}
	return ""
}
func (r *Runner) makeMessage(ctx context.Context, p *config.Connection, role, content, category string, turn int) (events.Message, error) {
	tokens, estimated := r.count(ctx, p, content)
	return events.Message{ID: r.id("m"), Role: role, Content: content, Category: category, Tokens: tokens, Estimated: estimated, Turn: turn}, nil
}

func preserveReasoning(connection *config.Connection) bool {
	return connection.Reasoning.Preserve
}

func (r *Runner) appendHarnessLine(ctx context.Context, connection *config.Connection, s *session.Session, runID string, turn int, content string) {
	message, _ := r.makeMessage(ctx, connection, llm.RoleHarness, content, "history", turn)
	s.Append(message)
	r.bus.Publish(events.New(events.MessageAppended, s.ID, runID, map[string]any{"message": message}))
}
func (r *Runner) count(ctx context.Context, p *config.Connection, text string) (int, bool) {
	if p.Capabilities.Tokenize {
		countCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		client := llm.New(p)
		count, err := client.Tokenize(countCtx, text, false)
		if err == nil {
			return count, false
		}
	}
	return estimatedTokenCount(text), true
}

func estimatedTokenCount(text string) int {
	return int(math.Ceil(float64(len([]rune(text))) / 3.6))
}

func modelUnavailable(connection *config.Connection, err error) (string, bool) {
	// a canceled request says nothing about the model.
	if err == nil || errors.Is(err, context.Canceled) {
		return "", false
	}
	if llm.TransportKindOf(err) != llm.TransportDial {
		return "", false
	}
	return modelHost(connection), true
}

func (r *Runner) publishModelUnreachable(s *session.Session, runID string, connection *config.Connection, err error) bool {
	host, unavailable := modelUnavailable(connection, err)
	if !unavailable {
		return false
	}
	r.bus.Publish(events.New(events.ModelUnreachable, s.ID, runID, map[string]any{"connection_id": connection.ID, "host": host, "detail": err.Error()}))
	if r.modelUnreachable != nil {
		r.modelUnreachable(s.ID, connection.ID)
	}
	return true
}

func modelHost(connection *config.Connection) string {
	host := strings.TrimSpace(connection.BaseURL)
	if endpoint, parseErr := url.Parse(host); parseErr == nil && endpoint.Host != "" {
		host = endpoint.Host
	}
	return host
}

// modelLoad is what the model server last said about the model while a call waited (item 38f):
// the signal is the endpoint that answered and the state one of loading, loaded, unloaded,
// failed or no_answer, or no_signal when no endpoint says anything about loading.
type modelLoad struct{ Signal, State string }

// askModelLoad asks one signal. ok is false when the answer says nothing about loading.
func askModelLoad(ctx context.Context, client *llm.Client, model, signal string, known bool) (modelLoad, bool) {
	path := map[string]string{"models_status": "/v1/models", "running": "/running", "health": "/health"}[signal]
	raw, status, err := client.DoJSON(ctx, "GET", path, nil)
	if err != nil || status == 0 {
		return modelLoad{signal, "no_answer"}, known
	}
	var listed struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
		Running []struct {
			Model string `json:"model"`
			State string `json:"state"`
		} `json:"running"`
	}
	_ = json.Unmarshal(raw, &listed)
	switch signal {
	case "models_status":
		for _, item := range listed.Data {
			if item.ID == model && item.Status.Value != "" {
				state := item.Status.Value
				if state != "loading" && state != "loaded" && state != "unloaded" {
					state = "failed"
				}
				return modelLoad{signal, state}, true
			}
		}
	case "running":
		if status == 200 && listed.Running != nil {
			for _, item := range listed.Running {
				if item.Model == model && item.State == "starting" {
					return modelLoad{signal, "loading"}, true
				}
				if item.Model == model && item.State == "ready" {
					return modelLoad{signal, "loaded"}, true
				}
			}
			return modelLoad{signal, "unloaded"}, true
		}
	case "health":
		if status == 503 && strings.Contains(strings.ToLower(string(raw)), "loading model") {
			return modelLoad{signal, "loading"}, true
		}
		if status == 200 && known {
			return modelLoad{signal, "loaded"}, true
		}
	}
	return modelLoad{signal, "no_answer"}, known && status != 200
}

// watchConnectionModelLoading asks the server every interval, while a call waits, whether it is
// loading the model: a llama-server router's model status, llama-swap's running list, or a single
// llama-server's /health. The first signal that answers is the one asked from then on. Servers
// with no loading signal (ollama, vllm) are not asked.
func watchConnectionModelLoading(ctx context.Context, client *llm.Client, connection *config.Connection, every time.Duration, report func(modelLoad)) {
	if kind := connection.Capabilities.Server; kind == "ollama" || kind == "vllm" {
		return
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	signal := ""
	// a server not recorded as llama.cpp is first asked after one interval, so a reply that
	// comes at once is never questioned and a server that answers every path is left alone
	if connection.Capabilities.Server != "llama.cpp" {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	for {
		signals := []string{"models_status", "running", "health"}
		if signal != "" {
			signals = []string{signal}
		}
		heard := false
		for _, candidate := range signals {
			if load, ok := askModelLoad(ctx, client, connection.Model, candidate, signal != ""); ok && ctx.Err() == nil {
				signal, heard = candidate, true
				report(load)
				break
			}
		}
		if !heard && ctx.Err() == nil {
			report(modelLoad{State: "no_signal"}) // once: the caller reports changes only
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Runner) textTokens(ctx context.Context, p *config.Connection, text string) int {
	value, _ := r.count(ctx, p, text)
	return value
}
func (r *Runner) PublishBudget(ctx context.Context, s *session.Session) {
	p, ok := r.currentConnection(s)
	if !ok {
		return
	}
	p, _, windowErr := r.resolveContextWindow(ctx, p)
	if windowErr != nil {
		r.operationalError(s, "", "budget", windowErr)
		return
	}
	budget, err := r.measureSession(ctx, p, s, nil, false)
	if err != nil {
		r.operationalError(s, "", "budget", err)
		r.publishModelUnreachable(s, "", p, err)
		return
	}
	r.bus.Publish(events.New(events.BudgetEvent, s.ID, "", budget))
}

// SetRecordDirectory connects the selected profile's generated record index.
func (r *Runner) SetRecordDirectory(index func(string, string) (string, error)) {
	r.recordDirectory = index
}

func (r *Runner) withRecordDirectory(system string, s *session.Session) (string, error) {
	if r.recordDirectory == nil || !r.cfg().Memory.Enabled {
		return system, nil
	}
	index, err := r.recordDirectory(s.OwnerIDCopy(), s.MemoryFolder())
	if err != nil {
		return "", err
	}
	if index == "" {
		return system, nil
	}
	return system + "\n\n" + index, nil
}

func (r *Runner) measureSession(ctx context.Context, p *config.Connection, s *session.Session, currentReasoning map[string]bool, mark bool) (events.Budget, error) {
	enabled := s.EnabledTools()
	toolNames := r.tools.ForSession(s).Names(enabled)
	schemas := r.tools.ForSession(s).Schemas(enabled)
	base := r.prompt.RenderSkillParts(p, s, toolNames, "", "")
	project := r.prompt.RenderSkillParts(p, s, toolNames, s.ProjectBlock, "")
	skillsBlock := r.skillIndex(s, r.skillsDisabled(ctx, s))
	skillsSystem := r.prompt.RenderSkillParts(p, s, toolNames, s.ProjectBlock, skillsBlock)
	memoryBlock := s.WorkspaceMemory()
	workspaceMemory := r.prompt.RenderSkillParts(p, s, toolNames, s.ProjectBlock, skillsBlock, memoryBlock, "")
	system := r.prompt.RenderSkillParts(p, s, toolNames, s.ProjectBlock, skillsBlock, memoryBlock, s.AgentMemory())
	system, indexErr := r.withRecordDirectory(system, s)
	if indexErr != nil {
		return events.Budget{}, indexErr
	}
	// As the run's own assembly does, harness abort records lead the list: a
	// system-role record mid-history is refused by chat templates.
	all := s.MessagesCopy()
	records := make([]events.Message, 0, len(all))
	for _, message := range all {
		if isHarnessAbortRecord(message) {
			records = append(records, abortRequestSummary(message))
		}
	}
	for _, message := range all {
		if !isHarnessAbortRecord(message) {
			records = append(records, message)
		}
	}
	messages := make([]llm.Message, 0, len(records))
	current := runningTurnIDs(records, s.RunPin())
	for _, message := range records {
		message = r.revalidateRecall(ctx, s, message)
		converted := requestMessageAt(p, s, message, current[message.ID])
		if preserveReasoning(p) {
			converted.ReasoningContent = message.Reasoning
		}
		messages = append(messages, converted)
	}
	messages, records, _ = prepareRequestHistory(messages, records)
	return r.budget.Measure(ctx, p, s, r.cfg().Context, budgetInput{SystemBase: base, SystemProject: project, SystemSkills: skillsSystem, SystemWorkspaceMemory: workspaceMemory, System: system, WithoutToolSystems: r.withoutToolSystems(p, s, enabled, memoryBlock, nil), Schemas: schemas, AllSchemas: r.tools.AllSchemas(), Messages: messages, Records: records}, mark)
}

func (r *Runner) withoutToolSystems(p *config.Connection, s *session.Session, enabled map[string]bool, memory string, facts *EffectiveRequestFacts) map[string]string {
	out := map[string]string{}
	for _, name := range r.tools.ForSession(s).Names(enabled) {
		without := make(map[string]bool, len(enabled))
		for candidate, value := range enabled {
			without[candidate] = value
		}
		without[name] = false
		if facts != nil {
			out[name] = r.prompt.renderRequestParts(*facts, true, p, s, r.tools.ForSession(s).Names(without), s.ProjectBlock, "", memory)
		} else {
			out[name] = r.prompt.Render(p, s, r.tools.ForSession(s).Names(without), memory)
		}
	}
	return out
}

func (r *Runner) operationalError(s *session.Session, runID, where string, err error) {
	r.bus.Publish(events.New(events.Error, s.ID, runID, map[string]any{"where": where, "message": err.Error()}))
}

// connectionKind is /2q6's provider word: local, or somebody's api.
func connectionKind(connection *config.Connection) string {
	if isLoopbackEndpoint(connection.BaseURL) {
		return "local"
	}
	return "api"
}

var (
	refusalStatus = regexp.MustCompile(`HTTP (\d{3})`)
	refusalType   = regexp.MustCompile(`"type"\s*:\s*"([A-Za-z_]{1,48})"`)
)

// serverRefusal reads an HTTP refusal's status and the server's error type
// word out of a model call's error; zero when the error was not a refusal.
func serverRefusal(err error) (int, string) {
	if failure := llm.StreamFailureOf(err); failure != nil {
		if failure.Kind == llm.StreamRefused && failure.Status >= 400 {
			return failure.Status, failure.ProviderType
		}
		return 0, ""
	}
	if err == nil {
		return 0, ""
	}
	text := err.Error()
	match := refusalStatus.FindStringSubmatch(text)
	if match == nil {
		return 0, ""
	}
	status := 0
	fmt.Sscanf(match[1], "%d", &status)
	kind := ""
	if typed := refusalType.FindStringSubmatch(text); typed != nil {
		kind = typed[1]
	}
	return status, kind
}

func retryableModelCall(err error) bool {
	if _, matched := sizeRefusalSentence(err); matched {
		return false
	}
	if llm.StreamFailureOf(err).Transient() {
		return true
	}
	if llm.TransportKindOf(err) != "" {
		return true
	}
	status, _ := serverRefusal(err)
	// item 38g: a 500 is tried again like 502-504, unless it says the prompt does not fit
	if _, overflow := windowLimitError(err); overflow || promptDoesNotFit.MatchString(fmt.Sprint(err)) {
		return false
	}
	return status == 500 || status == 502 || status == 503 || status == 504 || status == 529
}

var promptDoesNotFit = regexp.MustCompile(`(?i)context (length|size|window)|too many tokens|prompt is too long|exceeds the`)

// shortHash names a text without carrying it: eight hex characters.
func shortHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:4])
}

func requestParams(p *config.Connection, maxTokens int) map[string]any {
	s := p.Sampling.Nonthinking
	if p.Reasoning.Enabled {
		s = p.Sampling.Thinking
	}
	control := p.Reasoning.Control
	if control == "auto" {
		control = p.Capabilities.ReasoningControl
	}
	return map[string]any{"temperature": s.Temperature, "top_p": s.TopP, "top_k": s.TopK, "min_p": s.MinP, "presence_penalty": s.PresencePenalty, "repeat_penalty": s.RepeatPenalty, "max_tokens": maxTokens, "reasoning": map[string]any{"control": control, "effort": p.Reasoning.Effort, "enabled": p.Reasoning.Enabled, "preserve": p.Reasoning.Preserve, "max_tokens": p.Reasoning.MaxTokens}}
}

var windowLimitPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)exceeds the available context size \((\d+) tokens\)`),
	regexp.MustCompile(`(?i)maximum context length is (\d+) tokens`),
}

func windowLimitError(err error) (int, bool) {
	for _, pattern := range windowLimitPatterns {
		match := pattern.FindStringSubmatch(fmt.Sprint(err))
		window := 0
		if len(match) == 2 {
			fmt.Sscanf(match[1], "%d", &window)
		}
		if window > 0 {
			return window, true
		}
	}
	return 0, false
}

func sizeRefusalSentence(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	_, sentence, matched := byteLimitError(err)
	if !matched {
		_, sentence, matched = messageLimitError(err)
	}
	if !matched && !tokenWindowRefusal(err) {
		return "", false
	}
	text := modelErrorMessage(err)
	if start := strings.Index(text, "{"); start >= 0 {
		var body struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal([]byte(text[start:]), &body) == nil {
			var message string
			if json.Unmarshal(body.Error, &message) == nil && message != "" {
				return message, true
			}
			var detail struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(body.Error, &detail) == nil && detail.Message != "" {
				return detail.Message, true
			}
		}
	}
	if sentence != "" {
		return sentence, true
	}
	return text, true
}

func modelErrorMessage(err error) string {
	if failure := llm.StreamFailureOf(err); failure != nil && failure.Kind == llm.StreamRefused {
		return failure.RefusalMessage()
	}
	return err.Error()
}

func tokenWindowRefusal(err error) bool {
	if failure := llm.StreamFailureOf(err); failure != nil && (failure.ProviderType == "exceed_context_size_error" || failure.ProviderType == "context_length_exceeded") {
		return true
	}
	text := strings.ToLower(fmt.Sprint(err))
	return strings.Contains(text, "context") && (strings.Contains(text, "window") || strings.Contains(text, "context length") || strings.Contains(text, "context size")) &&
		(strings.Contains(text, "exceed") || strings.Contains(text, "too long") || strings.Contains(text, "maximum"))
}

func (r *Runner) resolveContextWindow(ctx context.Context, connection *config.Connection) (*config.Connection, string, error) {
	if r.reportedWindow != nil {
		if available := r.reportedWindow(connection); available > 0 {
			resolved := *connection
			resolved.Context = connection.Context.WithAvailableWindow(available)
			return &resolved, "verified per-request window", nil
		}
	}
	return resolveContextWindow(ctx, connection)
}

func resolveContextWindow(ctx context.Context, connection *config.Connection) (*config.Connection, string, error) {
	if connection.Context.NCtx > 0 {
		return connection, "connection context size", nil
	}
	resolved := *connection
	if connection.Capabilities.NCtx > 0 {
		resolved.Context.NCtx = connection.Capabilities.NCtx
		return &resolved, "probed n_ctx", nil
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	props, err := llm.New(connection).Props(check)
	if err == nil {
		if props.DefaultGenerationSettings.NCtx > 0 {
			resolved.Context.NCtx = props.DefaultGenerationSettings.NCtx
			return &resolved, "per-slot /props n_ctx", nil
		}
		if props.NCtx > 0 {
			resolved.Context.NCtx = props.NCtx
			return &resolved, "/props n_ctx", nil
		}
	}
	label := strings.TrimSpace(connection.Label)
	if label == "" {
		label = connection.ID
	}
	return nil, "", fmt.Errorf("connection %q context size unknown", label)
}

func guardedPromptTokens(budget events.Budget) int {
	used := budget.UsedEst
	if budget.Mode == "estimated" && budget.UsedMeasured <= 0 {
		used = int(math.Ceil(float64(used) * 1.10))
	}
	return used
}

func requestTokenLimit(budget events.Budget, promptTokens int) int {
	return max(0, budget.NCtx-promptTokens)
}

func nullable(value int) any {
	if value < 0 {
		return nil
	}
	return value
}
func boolPointer(value bool) *bool { return &value }
func preview(value string) string {
	value = strings.ReplaceAll(value, "\r", "")
	runes := []rune(value)
	if len(runes) > 500 {
		return string(runes[:500]) + "…"
	}
	return value
}

func truncationDetail(connection *config.Connection, response llm.Response, limit int) string {
	if limit <= 0 {
		limit = config.DefaultReserveOutput
	}
	if strings.TrimSpace(response.Content) == "" && strings.TrimSpace(llm.VisibleReasoning(response.Reasoning)) != "" {
		return fmt.Sprintf("Thinking used the whole %d-token output limit. The model returned no answer.", limit)
	}
	return fmt.Sprintf("the reply ran out of room at the %d-token output limit in this model’s context (%d tokens); what it wrote is kept above, marked truncated", limit, connection.Context.NCtx)
}

// A length finish well below the requested output is evidence of the server wall.
func lengthContextAdvice(connection *config.Connection, response llm.Response, requested int) map[string]any {
	used, output := response.Usage.PromptTokens, response.Usage.CompletionTokens
	if used <= 0 || output <= 0 || requested <= 0 || output >= requested*9/10 {
		return nil
	}
	wall := used + output
	if reported := connection.Capabilities.NCtx; reported > 0 && reported < wall {
		wall = reported
	}
	suggested := wall * 92 / 100 / 5000 * 5000
	if wall >= connection.Context.NCtx || suggested <= 0 || suggested >= connection.Context.NCtx {
		return nil
	}
	return map[string]any{"connection_id": connection.ID, "set_context": connection.Context.NCtx, "server_context": wall, "suggest_context": suggested}
}

// Repetition is measured once at the end, with a bounded set of distinct lines.
func repeatedReasoning(response llm.Response, requested int) bool {
	if strings.TrimSpace(response.Content) != "" || requested <= 0 || response.Usage.CompletionTokens < requested*9/10 {
		return false
	}
	counts := map[string]int{}
	total, largest := 0, 0
	for line := range strings.Lines(llm.VisibleReasoning(response.Reasoning)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		total++
		counts[line]++
		largest = max(largest, counts[line])
		if len(counts) > 256 {
			return false
		}
	}
	return total >= 8 && (largest*2 >= total || len(counts) <= 4 && total >= len(counts)*3)
}

func repetitionAdvice(connection *config.Connection, response llm.Response, request llm.Request) map[string]any {
	if !repeatedReasoning(response, request.MaxTokens) {
		return nil
	}
	advice := map[string]any{"connection_id": connection.ID, "repeated_reasoning": true, "thinking_ms": response.DurationMS}
	if connection.Protocol != config.ProtocolAnthropicMessages && connection.Protocol != config.ProtocolOpenAIResponses && (connection.Capabilities.Server == "llama.cpp" || connection.Capabilities.Server == "vllm") {
		advice["presence_penalty"] = 1.5
		advice["thinking"] = request.Thinking
	}
	return advice
}

// keepTruncatedAnswer appends what the model did produce, marked truncated, so
// the stop card's existing Continue action has something to continue from.
func (r *Runner) keepTruncatedAnswer(ctx context.Context, s *session.Session, runID string, connection *config.Connection, response llm.Response, turn int, currentReasoning map[string]bool) {
	kept := strings.TrimSpace(response.Content)
	if kept == "" {
		kept = strings.TrimSpace(response.Reasoning)
		if kept == "" {
			return
		}
		kept += "\n\n[answer taken from the model's reasoning]"
	}
	kept += "\n\n[truncated]"
	r.stage(s, runID, turn, "append", func() {
		message, _ := r.makeMessage(ctx, connection, "assistant", kept, "history", turn)
		message.Reasoning = response.Reasoning
		currentReasoning[message.ID] = true
		s.Append(message)
		r.bus.Publish(events.New(events.MessageAppended, s.ID, runID, map[string]any{"message": message, "truncated": true}))
	})
}

// answerCeiling is the wall-clock bound on ONE answer ). Zero, the
// value every existing configuration carries, means no ceiling.
func answerCeiling(connection *config.Connection) time.Duration {
	if connection.Context.AnswerCeilingSeconds <= 0 {
		return 0
	}
	return time.Duration(connection.Context.AnswerCeilingSeconds) * time.Second
}

// answerCeilingDetail is the same treatment as a token truncation: it names the
// ceiling, its value and where to change it, and the output already produced is
// kept.
func answerCeilingDetail(connection *config.Connection, elapsed time.Duration) string {
	return fmt.Sprintf("the answer ran past the %d-second ceiling for one answer (%.0f seconds elapsed) and was stopped; what it produced is kept above, marked truncated. The ceiling is the %s connection's context.answer_ceiling_seconds and is yours to change",
		connection.Context.AnswerCeilingSeconds, elapsed.Seconds(), connection.Label)
}

func cycleNotice(turn int) string {
	return fmt.Sprintf("stopped a loop after %d turns, continuing differently", turn)
}

func (r *Runner) revalidateRecall(ctx context.Context, s *session.Session, m events.Message) events.Message {
	if m.Name == "recall" && m.Role == "tool" && r.tools != nil {
		if tool, ok := r.tools.Tool("recall"); ok {
			if recall, ok := tool.(*tools.Recall); ok {
				m.Content = recall.RetainedContent(ctx, s, m)
			}
		}
	}
	return m
}
