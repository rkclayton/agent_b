package contextmgr

import (
	"context"
	"fmt"
	"strings"

	"harness/internal/events"
	"harness/internal/session"
)

const HandOffInstruction = "Write a compact hand-off using exactly these headings:\nDONE:\nNEXT:\nFILES CHANGED:\nOPEN QUESTIONS:\nRULES:\nFor each standing instruction from the person, an answered question or a local file write one JSON line with source (the bracketed message id) and quote (exact source text). For a withdrawal include withdraw (the exact old instruction), source and quote from the person who withdrew it."

type OneRuleInput struct {
	Used, Window, Fixed int
	SummaryPct          float64
	Pin                 string
	Instructions        string
	HandOffID           string
	RefusalSentence     string
	RefusalAttempt      int
	Interrupted         bool
	RefreshRead         func(string, int) (string, bool)
	MessageID           func() string
	Summarize           func([]events.Message, int) (string, error)
	Source              *events.CompactionSummaryData
	// KeepSummaries is item 3c0 (operator 2026-12-20: "we cant do a copy of a copy of a
	// copy"): the summaries already carried are kept as written, behind the new one (newest
	// first, where a restored chat puts a summary), and none is sent to be summarised again.
	// False is the rule as it was.
	KeepSummaries bool
	// CarriedSummaryLimit limits unchanged summaries, including the new one.
	// A zero limit leaves the retained set available to the merge attempt.
	CarriedSummaryLimit int
}

type OneRuleResult struct {
	Triggered, Changed                                  bool
	Retry                                               bool
	Stop                                                string
	BeforeChangeable, AfterChangeable                   int
	HandOffTokens, HandOffRequestTokens, CrossingTokens int
	KeptIDs                                             []string
}

