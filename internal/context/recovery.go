package contextmgr

import (
	"strings"

	"harness/internal/events"
)

// SummaryIssue is a fixed failure class passed back by the model adapter.
type SummaryIssue string

func (s SummaryIssue) Error() string { return string(s) }

// Recover whole assistant/tool exchanges newest first. Small results remain
// intact. For a large result keep the call and a reference to its journal.
func recoverWork(messages, kept, carried []events.Message, quarter, room int, protected map[int]bool, id string) ([]events.Message, []events.Message) {
	keep := indexSet(messageIDs(kept), messages)
	budget := min(quarter, room-tokenSum(carried)) - tokenSum(kept)
	for end := len(messages); end > 0; {
		begin := end - 1
		for begin > 0 && messages[begin].Role == "tool" && messages[begin].ToolCallID != "" {
			begin--
		}
		group := messages[begin:end]
		end = begin
		if keep[begin] || IsSummary(group[0]) || typed(group[0]) {
			continue
		}
		for i := range group {
			m := &group[i]
			if m.Role == "tool" && !m.Elided && !protected[begin+i] {
				stub := PruneStub(*m)
				if estimateTokens(stub) < m.ContextTokens() {
					m.Content = stub
					m.Tokens = estimateTokens(stub)
					m.Elided = true
					m.Estimated = true
				}
			}
		}
		cost := tokenSum(group)
		if cost > budget {
			continue
		}
		for j := range group {
			keep[begin+j] = true
		}
		budget -= cost
	}
	_, recovered := splitOneRule(messages, keep)
	return recovered, nil
}

func fitPrevious(messages, kept, additions []events.Message, pin, id string, limit int) ([]events.Message, []events.Message) {
	left := limit - tokenSum(additions)
	for _, m := range kept {
		if m.Category == ruleCategory || m.Category == "user_excerpt" {
			left -= m.ContextTokens()
		}
	}
	selected := indexSet(messageIDs(kept), messages)
	for i := pinIndex(messages, pin) - 1; i >= 0; i-- {
		m := messages[i]
		if !typed(m) {
			continue
		}
		if selected[i] && m.ContextTokens() <= left {
			left -= m.ContextTokens()
			continue
		}
		if selected[i] {
			for k, x := range kept {
				if x.ID == m.ID {
					kept = append(kept[:k], kept[k+1:]...)
					break
				}
			}
		}
		const pointer = "\n[Middle omitted. Use recall for the full message.]\n"
		if left <= estimateTokens(pointer)+10 {
			continue
		}
		runes := []rune(m.Content)
		n := min(len(runes)/2, (left-estimateTokens(pointer)-10)*18/10)
		if n <= 0 || 2*n >= len(runes) {
			continue
		}
		text := "Earlier user message:\n" + strings.TrimSpace(string(runes[:n])) + pointer + strings.TrimSpace(string(runes[len(runes)-n:]))
		additions = append(additions, events.Message{ID: id + "-excerpt", Role: "harness", Category: "user_excerpt", Content: text, Tokens: estimateTokens(text), Estimated: true})
		left = 0
	}
	return kept, additions
}
