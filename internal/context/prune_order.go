package contextmgr

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"harness/internal/events"
)

// Item 36m. A prune removes older results in an order and stops at a target, instead of
// removing every older result at once. Every number here is a share of the room (the window
// less the fixed prompt), never a token count, so a small window behaves as a large one does.

// TargetShare is where a prune stops: the context is brought to this share of the line's
// changeable part (the line less the fixed prompt). A prune also always removes more than half the
// changeable prompt, as every compaction must (the stand-in compaction proof's second condition):
// where that is lower, it is the target.
const TargetShare = .6

// targetShare is TargetShare; the replay test sets others.
var targetShare = TargetShare

// MinimumShare is the least a prune must be able to free, as a share of the room; a crossing
// where the order can free less writes the hand-off instead.
const MinimumShare = .1

// The protected amount is the kept newest work (oneRuleKeep's allowance, a quarter of the
// room): the walk from the newest result back leaves it whole, repeats included.

// commandTools are the tools whose result is command output.
var commandTools = map[string]bool{"shell": true, "process": true, "run_script": true}

const (
	tierSuperseded = iota // a repeat of a later call, or a read the agent has since written or read whole
	tierCommand
	tierFetched
	tierRead
	tierTaskFile // a read of a path the user's own message names
)

type pruneCandidate struct {
	index, tier, saves int
}

type callFacts struct {
	name, key, path string
	whole           bool
}

func factsOf(name, raw string) callFacts {
	var args map[string]any
	_ = json.Unmarshal([]byte(raw), &args)
	canonical, _ := json.Marshal(args) // map keys are sorted, so equal arguments compare equal
	facts := callFacts{name: name, key: name + "\x00" + string(canonical)}
	if path, ok := args["path"].(string); ok {
		facts.path = cleanPath(path)
	}
	_, line := args["line"]
	_, offset := args["offset"]
	_, limit := args["limit"]
	facts.whole = name == "read_file" && !line && !offset && !limit
	return facts
}

func cleanPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
}

// resultFacts maps a tool result's index to what its call asked for.
func resultFacts(messages []events.Message) map[int]callFacts {
	calls := map[string]events.ToolCall{}
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			calls[call.ID] = call
		}
	}
	out := map[int]callFacts{}
	for index, message := range messages {
		if message.Role != "tool" {
			continue
		}
		name := message.Name
		call, ok := calls[message.ToolCallID]
		if ok && name == "" {
			name = call.Name
		}
		if ok {
			out[index] = factsOf(name, call.Arguments)
		} else {
			out[index] = callFacts{name: name}
		}
	}
	return out
}

// pruneOrder lists the older results that may be removed, in the order they are removed.
func pruneOrder(messages []events.Message, keep map[int]bool, pin string) []pruneCandidate {
	facts := resultFacts(messages)
	taskText := ""
	for index := pinIndex(messages, pin); index < len(messages); index++ {
		if messages[index].Role == "user" {
			taskText += "\n" + strings.ToLower(filepath.ToSlash(messages[index].Content))
		}
	}
	// what happens after each index: later calls by key, later writes and whole reads by path
	type later struct{ keys, written, readWhole map[string]bool }
	after := make([]later, len(messages)+1)
	after[len(messages)] = later{map[string]bool{}, map[string]bool{}, map[string]bool{}}
	for index := len(messages) - 1; index >= 0; index-- {
		next := after[index+1]
		current := later{copySet(next.keys), copySet(next.written), copySet(next.readWhole)}
		if fact, ok := facts[index]; ok && fact.key != "" {
			current.keys[fact.key] = true
			if fact.whole && fact.path != "" {
				current.readWhole[fact.path] = true
			}
		}
		for _, call := range messages[index].ToolCalls {
			if call.Name == "write_file" || call.Name == "edit_file" {
				if fact := factsOf(call.Name, call.Arguments); fact.path != "" {
					current.written[fact.path] = true
				}
			}
		}
		after[index] = current
	}
	out := []pruneCandidate{}
	for index, message := range messages {
		if keep[index] || len(prunable([]events.Message{message})) == 0 {
			continue
		}
		fact := facts[index]
		next := after[index+1]
		tier := tierRead
		switch {
		case fact.key != "" && next.keys[fact.key]:
			tier = tierSuperseded
		case fact.name == "read_file" && fact.path != "" && (next.written[fact.path] || next.readWhole[fact.path]):
			tier = tierSuperseded
		case commandTools[fact.name]:
			tier = tierCommand
		case message.Category == "fetched":
			tier = tierFetched
		case fact.name == "read_file" && fact.path != "" && strings.Contains(taskText, fact.path):
			tier = tierTaskFile
		}
		stub := PruneStubIn(messages, message)
		out = append(out, pruneCandidate{index: index, tier: tier, saves: max(0, message.Tokens-estimateTokens(stub))})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].tier < out[j].tier })
	return out
}

