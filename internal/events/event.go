package events

import (
	"strings"
	"time"
)

type Event struct {
	Seq       int64  `json:"seq"`
	TS        string `json:"ts"`
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	Type      string `json:"type"`
	Data      any    `json:"data"`
	Body      any    `json:"body,omitempty"`
	Raw       any    `json:"raw,omitempty"`
	// Live producer measurements are available to the recorder without changing
	// the journal or client response shape.
	ModelTiming   *ModelOutputTiming `json:"-"`
	RetryIdleMS   *int64             `json:"-"`
	SessionPrompt *string            `json:"-"`
}

func (event Event) WithSessionPrompt(text string) Event {
	event.SessionPrompt = &text
	return event
}

// A negative duration means that the attempt had no sample for that metric.
type ModelOutputTiming struct {
	FirstTokenMS, FirstVisibleTextMS int64
}

const (
	Snapshot        = "snapshot"
	ProjectionPatch = "projection.patch"
	SessionCreated  = "session.created"
	SessionRenamed  = "session.renamed"
	ChatNamed       = "chat.named"
	SessionUpdated  = "session.updated"
	SessionReset    = "session.reset"
	SessionClosed   = "session.closed"
	SessionReopened = "session.reopened"
	// SessionRestoreFailed records a retained chat that did not come back at
	// startup. Its journal is left on disk untouched.
	SessionRestoreFailed = "session.restore_failed"
	ChatRestoreFailed    = "chat.restore_failed"
	ChatOpen             = "chat.open" // item 3bq: telemetry only, built by the web server
	AppSpeed             = "app.speed" // item 3cd: telemetry only, built by the app recorder
	// item 380: run outcomes the telemetry listener derives; never published on the bus
	ModelRetryOutcome = "model_retry"
	RunNotSent        = "run.not_sent"
	CredentialSetup   = "credential.setup"
	ChatDeleted       = "chat.deleted"
	ChatListSnapshot  = "chat.list.snapshot"
	ChatListPatch     = "chat.list.patch"
	ConnectionProbed  = "connection.probed"
	ConnectionHealth  = "connection.health"
	// one per address the endpoint walk tries, as it lands, so the sheet
	// can say what is being tried instead of sitting idle for the length of the walk.
	ConnectionDiscovering      = "connection.discovering"
	ProbeRequest               = "probe.request"
	ConfigChanged              = "config.changed"
	ShellIdentity              = "shell.identity"
	ShellCredential            = "shell.credential"
	ServiceIdentityUnavailable = "service.identity_unavailable"
	ShellGrant                 = "shell.grant"
	ShellGrantLapsed           = "shell.grant_lapsed"
	FileGrant                  = "file.grant"
	FileGrantLapsed            = "file.grant_lapsed"
	LegacyOperatorEvent        = "operator.context"
	Error                      = "error"
	UIError                    = "ui.error"
	SubscriberDropped          = "subscriber.dropped"
	LogRetention               = "log.retention"
	RunQueued                  = "run.queued"
	RunResumed                 = "run.resumed"
	RunStarted                 = "run.started"
	RunStopping                = "run.stopping"
	RunStopped                 = "run.stopped"
	RunReplaced                = "run.replaced"
	RunLabeled                 = "run.labeled"
	RunAborted                 = "run.aborted"
	Stage                      = "stage"
	ModelRequest               = "model.request"
	ModelProgress              = "model.progress"
	ModelDelta                 = "model.delta"
	ModelResponse              = "model.response"
	DelegatedUsage             = "delegate.usage"
	ModelRetry                 = "model.retry"
	ModelToolCallFault         = "model.tool_call_fault"
	ModelUnreachable           = "model.unreachable"
	ModelBusy                  = "model.busy"
	ModelReachable             = "model.reachable"
	ToolCallEvent              = "tool.call"
	ToolProgress               = "tool.progress"
	ToolResult                 = "tool.result"
	HookRan                    = "hook.ran"
	ToolToggled                = "tool.toggled"
	AgentTools                 = "agent.tools"
	MessageAppended            = "message.appended"
	MessageUpdated             = "message.updated"
	MessageRemoved             = "message.removed"
	MessagesReminted           = "messages.reminted"
	MessageQueued              = "message.queued"
	CycleDetected              = "cycle.detected"
	CommandChecked             = "command.checked" // item 34g: the quick check's verdict, a quiet step line
	ApprovalExplanation        = "approval.explanation"
	ApprovalRequired           = "approval.required"
	ApprovalDecided            = "approval.decided"
	WorkspaceConflict          = "workspace.conflict"
	WorkspaceBound             = "workspace.bound"
	MemoryNoted                = "memory.noted"
	MemoryCleared              = "memory.cleared"
	MemoryFlushed              = "memory.flushed"
	StatsCleared               = "stats.cleared"
	ProjectInstructions        = "project.instructions_loaded"
	PolicyApproved             = "policy.approved"
	PolicyDenied               = "policy.denied"
	PolicyRevoked              = "policy.revoked"
	Compaction                 = "compaction"
	CompactionSummary          = "compaction.summary"
	BudgetEvent                = "budget"
	FilesDelivered             = "files.delivered"
	ImagesGenerated            = "images.generated"
	NavigationStarted          = "navigation.started"
	NavigationMeasured         = "navigation.measured"
	NavigationSuppressed       = "navigation.suppressed"
	ScheduledFinished          = "scheduled.finished"
	SchedulesChanged           = "scheduled.jobs_changed"
	CredentialNeeded           = "credential.needed"
	NotificationFailed         = "notification.failed"
	NotificationChanged        = "notification.changed"
	UpdateChanged              = "update.changed"
	AppCloseAsked              = "app.close_asked"
	Speech                     = "speech"
	AttachmentOCRProgress      = "attachment.ocr_progress"
	// a tool call the model named but was never offered, recorded
	// before the guard drops it, with nothing but the turn and the name.
	ToolUnoffered = "tool.unoffered"
	// content-free events the flight recorder builds for telemetry
	// (docs/telemetry-trace.md). They never enter a journal.
	Trace      = "trace"
	RunSummary = "run.summary"
	// ModelRefused is published by the run loop; the rest are built
	// by the recorder, one per run or per change, never one per request.
	ModelRefused    = "model.refused"
	ModelPerf       = "model.perf"
	ToolPerf        = "tool.perf"
	ModelBehaviour  = "model.behaviour"
	BudgetDrift     = "budget.drift"
	ApprovalWait    = "approval.wait"
	ConnectionState = "connection.state"
	UpdateResult    = "update"
	UpdateStall     = "update.stall"
	SettingsShape   = "settings.shape"
	// the app around the runs, aggregated per hour by the recorder.
	AppStart      = "app.start"
	AppLifecycle  = "app.lifecycle"
	PageHealth    = "page.health"
	LinkHealth    = "link.health"
	LinkSession   = "link.session"
	RouteUse      = "route.use" // item 3ct
	LinkHandshake = "link.handshake"

	// item 3cx: where the last start or install stopped
	StartupStopped = "startup.stopped"

	DirectAttempt = "direct.attempt" // item 34d: one per direct-route attempt
	Install       = "install"
	InstallResult = "install.result"
	Resource      = "resource"
	FeatureUse    = "feature.use"
	HeaderState   = "header.state"
	FirstRunStep  = "first_run.step"
	FirstRunScore = "first_run.score"
)