// Compact is the sole decision point for changing a model request's context.
func (c *Compactor) Compact(ctx context.Context, s *session.Session, runID string, in OneRuleInput) OneRuleResult {
	result := OneRuleResult{BeforeChangeable: tokenSum(s.RunMessages()), CrossingTokens: in.Used}
	if in.RefusalAttempt >= 2 {
		result.Triggered, result.Stop = true, in.RefusalSentence
		return result
	}
	line := in.Fixed + int(in.SummaryPct*float64(max(0, in.Window-in.Fixed)))
	if in.RefusalSentence == "" && in.Used < line {
		return result
	}
	result.Triggered = true
	if in.Fixed >= in.Window {
		result.Stop = fmt.Sprintf("fixed prompt is %d tokens and does not fit the %d-token window", in.Fixed, in.Window)
		return result
	}
	messages := s.RunMessages()
	room := max(0, in.Window-in.Fixed)
	quarter, reserve := room/4, 0
	if in.RefreshRead != nil {
		reserve = refreshAllowance(in.Window, room)
	}
	files := recentFiles(messages)
	allowance := max(2000, room/10)
	sources := instructionSources(messages)
	protected, spent := protectInstructions(messages, in.Pin, allowance)
	keep := oneRuleKeep(messages, in.Pin, quarter)
	older, kept := splitOneRule(messages, keep)
	handoffID := in.HandOffID
	if handoffID == "" {
		handoffID = runID + "-handoff"
	}
	// Item 2we: older results that are at least PruneShare of the changeable
	// context are stubbed first; the summary runs only if that is not enough.
	prune := oneRulePrune{}
	if changeable := in.Used - in.Fixed; !in.Interrupted && changeable > 0 && float64(tokenSum(prunable(older))) >= PruneShare*float64(changeable) {
		// Item 36m: stale results first, then commands, fetched pages, reads and the task's
		// own files; stop at the target. Too little to free writes the hand-off untouched; a
		// target the results cannot reach is today's prune of every older result, then the
		// hand-off.
		order := pruneOrder(messages, keep, in.Pin)
		freeable := 0
		for _, candidate := range order {
			freeable += candidate.saves
		}
		target := in.Fixed + int(targetShare*float64(line-in.Fixed))
		half := in.Fixed + (in.Used-in.Fixed)/2 - 1 // more than half of the changeable prompt goes
		target = min(target, half)
		minimum := int(MinimumShare * float64(max(0, in.Window-in.Fixed)))
		switch {
		case freeable < minimum:
		case in.Used-freeable <= target:
			need := in.Used - target
			extra := min(reserve, freeable-need)
			messages, prune, keptByTarget := pruneInOrder(messages, order, need+extra)
			var restored []events.Message
			if in.RefreshRead != nil {
				stats, additions := refreshCompactionFiles(in, files, messages, min(reserve, prune.saved-need))
				prune.copyFiles(stats)
				restored = additions
			} else {
				prune.files, prune.filesWithoutRead = filesWithoutRead(messages)
			}
			prune.keptByTarget = keptByTarget
			result.KeptIDs = messageIDs(messages)
			messages = InsertRefreshedReads(messages, restored...)
			result.AfterChangeable = tokenSum(messages)
			s.ReplaceRunMessages(messages)
			s.RecordCompaction(result.AfterChangeable - result.BeforeChangeable)
			result.Changed, result.Retry = true, in.RefusalSentence != ""
			c.publishOneRule(s, runID, in, result, "", prune, prune.ids, events.Message{}, true, restored)
			return result
		default:
			messages, prune = pruneOlder(messages, keep)
			older, kept = splitOneRule(messages, keep)
		}
	}
	// A prune retains all user turns already. Charge them to the work
	// allowance only when a hand-off replaces earlier turns.
	fileBudget := 0
	if len(files) > 0 {
		fileBudget = reserve
	}
	keep = keepWork(messages, in.Pin, quarter-fileBudget-spent, protected)
	older, kept = splitOneRule(messages, keep)
	var carried []events.Message
	if in.KeepSummaries {
		carried, older = CarriedSummaries(older)
	}
	request := handOffRecords(in, older, kept)
	result.HandOffRequestTokens = tokenSum(request[:len(request)-1]) + estimateTokens(HandOffInstruction)
	maxSummary := max(500, int(.03*float64(max(0, in.Window-in.Fixed))))
	summarize := in.Summarize
	if len(older) == 0 && tokenSum(kept) > room {
		summarize = nil
	}
	text, reason := oneRuleSummary(ctx, request, maxSummary, summarize)
	var additions []events.Message
	if reason == "" {
		if !strings.Contains(text, "\nRULES:") {
			reason = "missing_rules"
		}
		text, kept, additions = applyQuotes(text, sources, kept, handoffID, allowance)
		kept, additions = fitPrevious(messages, kept, additions, in.Pin, handoffID, allowance)
	} else {
		if len(carried) > 0 {
			text = ""
		}
		recoveryInput := append([]events.Message(nil), messages...)
		kept, additions = recoverWork(recoveryInput, kept, carried, quarter, room, protected, handoffID)
		if c.bus != nil {
			for i, m := range recoveryInput {
				if m.Elided && !messages[i].Elided {
					c.bus.Publish(events.New(events.MessageUpdated, s.ID, runID, map[string]any{"id": m.ID, "patch": map[string]any{"content": m.Content, "tokens": m.Tokens, "elided": true}}))
				}
			}
		}
	}
	var handoff events.Message
	if text != "" {
		handoff = events.Message{ID: handoffID, Role: "harness", Category: "summary", Content: text, Tokens: estimateTokens(text), Estimated: true}
	}
	if text == fallbackHandOff && reason != "" {
		handoff.Category = "compaction_notice"
	} else {
		result.HandOffTokens = handoff.Tokens
	}
	if in.CarriedSummaryLimit > 0 {
		limit := in.CarriedSummaryLimit
		if IsSummary(handoff) {
			limit--
		}
		carried = carried[:min(len(carried), limit)]
	}
	front := carried
	if text != "" {
		front = append([]events.Message{handoff}, carried...)
	}
	result.KeptIDs = append(messageIDs(carried), messageIDs(kept)...)
	result.AfterChangeable = tokenSum(front) + tokenSum(kept) + tokenSum(additions)
	result.Changed, result.Retry = true, in.RefusalSentence != ""
	if result.AfterChangeable > in.Window-in.Fixed {
		required := startingRead(kept, in.Pin)
		for i, m := range kept {
			if m.Category == ruleCategory {
				required[i] = true
			}
		}
		_, kept = splitOneRule(kept, keepWork(kept, in.Pin, 0, required))
		result.AfterChangeable = tokenSum(front) + tokenSum(kept) + tokenSum(additions)
		result.KeptIDs = append(messageIDs(carried), messageIDs(kept)...)
		if result.AfterChangeable > room {
			result.Stop = oneRuleTooBig(kept, in.Fixed, in.Window, result.AfterChangeable)
		}
	}
	retainedWork := 0
	for _, message := range kept {
		if message.Role != "user" && !IsSummary(message) {
			retainedWork += message.ContextTokens()
		}
	}
	stats, restored := refreshCompactionFiles(in, files, kept, min(reserve, quarter-retainedWork, room-result.AfterChangeable))
	prune.copyFiles(stats)
	result.AfterChangeable += tokenSum(restored)
	restored = append(additions, restored...)
	s.ReplaceRunMessages(InsertRefreshedReads(append(front, kept...), restored...))
	s.RecordCompaction(result.AfterChangeable - result.BeforeChangeable)
	removed, _ := splitOneRule(messages, indexSet(result.KeptIDs, messages))
	c.publishOneRule(s, runID, in, result, reason, prune, messageIDs(removed), handoff, false, restored)
	return result
}

