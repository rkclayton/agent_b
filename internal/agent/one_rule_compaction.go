package agent

import (
	"sort"
	"strings"
	"time"

	contextmgr "harness/internal/context"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/permissionpolicy"
	"harness/internal/session"
	"harness/internal/tools"
)

func fixedContextTokens(budget events.Budget) int {
	fixed := 0
	for _, name := range []string{"system", "project", "skills", "workspace_memory", "agent_memory", "tools"} {
		fixed += budget.Categories[name]
	}
	return fixed
}

func (x *runState) refreshCompactionRead(arguments string, tokens int) (string, bool) {
	r := x.r
	if r.tools == nil || x.s.ReadGrant != "" || x.s.ParentSessionID != "" || x.s.ReadOnlyHistory {
		return "", false
	}
	mode := x.s.Permissions()
	policy := permissionpolicy.Read()
	if mode == permissionpolicy.Contained || !policy.Permits(mode) || policy.Locked && mode != policy.Initial() {
		return "", false
	}
	const name = "read_file"
	args, err := r.tools.DecodeModelArgs(name, arguments)
	if err != nil || args["run_as_user"] == true {
		return "", false
	}
	if path, _ := args["path"].(string); session.IsRetainedResultPath(path) {
		return "", false
	}
	cfg := r.cfg()
	if approvalRequired(cfg.Approval.Mode, name) || r.tools.PolicyApprovalRequired(name, cfg.Approval.Mode, args) {
		return "", false
	}
	for _, hook := range x.hooks {
		if hook.Event == "before_tool" && (hook.Tool == name || hook.Tool == "" || hook.Tool == "*") {
			return "", false
		}
	}
	outcome := r.callDetailed(tools.WithCompactionRead(x.ctx), x.s, name, args)
	content := outcome.Content
	if !outcome.OK || strings.HasPrefix(content, tools.PicturePrefix) || (len([]rune(content))*10+35)/36 > tokens {
		return "", false
	}
	return content, true
}

func (x *runState) canRefreshCompactionReads() bool {
	const name = "read_file"
	if x.r.tools == nil || !x.s.ToolEnabled(name) || x.s.ReadGrant != "" || x.s.ParentSessionID != "" || x.s.ReadOnlyHistory ||
		x.s.Permissions() == permissionpolicy.Contained || approvalRequired(x.r.cfg().Approval.Mode, name) {
		return false
	}
	_, available := x.r.tools.Tool(name)
	return available
}

// hardLine is the share of the usable context at which this model's chat compacts at once: the
// model's own "Compact at", else the installation's value (item 36n).
func (x *runState) hardLine() float64 {
	return x.connection.Context.CompactLine(x.r.cfg().Context.SummaryPct)
}

type compactInterruptedRunKey struct{}

func (x *runState) compactBeforeRequest() contextmgr.OneRuleResult {
	hard := x.hardLine()
	used := guardedPromptTokens(x.budget)
	if interrupted, _ := x.ctx.Value(compactInterruptedRunKey{}).(bool); interrupted && !x.interruptedChecked {
		x.interruptedChecked = true
		if soft := x.connection.Context.SoftLine(hard); soft > 0 && soft < hard {
			if result := x.compactContext(soft, "run_end", used, true); result.Triggered {
				return result
			}
		}
	}
	return x.compactAt(hard, "summary_pct", used)
}

// compactAtRunEnd is item 36n's soft line: a main run that ends as done with the chat past the
// model's "Compact when a run ends" line compacts now, by the same one rule and with the same
// chat row, before his next message is taken (one sent meanwhile waits in the queue). A helper's
// run, a stopped or failed run and a run waiting on him never reach here.
func (x *runState) compactAtRunEnd() {
	if x.s.ParentSessionID != "" || x.ctx.Err() != nil {
		return
	}
	hard := x.hardLine()
	soft := x.connection.Context.SoftLine(hard)
	if soft <= 0 || soft >= hard {
		return
	}
	// the request last sent, and the answer that ended the run
	used := guardedPromptTokens(x.budget)
	if messages := x.s.RunMessages(); len(messages) > 0 {
		used += messages[len(messages)-1].Tokens
	}
	x.compactAt(soft, "run_end", used)
}

func (x *runState) compactAt(line float64, trigger string, used int) contextmgr.OneRuleResult {
	return x.compactContext(line, trigger, used, false)
}