const (
	NavigationDocumentStarted   = "navigation.document_started"
	NavigationDocumentCompleted = "navigation.document_completed"
	AgentConnectionChange       = "agent.connection_change"
)

var Stages = []string{"assemble", "call_model", "parse", "dispatch", "execute", "append", "compact", "wait_user"}
var StopReasons = []string{"done", "reply_empty_reasoning_shown", "reply_empty", "tasks_stuck", "aborted_mid_model", "aborted_mid_tool", "aborted_mid_run", "cron_timeout", "cron_shutdown", "cycle", "context_exhausted", "length", "model_error", "model_stream_exhausted", "model_unreachable", "connection_not_runnable", "workspace_not_runnable", "skills_disabled", "malformed_turn", "app_closed", "app_ended"}

// every stop reason a run can produce is one the product names.
//
// StopReasons above is the documented set and nothing enforced it, so a reason
// could reach a journal, the accounting and the operator's eye without ever
// being declared. went looking and found the two that had:
// `emergency` and `safe`, which a two-press stop once escalated through. NEITHER
// HAS A LIVE EMITTER any more — abortReason returns only the three aborted_mid_*
// values and the one other publisher hard-codes "done" — so they are HISTORICAL,
// they stay out of StopReasons, and the journals that carry them are named in
// HistoricalStopReasons below rather than being quietly re-admitted.
//
// nothing that READS a journal is made stricter by any of this. A
// historical reason still loads and still renders. Refusing to read old journals
// to enforce a new rule would be worse than the defect.

// DeclaredStopReason reports whether a reason is one the product names.
func DeclaredStopReason(reason string) bool {
	for _, declared := range StopReasons {
		if declared == reason {
			return true
		}
	}
	return false
}

