package contextmgr

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"harness/internal/events"
)

const ruleCategory = "standing_rules"

// Only local, attributable sources can supply a standing instruction. In
// particular, generated user-role mail is not a message from the operator.
func typed(m events.Message) bool {
	return m.Role == "user" && m.AgentMail == nil && m.ScheduleName == "" && !m.ScheduledDraft && m.PlaceLabel == ""
}

func instructionSources(messages []events.Message) map[string]events.Message {
	sources := map[string]events.Message{}
	facts := resultFacts(messages)
	for i, m := range messages {
		if m.ID == "" || m.Elided || m.OK != nil && !*m.OK {
			continue
		}
		if typed(m) || m.Role == "tool" && (facts[i].name == "ask" || facts[i].name == "read_file") && m.Category != "fetched" {
			sources[m.ID] = m
		}
	}
	return sources
}

// Protect the first successful local read in the task together with the
// assistant call and sibling results. Never strand a tool result.
func startingRead(messages []events.Message, pin string) map[int]bool {
	start := pinIndex(messages, pin)
	protected := map[int]bool{}
	facts := resultFacts(messages)
	for i := start; i < len(messages); i++ {
		m := messages[i]
		if facts[i].name != "read_file" || m.Elided || m.OK != nil && !*m.OK || m.Category == RefreshedRead {
			continue
		}
		left := i
		if m.ToolCallID != "" {
			for left > start && messages[left-1].Role == "tool" {
				left--
			}
			if left > start && len(messages[left-1].ToolCalls) > 0 {
				left--
			}
		}
		for j := left; j <= i || j < len(messages) && messages[j].Role == "tool" && m.ToolCallID != ""; j++ {
			protected[j] = true
		}
		break
	}
	return protected
}

func TrimOrder(messages []events.Message, pin string) []int {
	protected := startingRead(messages, pin)
	var indexes []int
	for _, c := range pruneOrder(messages, protected, pin) {
		indexes = append(indexes, c.index)
	}
	return indexes
}

// Spend the instruction allowance before sizing recent work. Very short
// acknowledgments are selected last by length, regardless of their wording.
func protectInstructions(messages []events.Message, pin string, limit int) (map[int]bool, int) {
	keep := startingRead(messages, pin)
	spent := 0
	fileCost := 0
	for i := range keep {
		fileCost += messages[i].ContextTokens()
	}
	for i, m := range messages {
		if m.Category == ruleCategory {
			keep[i] = true
			spent += m.ContextTokens()
		}
	}
	start := pinIndex(messages, pin)
	for _, short := range []bool{false, true} {
		for i := start - 1; i >= 0; i-- {
			m := messages[i]
			if !typed(m) || (len([]rune(strings.TrimSpace(m.Content))) <= 4) != short {
				continue
			}
			cost := m.ContextTokens()
			if cost <= limit-spent {
				keep[i] = true
				spent += cost
			}
		}
	}
	for i, m := range messages {
		if m.Category == "user_excerpt" && spent+m.ContextTokens() <= limit {
			keep[i] = true
			spent += m.ContextTokens()
		}
	}
	return keep, spent + fileCost
}

func keepWork(messages []events.Message, pin string, budget int, protected map[int]bool) map[int]bool {
	keep := oneRuleKeep(messages, pin, max(0, budget))
	for i := range protected {
		keep[i] = true
	}
	return keep
}

func ruleQuote(m events.Message) string {
	_, quote, _ := strings.Cut(m.Content, "\n")
	return quote
}

// Each carried quote is an ordinary durable context message. Updates retire
// the old id through the same compaction event used for work.
func applyQuotes(text string, sources map[string]events.Message, kept []events.Message, id string, limit int) (string, []events.Message, []events.Message) {
	body, lines, found := strings.Cut(text, "\nRULES:")
	if !found {
		return text, kept, nil
	}
	active := map[string]bool{}
	for _, m := range kept {
		if m.Category == ruleCategory {
			q := ruleQuote(m)
			active[q] = true
			limit -= m.ContextTokens()
		}
	}
	var added []events.Message
	var unverified []string
	for i, line := range strings.Split(lines, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var claim struct{ Source, Quote, Withdraw string }
		if json.Unmarshal([]byte(line), &claim) != nil || strings.TrimSpace(claim.Quote) == "" {
			unverified = append(unverified, line)
			continue
		}
		src, ok := sources[claim.Source]
		if !ok || !strings.Contains(src.Content, claim.Quote) {
			unverified = append(unverified, line)
			continue
		}
		if claim.Withdraw != "" {
			if !typed(src) || !active[claim.Withdraw] {
				unverified = append(unverified, line)
				continue
			}
			match := func(m events.Message) bool {
				if m.Category == ruleCategory && ruleQuote(m) == claim.Withdraw {
					limit += m.ContextTokens()
					return true
				}
				return false
			}
			kept = slices.DeleteFunc(kept, match)
			added = slices.DeleteFunc(added, match)
			delete(active, claim.Withdraw)
			continue
		}
		if active[claim.Quote] {
			continue
		}
		content := "Standing instruction from " + claim.Source + "\n" + claim.Quote
		cost := estimateTokens(content)
		if cost > limit {
			unverified = append(unverified, line)
			continue
		}
		limit -= cost
		added = append(added, events.Message{ID: fmt.Sprintf("%s-rule-%d", id, i), Role: "harness", Category: ruleCategory, Content: content, Tokens: cost, Estimated: true})
		active[claim.Quote] = true
	}
	if len(unverified) > 0 {
		body += "\nUnverified excerpts:\n" + strings.Join(unverified, "\n")
	}
	return strings.TrimSpace(body), kept, added
}

func handOffRecords(in OneRuleInput, older, kept []events.Message) []events.Message {
	records := make([]events.Message, 0, len(older)+2)
	var context strings.Builder
	if in.Instructions != "" {
		context.WriteString(in.Instructions)
	}
	for _, m := range kept {
		if typed(m) || m.Category == ruleCategory {
			fmt.Fprintf(&context, "\n[%s] %s", m.ID, m.Content)
		}
	}
	if context.Len() > 0 {
		text := "Context only. Summarize the work separately.\n" + context.String()
		records = append(records, events.Message{Role: "system", Content: text, Tokens: estimateTokens(text)})
	}
	records = append(records, older...)
	return append(records, events.Message{Role: "user", Content: HandOffInstruction})
}

// Classify only the structured hand-off response. This never decides whether
// a chat runs or whether any tool may be called.
func HandOffIssue(text, finish string, tools int) string {
	return handOffIssue(text, finish, tools, []string{"DONE:", "NEXT:", "FILES CHANGED:", "OPEN QUESTIONS:"})
}

func ArchiveHandOffIssue(text, finish string, tools int) string {
	return handOffIssue(text, finish, tools, []string{"DONE:", "FILES CHANGED:", "OPEN QUESTIONS:"})
}

func handOffIssue(text, finish string, tools int, headings []string) string {
	switch {
	case finish == "length" || finish == "max_tokens":
		return "cut"
	case tools > 0:
		return "tool_call"
	case strings.TrimSpace(text) == "null":
		return "null"
	case strings.TrimSpace(text) == "":
		return "empty"
	}
	remaining := "\n" + strings.TrimSpace(text)
	for _, heading := range headings {
		_, tail, ok := strings.Cut(remaining, "\n"+heading)
		if !ok {
			return "headings"
		}
		remaining = tail
	}
	return ""
}