// PruneShare is the share of the changeable context older results must reach
// before they are stubbed at the line (item 2we); it is not a setting.
const PruneShare = .5

type oneRulePrune struct {
	ids           []string
	tokens, saved int
	// item 36m: results the target left in place, files with no read left and their first names
	keptByTarget, filesWithoutRead int
	files                          []string
	restoredFiles                  int
	restoredNames                  []string
}

func (p *oneRulePrune) copyFiles(stats oneRulePrune) {
	p.files, p.filesWithoutRead = stats.files, stats.filesWithoutRead
	p.restoredFiles, p.restoredNames = stats.restoredFiles, stats.restoredNames
}

func prunable(messages []events.Message) []events.Message {
	out := []events.Message{}
	for _, message := range messages {
		if message.Role == "tool" && !message.Elided && (message.Category == "files" || message.Category == "results" || message.Category == "fetched" || message.Category == RefreshedRead) {
			out = append(out, message)
		}
	}
	return out
}

// PruneStub is the one line an older result becomes in model context.
func PruneStub(message events.Message) string {
	name := message.Name
	if name == "" {
		name = "tool"
	}
	return fmt.Sprintf("[%s result removed at compaction, %d tokens; recall reads it]", name, message.Tokens)
}

func pruneOlder(messages []events.Message, keep map[int]bool) ([]events.Message, oneRulePrune) {
	out, prune := append([]events.Message(nil), messages...), oneRulePrune{}
	for index, message := range out {
		if keep[index] || len(prunable([]events.Message{message})) == 0 {
			continue
		}
		stub := PruneStubIn(messages, message)
		prune.ids, prune.tokens = append(prune.ids, message.ID), prune.tokens+message.Tokens
		out[index].Content, out[index].Tokens, out[index].Estimated, out[index].Elided = stub, estimateTokens(stub), true, true
		prune.saved += message.Tokens - out[index].Tokens
	}
	return out, prune
}

func oneRuleKeep(messages []events.Message, pin string, allowance int) map[int]bool {
	keep := map[int]bool{}
	start := pinIndex(messages, pin)
	for i := start; i < len(messages); i++ {
		if messages[i].Role == "user" {
			keep[i] = true
		}
	}
	type span struct{ begin, end int }
	work := []span{}
	for index := start; index < len(messages); {
		if messages[index].Role == "user" {
			index++
			continue
		}
		begin := index
		index++
		for index < len(messages) && messages[index].Role != "user" && messages[index].Role != "assistant" {
			index++
		}
		if messages[begin].Category == RefreshedRead {
			continue
		}
		work = append(work, span{begin, index})
	}
	spent := 0
	for index := len(work) - 1; index >= 0; index-- {
		part := work[index]
		cost := tokenSum(messages[part.begin:part.end])
		if index == len(work)-1 || spent+cost <= allowance {
			for i := part.begin; i < part.end; i++ {
				keep[i] = true
			}
			spent += cost
		}
	}
	return keep
}

func splitOneRule(messages []events.Message, keep map[int]bool) (older, kept []events.Message) {
	for i, message := range messages {
		if keep[i] {
			kept = append(kept, message)
		} else {
			older = append(older, message)
		}
	}
	return
}

func newestOneRule(messages []events.Message, pin string) []events.Message {
	keep := oneRuleKeep(messages, pin, 0)
	_, kept := splitOneRule(messages, keep)
	return kept
}

const fallbackHandOff = "The record can be searched with recall."