// HistoricalStopReasons are reasons that appear in retained journals and that no
// live path can produce. They are recorded rather than declared: declaring them
// would say the product can still emit them, and it cannot.
//
// The journals carrying them are named so the next reader does not have to go
// looking: internal/projection/testdata/pins/sources/stop-two-press.events, its
// golden, its 2lo tape, and the pins manifest shape "run-stopping-emergency".
var HistoricalStopReasons = map[string]string{
	"announced_action_and_stopped": "the removed automatic continuation for action-announcing replies",
	"emergency":                    "the second of two Stop presses, when the second press escalated; the escalation no longer exists (seen in stop-two-press)",
	"safe":                         "the first of two Stop presses, when the first was a soft stop; the same removed behaviour (seen in stop-two-press)",
	"tool_errors":                  "the removed consecutive tool-error stop; failed calls now remain results for the model",
	"mailbox_stop":                 "STOP read from the removed INBOX.md mailbox in the profile folder",
	"context_ceiling":              "the removed pre-request ceiling stop; a request that cannot fit now ends as context_exhausted",
	"wall_clock":                   "the removed six-hour run time limit; a run no longer ends for how long it has run",
}

// KnownStopReason is what a READER should ask: declared, or known to be
// historical. It exists so a journal reader can tell "a reason I know about and
// no longer emit" from "a reason nobody has ever heard of" -- and so that
// neither one makes it refuse to read.
func KnownStopReason(reason string) bool {
	if DeclaredStopReason(reason) {
		return true
	}
	_, historical := HistoricalStopReasons[reason]
	return historical
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// OutsideAttachment returns the latest file without a verified user upload.
func OutsideAttachment(files []Attachment) string {
	for i := len(files) - 1; i >= 0; i-- {
		if !files[i].UserAttached {
			return AttachedFileSource(files[i].Path)
		}
	}
	return ""
}

type Attachment struct {
	UserAttached bool   `json:"user_attached,omitempty"`
	TextSHA256   string `json:"text_sha256,omitempty"`
	Path         string `json:"path"`
	Bytes        int64  `json:"bytes"`
	SHA256       string `json:"sha256"`
	Kind         string `json:"kind,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
}
type Message struct {
	UserAttachmentRead bool         `json:"user_attachment_read,omitempty"`
	RequestID          string       `json:"request_id,omitempty"`
	ID                 string       `json:"id"`
	Role               string       `json:"role"`
	Content            string       `json:"content"`
	PromptCalendar     string       `json:"prompt_calendar,omitempty"`
	Reasoning          string       `json:"reasoning,omitempty"`
	ToolCalls          []ToolCall   `json:"tool_calls,omitempty"`
	ToolCallID         string       `json:"tool_call_id,omitempty"`
	Name               string       `json:"name,omitempty"`
	Category           string       `json:"category"`
	Tokens             int          `json:"tokens"`
	Estimated          bool         `json:"estimated"`
	Elided             bool         `json:"elided"`
	Filed              string       `json:"filed,omitempty"`
	SavedResult        string       `json:"saved_result,omitempty"`
	ProtectedResult    bool         `json:"protected_result,omitempty"`
	Turn               int          `json:"turn"`
	OK                 *bool        `json:"ok,omitempty"`
	Attachments        []Attachment `json:"attachments,omitempty"`
	ScheduleName       string       `json:"schedule_name,omitempty"`
	PlaceLabel         string       `json:"place_label,omitempty"`
	ScheduledDraft     bool         `json:"scheduled_draft,omitempty"`
	ScheduledReport    string       `json:"scheduled_report,omitempty"`
	AgentMail          *AgentMail   `json:"agent_mail,omitempty"`
}

// AgentJob retains only the origin, even when the original message is compacted.
type AgentJob struct {
	From      string `json:"from,omitempty"`
	FromID    string `json:"from_id,omitempty"`
	FromChat  string `json:"from_chat"`
	FromTitle string `json:"from_title,omitempty"`
}

func (m *AgentMail) Job() *AgentJob {
	if m == nil || m.Reply {
		return nil
	}
	return &AgentJob{From: m.From, FromID: m.FromID, FromChat: m.FromChat, FromTitle: m.FromTitle}
}

// AgentMail marks a user-role message another agent on this install sent (item 3cj).
type AgentMail struct {
	Machine   string `json:"machine,omitempty"`
	JobID     string `json:"job_id,omitempty"`
	From      string `json:"from"`
	FromID    string `json:"from_id"`
	FromChat  string `json:"from_chat"`
	FromTitle string `json:"from_title,omitempty"`
	Hop       int    `json:"hop"`
	Limit     int    `json:"limit"`
	Reply     bool   `json:"reply,omitempty"`   // the answer to what this chat sent
	Outside   string `json:"outside,omitempty"` // what the sender's chat had read from outside
}

// ToolCallTokens estimates the function name, arguments, identifier and request framing.
func ToolCallTokens(calls []ToolCall) int {
	total := 0
	for _, call := range calls {
		total += 14 + (len(call.Name)+len(call.ID)+len(call.Arguments)+3)/4
	}
	return total
}

func (m Message) ContextTokens() int {
	if m.Tokens == 0 {
		return ToolCallTokens(m.ToolCalls)
	}
	return m.Tokens
}

// ChatRouteChange is the route selected before and after one chat switch.
type ChatRouteChange struct {
	Before ChatRoute `json:"before"`
	After  ChatRoute `json:"after"`
}

type ChatRoute struct {
	AgentID         string `json:"agent_id"`
	AgentName       string `json:"agent_name"`
	ConnectionID    string `json:"connection_id"`
	ConnectionLabel string `json:"connection_label"`
	Model           string `json:"model"`
}

type MessageAppendData struct {
	MergedSummary bool     `json:"merged_summary,omitempty"`
	Message       Message  `json:"message"`
	Reply         *Message `json:"reply,omitempty"`
	StartNotice   string   `json:"start_notice,omitempty"`
}
type Budget struct {
	NCtx                int            `json:"n_ctx"`
	Reserve             int            `json:"reserve"`
	Ceiling             int            `json:"ceiling"`
	UsedEst             int            `json:"used_est"`
	UsedMeasured        int            `json:"used_measured"`
	Drift               int            `json:"drift"`
	CachedLast          *int           `json:"cached_last"`
	Mode                string         `json:"mode"`
	Estimated           bool           `json:"estimated"`
	EstimatedCategories []string       `json:"estimated_categories"`
	Findings            []string       `json:"findings,omitempty"`
	Categories          map[string]int `json:"categories"`
	ToolSchemaTokens    map[string]int `json:"tool_schema_tokens"`
	ToolMarginalTokens  map[string]int `json:"tool_marginal_tokens"`
}

type ModelUsage struct {
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	CachedTokens     *int `json:"cached_tokens"`
}

type CompactionSummaryData struct {
	Role                  string             `json:"role"`
	ConnectionID          string             `json:"connection_id"`
	Model                 string             `json:"model"`
	Outcome               string             `json:"outcome"`
	Reason                string             `json:"reason,omitempty"`
	FallbackReason        string             `json:"fallback_reason,omitempty"`
	Dispatched            bool               `json:"dispatched"`
	EstimatedPromptTokens int                `json:"estimated_prompt_tokens"`
	Estimated             bool               `json:"estimated"`
	NCtx                  int                `json:"n_ctx"`
	Usage                 ModelUsage         `json:"usage"`
	DurationMS            int64              `json:"duration_ms"`
	Trigger               string             `json:"trigger,omitempty"`
	Recovery              *CompactionFailure `json:"recovery,omitempty"`
	RetainedResults       []CompactionResult `json:"retained_results,omitempty"`
	// the bytes the harness carried into the note itself, reported
	// beside the model's own accounting so the two halves of a compaction are
	// visible separately. CarriedDropped is 2mm (c)'s condition, stated rather
	// than folded into a summary that then silently violates its cap.
	CarriedBytes        int `json:"carried_bytes,omitempty"`
	CarriedDropped      int `json:"carried_dropped,omitempty"`
	CarriedDroppedBytes int `json:"carried_dropped_bytes,omitempty"`
}

type CompactionResult struct {
	Reference string `json:"reference"`
	Path      string `json:"path,omitempty"`
	State     string `json:"state,omitempty"`
}

type CompactionFailure struct {
	Cause         string   `json:"cause,omitempty"`
	ErrorType     string   `json:"error_type,omitempty"`
	Stage         string   `json:"stage"`
	Reason        string   `json:"reason"`
	Status        int      `json:"status,omitempty"`
	Window        int      `json:"reported_window,omitempty"`
	LimitEvidence string   `json:"limit_evidence,omitempty"`
	References    []string `json:"evidence,omitempty"`
	Recovery      string   `json:"action"`
}

func New(eventType, sessionID, runID string, data any) Event {
	return Event{TS: time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00"), SessionID: sessionID, RunID: runID, Type: eventType, Data: data}
}

// AttachedFileSource names an attached file for the command confirmation's
// outside-content line: the file's name only, never its folder.
func AttachedFileSource(path string) string {
	name := path
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	if name == "" {
		return "an attached file"
	}
	return "the attached file " + name
}