func copySet(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	for key := range in {
		out[key] = true
	}
	return out
}

// pruneInOrder removes candidates in order until at least need tokens are freed.
func pruneInOrder(messages []events.Message, order []pruneCandidate, need int) ([]events.Message, oneRulePrune, int) {
	out, prune := append([]events.Message(nil), messages...), oneRulePrune{}
	removed := 0
	for _, candidate := range order {
		if prune.saved >= need {
			break
		}
		message := out[candidate.index]
		stub := PruneStubIn(messages, message)
		prune.ids, prune.tokens = append(prune.ids, message.ID), prune.tokens+message.Tokens
		out[candidate.index].Content, out[candidate.index].Tokens, out[candidate.index].Estimated, out[candidate.index].Elided = stub, estimateTokens(stub), true, true
		prune.saved += message.Tokens - out[candidate.index].Tokens
		removed++
	}
	return out, prune, len(order) - removed
}

// PruneStubIn is the one line an older result becomes, naming what it was: the file and range
// of a read, the start of a command (item 36m). Without its call it is PruneStub's line.
func PruneStubIn(messages []events.Message, message events.Message) string {
	name := message.Name
	if name == "" {
		name = "tool"
	}
	call, ok := callFor(messages, message.ToolCallID)
	if !ok {
		return PruneStub(message)
	}
	what := describeCall(name, call.Arguments)
	if what == "" {
		return PruneStub(message)
	}
	return fmt.Sprintf("[%s %s removed at compaction, %d tokens; recall reads it]", name, what, message.Tokens)
}

func describeCall(name, raw string) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(raw), &args)
	if name == "read_file" {
		path, _ := args["path"].(string)
		if path == "" {
			return ""
		}
		if line := number(args["line"], 0); line > 0 {
			return fmt.Sprintf("%s lines %d–%d", path, line, line+number(args["lines"], 200)-1)
		}
		_, hasOffset := args["offset"]
		_, hasLimit := args["limit"]
		if hasOffset || hasLimit {
			offset := number(args["offset"], 1)
			if limit := number(args["limit"], 0); limit > 0 {
				return fmt.Sprintf("%s bytes %d–%d", path, offset, offset+limit-1)
			}
			return fmt.Sprintf("%s from byte %d", path, offset)
		}
		return path + " whole"
	}
	if commandTools[name] {
		for _, key := range []string{"command", "script", "code"} {
			if command, ok := args[key].(string); ok && strings.TrimSpace(command) != "" {
				command = strings.Join(strings.Fields(command), " ")
				if runes := []rune(command); len(runes) > 80 {
					command = string(runes[:80]) + "…"
				}
				return fmt.Sprintf("%q", command)
			}
		}
	}
	return ""
}

// maxNamedFiles is how many files with no read left the line names; the rest are counted.
const maxNamedFiles = 20

// filesWithoutRead lists the files every read of which is now removed, most recently read
// first, and how many there are in all.
func filesWithoutRead(messages []events.Message) ([]string, int) {
	facts := resultFacts(messages)
	type file struct {
		path string
		last int
		live bool
	}
	byPath := map[string]*file{}
	for index, message := range messages {
		fact, ok := facts[index]
		if !ok || fact.name != "read_file" || fact.path == "" {
			continue
		}
		call, _ := callFor(messages, message.ToolCallID)
		var args map[string]any
		_ = json.Unmarshal([]byte(call.Arguments), &args)
		shown, _ := args["path"].(string)
		entry := byPath[fact.path]
		if entry == nil {
			entry = &file{path: strings.TrimSpace(shown)}
			byPath[fact.path] = entry
		}
		entry.last = index
		entry.live = entry.live || !message.Elided
	}
	gone := []*file{}
	for _, entry := range byPath {
		if !entry.live {
			gone = append(gone, entry)
		}
	}
	sort.Slice(gone, func(i, j int) bool { return gone[i].last > gone[j].last })
	names := []string{}
	for index, entry := range gone {
		if index == maxNamedFiles {
			break
		}
		names = append(names, entry.path)
	}
	return names, len(gone)
}

// prunedLine is the one harness line a prune-only crossing leaves in context: what is gone,
// and no instruction.
func prunedLine(prune oneRulePrune, files []string, total int) string {
	line := fmt.Sprintf("%s%d results, %d tokens removed; nothing summarized", PrunedPrefix, len(prune.ids), prune.tokens)
	if total == 0 {
		return line
	}
	line += "; no read left of: " + strings.Join(files, ", ")
	if total > len(files) {
		line += fmt.Sprintf(" (and %d more)", total-len(files))
	}
	return line
}
