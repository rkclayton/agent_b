// Package telemetry sends diagnostic counts to a receiver the operator runs.
//
// Three things make an opt-out defensible, and all three live here:
// an ALLOW-LIST rather than a deny-list, so a new event type is silently
// dropped and loudly unclassified; REDACTION applied to everything that leaves,
// as a belt against a field that turns out to carry more than it should; and an
// OFF SWITCH that detaches rather than filters.
//
// the RECEIVER is the VPS. Nothing in this package receives anything.
package telemetry

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"harness/internal/failure"
)

// SchemaVersion is docs/TELEMETRY.md's version. The receiver rejects what it
// does not know, so this moves only when that document does.
const SchemaVersion = 1

// Classification is what the allow-list says about one event type. There are
// exactly two answers and "not mentioned" is not one of them: an unclassified
// type is a test failure, because absence is indistinguishable from an
// oversight, which is the same defect found in a bench list.
type Classification struct {
	// Fields are the event-data keys that may be sent, in the order
	// docs/TELEMETRY.md lists them. An empty Fields with Sent true means the
	// event is sent with its type and time alone.
	Fields []string
	Sent   bool
}

// dropped is the classification for an event that never leaves.
var dropped = Classification{Sent: false}

func sent(fields ...string) Classification { return Classification{Fields: fields, Sent: true} }

// Item 3bq, proposed in docs/telemetry-trace.md: the PC builds approval.wait's decided_by
// and one chat.open per chat opened, with these words only. Neither leaves until the
// intake admits it; then decided_by joins approval.wait's list and chat.open is sent.
//
// Proposed fields are built and never sent: the intake refuses a field it has not admitted,
// and with it the whole batch. When it admits one, the field leaves Proposed and joins its
// type's sent list and vector.
var Proposed = map[string][]string{"approval.wait": {"decided_by"}, "run.stopped": {"end"}}

// RunEnd is item 3cd's end class of one run. A failed run's cause is its reason.
func RunEnd(reason string) string {
	switch reason {
	case "done", "reply_empty_reasoning_shown":
		return "finished"
	case "aborted_mid_model", "aborted_mid_tool", "aborted_mid_run":
		return "stopped_by_person"
	case "app_closed", "app_ended", "cron_shutdown":
		return "app_closed"
	}
	return "failed"
}

// WithoutProposed is record less its type's proposed fields.
func WithoutProposed(kind string, record map[string]any) map[string]any {
	if len(Proposed[kind]) == 0 {
		return record
	}
	out := make(map[string]any, len(record))
	for key, value := range record {
		if !slices.Contains(Proposed[kind], key) {
			out[key] = value
		}
	}
	return out
}

var (
	DecidedBy        = []string{"person", "skip", "policy"}
	ChatOpenFields   = []string{"ms", "source", "status", "from"}
	ChatOpenSources  = []string{"journal", "cache"}
	ChatOpenStatuses = []string{"ok", "not_loaded", "error"}
	ChatOpenFrom     = []string{"pc", "phone"}
)

