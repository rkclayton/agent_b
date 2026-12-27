package contextmgr

import (
	"encoding/json"
	"slices"

	"harness/internal/events"
)

const RefreshedRead = "refreshed_read"

// InsertRefreshedReads keeps a completed answer last when compaction runs as a
// turn finishes. Replay places each journaled refresh at the same boundary.
func InsertRefreshedReads(messages []events.Message, restored ...events.Message) []events.Message {
	index := len(messages)
	if index > 0 {
		last := messages[index-1]
		if last.Role == "assistant" && last.Category != RefreshedRead && len(last.ToolCalls) == 0 {
			index--
		}
	}
	return slices.Insert(messages, index, restored...)
}

type recentFile struct {
	path, key, arguments string
	edited               bool
}

// recentFiles walks completed calls from newest to oldest. A later edit makes the
// path more recent but leaves its last read selector available for the refresh.
func recentFiles(messages []events.Message) []recentFile {
	calls := make(map[string]events.ToolCall)
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			calls[call.ID] = call
		}
	}
	var files []recentFile
	positions := make(map[string]int)
	for _, message := range slices.Backward(messages) {
		if message.Role != "tool" || message.OK != nil && !*message.OK {
			continue
		}
		call := calls[message.ToolCallID]
		if call.Name != "read_file" && call.Name != "edit_file" && call.Name != "write_file" {
			continue
		}
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) != nil || args.Path == "" {
			continue
		}
		key := cleanPath(args.Path)
		i, found := positions[key]
		if !found {
			i = len(files)
			positions[key] = i
			files = append(files, recentFile{path: args.Path, key: key, edited: call.Name != "read_file"})
		}
		if call.Name == "read_file" && files[i].arguments == "" {
			files[i].arguments = call.Arguments
		}
	}
	return files
}

func liveReadPaths(messages []events.Message) map[string]bool {
	paths := make(map[string]bool)
	for index, fact := range resultFacts(messages) {
		message := messages[index]
		if fact.name == "read_file" && !message.Elided && (message.OK == nil || *message.OK) {
			paths[fact.path] = true
		}
	}
	return paths
}

// refreshAllowance is the smallest tested share at the replay windows that
// reached 75% coverage. At 32k the replay used the full quarter.
func refreshAllowance(window, room int) int {
	switch {
	case window >= 98304:
		return room / 10
	case window >= 49152:
		return room * 21 / 100
	default:
		return room / 4
	}
}

func refreshCompactionFiles(in OneRuleInput, files []recentFile, kept []events.Message, budget int) (oneRulePrune, []events.Message) {
	var stats oneRulePrune
	var restored []events.Message
	live := liveReadPaths(kept)
	known := make(map[string]bool)
	for _, fact := range resultFacts(kept) {
		if fact.name == "read_file" {
			known[fact.path] = true
		}
	}
	const unavailable = "Path retained at compaction. File contents are unavailable in this context."
	stubCost := estimateTokens(unavailable) + 12
	var pathBudget, named int
	for _, file := range files {
		if named == maxNamedFiles {
			break
		}
		if !live[file.key] && !known[file.key] {
			args := pathOnlyArguments(file.path)
			pathBudget += stubCost + events.ToolCallTokens([]events.ToolCall{{Name: "read_file", ID: "restore-m-000000", Arguments: args}})
			named++
		}
	}
	pathBudget = min(budget, pathBudget)
	budget -= pathBudget
	for _, file := range files {
		if live[file.key] && !file.edited {
			continue
		}
		arguments := file.arguments
		if arguments == "" {
			arguments = pathOnlyArguments(file.path)
		}
		call := events.ToolCall{ID: "restore-" + in.HandOffID, Name: "read_file", Arguments: arguments}
		cost := events.ToolCallTokens([]events.ToolCall{call}) + 12
		if in.RefreshRead != nil && in.MessageID != nil && budget > cost {
			content, ok := in.RefreshRead(arguments, budget-cost)
			if tokens := estimateTokens(content); ok && tokens+cost <= budget {
				restored = appendRefreshPair(restored, in.MessageID, call, content, cost, tokens, true)
				stats.restoredFiles++
				if len(stats.restoredNames) < maxNamedFiles {
					stats.restoredNames = append(stats.restoredNames, file.path)
				}
				budget -= cost + tokens
				continue
			}
		}
		if live[file.key] {
			continue
		}
		if in.MessageID != nil && !known[file.key] && named > 0 {
			call.Arguments = pathOnlyArguments(file.path)
			cost = events.ToolCallTokens([]events.ToolCall{call}) + 12
			if tokens := estimateTokens(unavailable); cost+tokens <= pathBudget {
				restored = appendRefreshPair(restored, in.MessageID, call, unavailable, cost, tokens, false)
				pathBudget -= cost + tokens
				named--
			}
		}
		if file.arguments != "" {
			stats.filesWithoutRead++
			if len(stats.files) < maxNamedFiles {
				stats.files = append(stats.files, file.path)
			}
		}
	}
	return stats, restored
}

func pathOnlyArguments(path string) string {
	encoded, _ := json.Marshal(map[string]string{"path": path})
	return string(encoded)
}

func appendRefreshPair(messages []events.Message, id func() string, call events.ToolCall, content string, callTokens, resultTokens int, ok bool) []events.Message {
	call.ID = "restore-" + id()
	return append(messages,
		events.Message{ID: id(), Role: "assistant", ToolCalls: []events.ToolCall{call}, Category: RefreshedRead, Tokens: callTokens, Estimated: true},
		events.Message{ID: id(), Role: "tool", Name: call.Name, ToolCallID: call.ID, Content: content, Category: RefreshedRead, Tokens: resultTokens, Estimated: true, Elided: !ok, OK: &ok})
}