// IsSummary is a hand-off a compaction wrote.
func IsSummary(message events.Message) bool {
	return message.Role == "harness" && message.Category == "summary"
}

// CarriedSummaries splits the summaries out of messages, each in its order: newest first
// (item 3c0).
func CarriedSummaries(messages []events.Message) (summaries, rest []events.Message) {
	for _, message := range messages {
		if IsSummary(message) {
			summaries = append(summaries, message)
		} else {
			rest = append(rest, message)
		}
	}
	return
}

func oneRuleSummary(ctx context.Context, request []events.Message, limit int, summarize func([]events.Message, int) (string, error)) (string, string) {
	if summarize == nil {
		return fallbackHandOff, "error"
	}
	text, err := summarize(request, limit)
	if err != nil {
		if issue, ok := err.(SummaryIssue); ok {
			return fallbackHandOff, string(issue)
		}
		reason := "error"
		if strings.Contains(strings.ToLower(err.Error()), "refus") {
			reason = "refusal"
		}
		return fallbackHandOff, reason
	}
	if strings.TrimSpace(text) == "" {
		return fallbackHandOff, "empty"
	}
	return strings.TrimSpace(text), ""
}

func oneRuleTooBig(kept []events.Message, fixed, window, used int) string {
	room := window - fixed
	for _, message := range kept {
		if message.Role == "user" && message.Tokens >= room {
			return fmt.Sprintf("task message is %d tokens and does not fit the %d-token window", message.Tokens, window)
		}
	}
	for i := len(kept) - 1; i >= 0; i-- {
		if kept[i].Role == "tool" && kept[i].Tokens >= room {
			return fmt.Sprintf("newest result is %d tokens and does not fit the %d-token window", kept[i].Tokens, window)
		}
	}
	return fmt.Sprintf("newest work is %d tokens and does not fit the %d-token window", used, window)
}

func estimateTokens(text string) int { return (len([]rune(text))*10 + 35) / 36 }
func messageIDs(messages []events.Message) []string {
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		if message.ID != "" {
			ids = append(ids, message.ID)
		}
	}
	return ids
}

func indexSet(ids []string, messages []events.Message) map[int]bool {
	wanted, out := map[string]bool{}, map[int]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	for index, message := range messages {
		out[index] = wanted[message.ID]
	}
	return out
}

func (c *Compactor) publishOneRule(s *session.Session, runID string, in OneRuleInput, result OneRuleResult, reason string, prune oneRulePrune, affected []string, handoff events.Message, pruneOnly bool, restored []events.Message) {
	if c.bus == nil {
		return
	}
	kind := "fresh"
	if len(prune.ids) > 0 {
		kind = "prune+fresh"
		if pruneOnly {
			kind = "prune"
		}
	}
	source := events.CompactionSummaryData{Outcome: "accepted", Trigger: "threshold", EstimatedPromptTokens: result.BeforeChangeable, Estimated: true}
	if in.Source != nil {
		source = *in.Source
	}
	if reason == "" && source.Reason == "" {
		source.Reason = "whole"
	}
	if reason != "" {
		source.Reason, source.FallbackReason = reason, reason
		if reason != "missing_rules" {
			source.Outcome = "error"
		}
	}
	if kind != "prune" {
		c.bus.Publish(events.New(events.CompactionSummary, s.ID, runID, source))
	}
	data := map[string]any{"kind": kind, "pruned_results": len(prune.ids), "pruned_tokens": prune.tokens, "trigger": source.Trigger, "before": result.BeforeChangeable, "after": result.AfterChangeable, "affected_ids": affected, "summary_message_id": handoff.ID, "role": source.Role, "connection_id": source.ConnectionID, "model": source.Model, "fallback_reason": source.FallbackReason, "usage": source.Usage, "results_kept_by_target": prune.keptByTarget, "files_without_read": prune.filesWithoutRead, "files_without_read_named": prune.files}
	if prune.restoredFiles > 0 {
		data["files_restored"], data["files_restored_named"] = prune.restoredFiles, prune.restoredNames
	}
	c.bus.Publish(events.New(events.Compaction, s.ID, runID, data))
	if handoff.Content != "" {
		c.bus.Publish(events.New(events.MessageAppended, s.ID, runID, map[string]any{"message": handoff}))
	}
	for _, message := range restored {
		c.bus.Publish(events.New(events.MessageAppended, s.ID, runID, events.MessageAppendData{Message: message}))
	}
}