// allowList is docs/TELEMETRY.md, as code. Every event type the product emits
// appears exactly once.
var allowList = map[string]Classification{
	// --------------------------------------------------------------- sent
	"run.stopped": sent(
		"reason", "turns",
		"total_ms", "model_ms", "tool_ms", "waiting_ms", "compaction_ms",
		"prompt_ms", "generation_ms", "retry_wait_ms",
		"retries", "compactions", "empty_replies", "repeated_calls",
		// the run's two counts. They are COUNTS -- how many model calls, how
		// many tool results -- and carry no tool name, no model name and no
		// argument content, which is what makes them sendable under 2jg's
		// contract at all.
		"model_calls", "tool_calls",
		"model_class",
	),
	"tool.result": sent("name", "ok", "ms", "class", "refusal"),
	// the flight recorder's two events, whose shape is
	// docs/telemetry-trace.md. A qualifying failed run emits its own `trace`.
	"trace": sent("report_id", "runs"),
	"run.summary": sent("inference_calls", "tool_calls", "max_fill_pct", "loop", "stop_reason", "ttft_ms",
		"reasoning_tokens", "compactions", "approval_wait_seconds", "wall_seconds"),
	// built by the recorder per run or per change, never per request.
	// `compaction` here is the run's aggregate; the bus event of that name is
	// never sent itself (RecorderTypes).
	"compaction": sent("count", "kind", "trigger", "before", "after", "outcomes"),
	"model.perf": sent("connection_kind", "calls", "ttft_ms", "prompt_ms", "tokens_per_second", "prompt_tokens", "cached_tokens",
		"completion_tokens", "reasoning_tokens", "cache_hit_pct", "cache_hit_pct_after_compaction", "reasoning_share_pct"),
	"tool.perf":       sent("tools"),
	"model.behaviour": sent("empty_replies", "unparseable_tool_calls", "unoffered_tool_calls", "cut_by_length", "thinking_only_answers"),
	"budget.drift":    sent("max_pct"),
	"approval.wait":   sent("card_kind", "seconds", "outcome", "outside_kind", "purpose_present"),
	// item 34d: one record per direct-route attempt, fixed words and numbers only
	"direct.attempt":   sent("stage", "class", "nat", "cand_host", "cand_srflx", "family", "net", "ms", "fell_back", "client"),
	"model.refused":    sent("status", "error_type", "connection_kind", "count"),
	"connection.state": sent("from", "to", "cause"),
	"update":           sent("check", "install", "from", "to"),
	"update.stall":     sent("from", "to", "reason"),
	"settings.shape":   sent("connections", "telemetry", "os_version"),
	// per hour, from the recorder only.
	"app.start":           sent("listen_ms", "window_ms", "first_answer_ms", "previous_exit"),
	"startup.stopped":     sent("phase", "step", "failure_class"),
	"first_run.step":      sent("step", "outcome", "ms", "way", "failure_class", "found", "address_fixed", "key_needed"),
	"first_run.score":     sent("formula", "score", "speed", "first_answer", "context", "tools", "memory", "prompt", "load"),
	"app.lifecycle":       sent("phase", "cause", "uptime_s", "previous_exit"),
	"page.health":         sent("state_bytes", "state_ms", "page_load_ms", "longest_freeze_ms", "js_errors"),
	"link.health":         sent("connects", "drops", "reconnect_ms", "refused", "pushes", "join_bytes", "join_parts", "silence_s", "queue_full", "rate_limited"),
	"route.use":           sent("route", "count", "ms"),
	"link.session":        sent("role", "sent", "acked", "unacked", "received", "received_unacked", "ack_p50_ms", "ack_max_ms", "age_s", "close", "code", "wake_to_connect_ms", "state"),
	"link.handshake":      sent("step", "elapsed_ms", "outcome", "wait", "code", "error", "attempt", "backoff_ms"),
	"chat.restore_failed": sent("stage", "reason"),
	// item 380: the run outcomes the receiver admits, derived in the PC's telemetry listener
	"model.retry":      sent("cause", "wait_ms", "reused", "idle_ms"),
	"model_retry":      sent("cause", "attempt", "answered"),
	"run.not_sent":     sent("cause", "waited_seconds"),
	"credential.setup": sent("kind", "provider", "outcome", "failure_class", "elapsed_seconds"),
	"install.result":   sent("action", "stage", "from", "to", "outcome", "failure_class", "duration_ms"),
	"install":          sent("step", "class", "from", "to"),
	"resource":         sent("memory_peak_bytes", "data_bytes", "chats_bytes", "chats", "ram_bytes", "arch", "os_version"),
	"feature.use":      sent("chats_created", "messages_sent", "tools", "attachments", "voice", "settings_pages", "approvals"),
	"header.state":     sent("state", "reason_code"),
	"error":            sent("where", "class", "stack_tree"),

	// ------------------------------------------------------------ dropped
	"model.delta": dropped, "model.progress": dropped, "model.request": dropped,
	"model.response": dropped, "model.unreachable": dropped, "model.tool_call_fault": dropped,
	"model.reachable": dropped, "model.busy": dropped, "delegate.usage": dropped,
	"stage": dropped, "budget": dropped,
	"message.appended": dropped, "message.updated": dropped, "message.removed": dropped,
	"message.queued": dropped, "messages.reminted": dropped,
	"tool.call": dropped, "tool.progress": dropped, "tool.toggled": dropped, "agent.tools": dropped,
	"compaction.summary": dropped,
	"session.created":    dropped, "session.closed": dropped, "session.reopened": dropped,
	"session.renamed": dropped, "session.reset": dropped, "session.updated": dropped,
	"session.restore_failed": dropped, "chat.named": dropped, "chat.deleted": dropped,
	"chat.list.snapshot": dropped, "chat.list.patch": dropped,
	"run.queued": dropped, "run.started": dropped, "run.stopping": dropped,
	"run.resumed": dropped, "run.labeled": dropped, "run.replaced": dropped, "run.aborted": dropped,
	"approval.required": dropped, "approval.decided": dropped, "cycle.detected": dropped, "command.checked": dropped,
	"policy.approved": dropped, "policy.denied": dropped, "policy.revoked": dropped,
	"workspace.conflict": dropped, "workspace.bound": dropped,
	"memory.noted": dropped, "memory.cleared": dropped, "memory.flushed": dropped,
	"project.instructions_loaded": dropped,
	"connection.probed":           dropped, "connection.health": dropped, "probe.request": dropped, "config.changed": dropped,
	// one per address an endpoint walk tries. It names the operator's own
	// server and what it answered, which is exactly the kind of thing that never leaves.
	"connection.discovering": dropped,
	"shell.identity":         dropped, "shell.credential": dropped, "shell.grant": dropped,
	"shell.grant_lapsed": dropped, "service.identity_unavailable": dropped,
	"file.grant": dropped, "file.grant_lapsed": dropped,
	"operator.context": dropped, "ui.error": dropped, "subscriber.dropped": dropped,
	"log.retention": dropped, "hook.ran": dropped,
	"item.done": dropped, "item.stuck": dropped, "plan.done": dropped, "c.job": dropped,
	"stats.cleared": dropped, "files.delivered": dropped, "images.generated": dropped,
	"navigation.started": dropped, "navigation.measured": dropped,
	"navigation.suppressed": dropped, "navigation.document_started": dropped,
	"navigation.document_completed": dropped,
	"notification.failed":           dropped, "notification.changed": dropped,
	"scheduled.finished": dropped, "scheduled.jobs_changed": dropped,
	"credential.needed": dropped,
	"update.changed":    dropped,
	"app.close_asked":   dropped,
	"speech":            dropped, "attachment.ocr_progress": dropped, "agent.connection_change": dropped,
	// projection.patch and snapshot are the same material: the whole conversation
	// as a client reads it. Dropped, emphatically.
	"projection.patch": dropped, "snapshot": dropped,
	// item 3bq: proposed, built by the PC, sent once the intake admits it
	"chat.open": dropped,
	// item 3cd: the same
	"app.speed": dropped,
	// the recorder reads it; the name is the model's own word.
	"tool.unoffered": dropped,
}

