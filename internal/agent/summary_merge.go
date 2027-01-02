package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	contextmgr "harness/internal/context"
	"harness/internal/events"
	"harness/internal/failure"
	"harness/internal/llm"
)

// Item 3c0 (operator 2026-12-20: "take the last 10 summaries, read them all and make it 1
// summary, read back in chat to fill gaps as needed. use recall tool"). When enabled,
// compaction keeps the newest four as written. For six older ones the model
// is given them together, may read back into this chat with recall, and writes one summary
// that replaces them. A failed merge keeps the summaries and the run goes on.

const mergeInstruction = "These are this chat's older summaries, oldest first. Write ONE hand-off of the historical record, with these headings:\nDONE:\nFILES CHANGED:\nOPEN QUESTIONS:\nOmit NEXT lists. Describe past blockers, waits and running work only as historical facts. The four newer summaries carry current status. Preserve decisions, paths, names, numbers and exact error texts. Use recall to recover missing detail when needed."

// Keep the current hand-off and the three preceding it intact.
const (
	mergeSummaryCount  = 10
	mergedOldSummaries = 6
)

// maybeMergeSummaries runs after a compaction that wrote a summary.
func (x *runState) maybeMergeSummaries(result contextmgr.OneRuleResult, line float64) {
	if x.r.cfg().Context.MergeSummariesAfter == 0 || !result.Changed || result.HandOffTokens == 0 || result.Stop != "" || x.ctx.Err() != nil {
		return
	}
	summaries, _ := contextmgr.CarriedSummaries(x.s.RunMessages())
	if len(summaries) < mergeSummaryCount {
		return
	}
	x.mergeSummaries(summaries[len(summaries)-mergedOldSummaries:], line)
}

func (x *runState) mergeSummaries(summaries []events.Message, line float64) {
	started := time.Now()
	var text string
	var recalls int
	var err error
	x.r.stageReason(x.s, x.runID, x.turn, "compact", "merge_summaries", func() {
		text, recalls, err = x.mergeConversation(summaries, line)
	})
	data := map[string]any{
		"kind": "merge", "trigger": "merge_summaries", "merged": len(summaries), "recalls": recalls,
		"duration_ms":        time.Since(started).Milliseconds(),
		"files_without_read": 0, "files_without_read_named": []string{},
	}
	if err == nil && text == "" {
		err = fmt.Errorf("empty merged summary")
		data["fallback_reason"] = "empty"
	}
	if err != nil {
		// the summaries stay as they were and the run continues
		if data["fallback_reason"] == nil {
			data["fallback_reason"] = "error"
			code := failure.Code(err)
			data["local_cause"], data["error_type"] = code, fmt.Sprintf("%T", err)
			data["message"] = failure.Lookup(code).Message("Merge hand-offs", err) + " Previous summaries kept."
		}
		data["outcome"] = "kept"
		x.r.bus.Publish(events.New(events.Compaction, x.s.ID, x.runID, data))
		return
	}
	messages := x.s.RunMessages()
	carried, rest := contextmgr.CarriedSummaries(messages)
	before := 0
	for _, message := range messages {
		before += message.ContextTokens()
	}
	merged := events.Message{ID: x.r.id("m"), Role: "harness", Category: "summary", Content: text, Tokens: estimatedTokenCount(text), Estimated: true}
	prefix := append([]events.Message(nil), carried[:len(carried)-len(summaries)]...)
	carried = summaries
	x.s.ReplaceRunMessages(append(append(prefix, merged), rest...))
	after := before - tokenTotal(carried) + merged.Tokens
	x.s.RecordCompaction(after - before)
	data["outcome"], data["before"], data["after"] = "merged", before, after
	data["summary_message_id"] = merged.ID
	ids := make([]string, 0, len(carried))
	for _, message := range carried {
		ids = append(ids, message.ID)
	}
	data["affected_ids"] = ids
	x.r.bus.Publish(events.New(events.Compaction, x.s.ID, x.runID, data))
	x.r.bus.Publish(events.New(events.MessageAppended, x.s.ID, x.runID, events.MessageAppendData{Message: merged, MergedSummary: true}))
}

// mergeConversation asks the model for the one summary. Recall is offered while the
// conversation stays under the chat's own compaction line; past it the model is asked
// for the summary with no tool, so the merge always ends in an answer or an error.
func (x *runState) mergeConversation(summaries []events.Message, line float64) (string, int, error) {
	// carried newest first; the model reads them oldest first
	var body strings.Builder
	for i := range summaries {
		fmt.Fprintf(&body, "Summary %d of %d:\n%s\n\n", i+1, len(summaries), summaries[len(summaries)-1-i].Content)
	}
	body.WriteString(mergeInstruction)
	messages := []llm.Message{{Role: "user", Content: body.String()}}
	window, fixed := x.budget.Ceiling, fixedContextTokens(x.budget)
	if window <= 0 {
		window = x.budget.NCtx
	}
	limit := fixed + int(line*float64(max(0, window-fixed)))
	maxTokens := max(500, int(.03*float64(max(0, window-fixed))))
	var schemas []any
	if x.offers("recall") {
		schemas = x.r.tools.ForSession(x.s).Schemas(map[string]bool{"recall": true})
	}
	recalls := 0
	retried := false
	for {
		request := llm.Request{Messages: messages, MaxTokens: maxTokens}
		if len(schemas) > 0 && fixed+mergeTokens(messages) < limit {
			request.Tools, request.ToolChoice = schemas, "auto"
		}
		response, err := llm.New(x.connection).Chat(x.ctx, request)
		if err != nil {
			return "", recalls, err
		}
		x.s.RecordCompactionModel(response.Usage.PromptTokens, response.Usage.CompletionTokens)
		if len(response.ToolCalls) == 0 || request.Tools == nil {
			issue := contextmgr.ArchiveHandOffIssue(response.Content, response.FinishReason, len(response.ToolCalls))
			if issue == "cut" && !retried && x.ctx.Err() == nil {
				retried = true
				maxTokens *= 2
				continue
			}
			if issue != "" {
				return "", recalls, contextmgr.SummaryIssue(issue)
			}
			return strings.TrimSpace(response.Content), recalls, nil
		}
		messages = append(messages, llm.Message{Role: "assistant", Content: response.Content, ToolCalls: response.ToolCalls})
		for _, call := range response.ToolCalls {
			content := "error: only recall is available while summaries are merged"
			if call.Function.Name == "recall" {
				var args map[string]any
				if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
					content = "error: the arguments are not a JSON object"
				} else {
					content = x.r.tools.CallDetailed(x.ctx, x.s, "recall", args).Content
					recalls++
				}
			}
			messages = append(messages, llm.Message{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: content})
		}
	}
}

// offers reports whether this run's tools include name.
func (x *runState) offers(name string) bool {
	for _, item := range x.schemas {
		schema, _ := item.(map[string]any)
		function, _ := schema["function"].(map[string]any)
		if function != nil && function["name"] == name {
			return true
		}
	}
	return false
}

func mergeTokens(messages []llm.Message) int {
	total := 0
	for _, message := range messages {
		encoded, _ := json.Marshal(message)
		total += estimatedTokenCount(string(encoded))
	}
	return total
}

func tokenTotal(messages []events.Message) int {
	total := 0
	for _, message := range messages {
		total += message.Tokens
	}
	return total
}