func (x *runState) compactContext(line float64, trigger string, used int, interrupted bool) contextmgr.OneRuleResult {
	fixed := fixedContextTokens(x.budget)
	source := events.CompactionSummaryData{Role: "b", ConnectionID: x.connection.ID, Model: x.connection.Model, Outcome: "accepted", Dispatched: true, EstimatedPromptTokens: used, Estimated: x.budget.Estimated, NCtx: x.connection.Context.NCtx, Trigger: trigger}
	window := x.budget.Ceiling
	if window <= 0 {
		window = x.budget.NCtx
	}
	input := contextmgr.OneRuleInput{
		Used: used, Window: window, Fixed: fixed,
		SummaryPct: line, Pin: x.s.RunPin(),
		HandOffID: x.r.id("m"), Source: &source,
		KeepSummaries: x.mergeSummariesAfter() > 0, Interrupted: interrupted,
		MessageID: func() string { return x.r.id("m") },
	}
	if x.canRefreshCompactionReads() {
		input.RefreshRead = x.refreshCompactionRead
	}
	input.Summarize = func(records []events.Message, maxTokens int) (string, error) {
		x.recheckSummary = true
		source.RetainedResults = x.recovery.compactionResults(x.s)
		messages := make([]llm.Message, 0, len(records))
		for _, record := range records {
			record = x.r.revalidateRecall(x.ctx, x.s, record)
			messages = append(messages, requestMessageAt(x.connection, x.s, record, false))
		}
		started := time.Now()
		var response llm.Response
		var err error
		x.r.stage(x.s, x.runID, x.turn, "compact", func() {
			response, err = llm.New(x.connection).Chat(x.ctx, llm.Request{Messages: messages, MaxTokens: maxTokens})
		})
		source.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			source.Outcome, source.Reason = "error", err.Error()
			source.Recovery = x.compactionFailure("summary", err, false)
			return "", err
		}
		source.Usage = events.ModelUsage{PromptTokens: response.Usage.PromptTokens, CompletionTokens: response.Usage.CompletionTokens, CachedTokens: nullableInt(response.Usage.CachedTokens)}
		x.s.RecordCompactionModel(response.Usage.PromptTokens, response.Usage.CompletionTokens)
		text := strings.TrimSpace(response.Content)
		if text == "" && x.ctx.Err() == nil {
			source.Recovery = x.compactionFailure("summary", nil, true)
		}
		return text, nil
	}
	result := x.r.compact.Compact(x.ctx, x.s, x.runID, input)
	if source.Recovery != nil {
		x.recovery.Compact = source.Recovery
	} else if result.Triggered && result.Stop != "" {
		failure := x.compactionFailure("fit", nil, false)
		failure.Reason, failure.Recovery = "context_did_not_fit", "reduce_request_or_change_model"
		x.recovery.Compact = failure
	}
	if result.Triggered && x.recovery.active() {
		x.showRecovery = true
		x.saveRecovery()
		x.journalRecovery()
	}
	x.maybeMergeSummaries(result, line)
	return result
}

func (x *runState) trimAfterSummary() bool {
	window, fixed := x.budget.Ceiling, fixedContextTokens(x.budget)
	line := fixed + int(x.hardLine()*float64(max(0, window-fixed)))
	required := guardedPromptTokens(x.budget) - line + 1
	if window <= 0 || required <= 0 {
		return false
	}
	messages := x.s.RunMessages()
	originalMessages := append([]events.Message(nil), messages...)
	candidates := make([]int, 0)
	for i, message := range messages {
		if message.Role == "tool" && !message.Elided && message.Tokens > 0 {
			candidates = append(candidates, i)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return messages[candidates[i]].Tokens > messages[candidates[j]].Tokens })
	ids := make([]string, 0, len(candidates))
	before, original, freed := 0, 0, 0
	for _, message := range messages {
		before += message.ContextTokens()
	}
	for _, i := range candidates {
		message := &messages[i]
		stub := contextmgr.PruneStubIn(messages, *message)
		tokens := estimatedTokenCount(stub)
		if tokens >= message.Tokens {
			continue
		}
		original += message.Tokens
		freed += message.Tokens - tokens
		message.Content, message.Tokens, message.Estimated, message.Elided = stub, tokens, true, true
		ids = append(ids, message.ID)
		if freed >= required {
			break
		}
	}
	if freed == 0 {
		return false
	}
	x.s.ReplaceRunMessages(messages)
	x.s.RecordCompaction(-freed)
	files, count := contextmgr.FileReadGaps(originalMessages, messages)
	x.r.bus.Publish(events.New(events.Compaction, x.s.ID, x.runID, map[string]any{
		"kind": "prune", "trigger": "summary_pct", "before": before, "after": before - freed,
		"affected_ids": ids, "pruned_results": len(ids), "pruned_tokens": original,
		"retained_results":   x.recovery.compactionResults(x.s),
		"files_without_read": count, "files_without_read_named": files,
	}))
	return true
}