// Classify answers for one event type. The second result is false when the type
// has not been classified at all, which is the state the suite refuses to ship.
func Classify(eventType string) (Classification, bool) {
	value, ok := allowList[eventType]
	return value, ok
}

// ClassifiedTypes is every type the allow-list knows, for the test that compares
// it against the product's own list.
func ClassifiedTypes() []string {
	out := make([]string, 0, len(allowList))
	for name := range allowList {
		out = append(out, name)
	}
	return out
}

// ------------------------------------------------------------------ redaction

// The order matters: a URL contains a host, and a path can contain an email, so
// the wider pattern runs first and the narrower one cleans up what is left.
var redactions = []struct {
	pattern *regexp.Regexp
	with    string
}{
	// A URL, with or without a scheme's slashes.
	{regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"']+`), "<host>"},
	// A Windows absolute path, and a POSIX one.
	{regexp.MustCompile(`[A-Za-z]:[\\/][^\s"']*`), "<path>"},
	{regexp.MustCompile(`(?:^|\s)(/[^\s"']{2,})`), " <path>"},
	// A UNC path.
	{regexp.MustCompile(`\\\\[^\s"']+`), "<path>"},
	{regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`), "<email>"},
	// A bare hostname: at least two labels, a known-ish tail, no spaces.
	{regexp.MustCompile(`\b[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+\.[a-zA-Z]{2,}\b`), "<host>"},
	// A dotted-quad address.
	{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`), "<host>"},
	// A token-shaped run: long, mixed, and not a word anyone writes.
	{regexp.MustCompile(`\b[A-Za-z0-9_\-]{28,}\b`), "<token>"},
}

// MaxStringLength is the cut every surviving string takes.
const MaxStringLength = 200

// Redact scrubs one string. It is applied to every string that leaves, including
// ones the allow-list believes are already safe — a class name is a fixed
// vocabulary today and this is what keeps that true tomorrow.
func Redact(value string) string {
	value = RedactFull(value)
	if len(value) > MaxStringLength {
		value = value[:MaxStringLength]
	}
	return value
}

// RedactFull applies exactly the same rules WITHOUT the length cut. the
// diagnostics export needs it for log lines: a cut stack trace is worth nothing,
// and duplicating these patterns anywhere else is how two redactors drift apart.
// Every caller that sends data off the machine wants Redact, not this.
func RedactFull(value string) string {
	for _, rule := range redactions {
		value = rule.pattern.ReplaceAllString(value, rule.with)
	}
	return strings.TrimSpace(value)
}

// Pick applies one classification to one event's data: the allow-listed fields,
// redacted, and nothing else. A field the event does not carry is ABSENT rather
// than zero — the prompt_ms and generation_ms depend on that, and a
// receiver cannot tell a measured zero from a missing one otherwise.
func Pick(class Classification, data map[string]any) map[string]any {
	if !class.Sent {
		return nil
	}
	if data["class"] == "crash" && data["stack_tree"] == nil {
		return nil
	}
	out := map[string]any{}
	for _, field := range class.Fields {
		value, present := data[field]
		if !present || value == nil {
			continue
		}
		if field == "prompt" && !firstRunWord(value, "under_1k", "1k_4k", "4k_16k", "over_16k") {
			continue
		}
		if field == "refusal" {
			word, _ := value.(string)
			tool, _ := data["name"].(string)
			if data["ok"] == false && failure.ValidRefusal(tool, word) {
				out[field] = word
			}
			continue
		}
		if field == "stack_tree" {
			if data["class"] != "crash" || !validCrashTree(value) {
				return nil
			}
			out[field] = value
			continue
		}
		if text, ok := value.(string); ok {
			if field == "reason" && text == "cron_shutdown" {
				text = "aborted_mid_run"
			}
			out[field] = Redact(text)
			continue
		}
		out[field] = value
	}
	return out
}

const CrashTreeByteCap = 16 << 10

type crashTree struct {
	Binaries          []crashBinary `json:"binaries"`
	Threads           []crashThread `json:"threads"`
	ExceptionType     int           `json:"exception_type"`
	Signal            int           `json:"signal"`
	TerminationReason string        `json:"termination_reason"`
	Truncated         bool          `json:"truncated"`
}
type crashBinary struct {
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	TextOffset uint64 `json:"text_offset"`
}
type crashThread struct {
	Frames []crashFrame `json:"frames"`
}
type crashFrame struct {
	Binary  int    `json:"binary"`
	Offset  uint64 `json:"offset"`
	Address uint64 `json:"address"`
}

var crashUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validCrashTree(value any) bool {
	body, err := json.Marshal(value)
	if err != nil || len(body) > CrashTreeByteCap {
		return false
	}
	var tree crashTree
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&tree) != nil || len(tree.Binaries) != 1 || len(tree.Threads) < 1 || len(tree.Threads) > 16 || tree.ExceptionType != 0 || tree.Signal != 0 {
		return false
	}
	binary := tree.Binaries[0]
	if !crashUUID.MatchString(binary.UUID) || binary.Name != filepath.Base(binary.Name) || strings.ContainsAny(binary.Name, `/\\`) || binary.TextOffset != 0 {
		return false
	}
	if tree.TerminationReason != "go.panic" && tree.TerminationReason != "go.fatal.invalid_pointer" && tree.TerminationReason != "go.fatal.other" {
		return false
	}
	for _, thread := range tree.Threads {
		if len(thread.Frames) < 1 || len(thread.Frames) > 50 {
			return false
		}
		for _, frame := range thread.Frames {
			if frame.Binary != 0 || frame.Address < frame.Offset {
				return false
			}
		}
	}
	return true
}
