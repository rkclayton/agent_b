package contextmgr

import (
	"encoding/json"
	"fmt"
	"log"

	"harness/internal/events"
	"harness/internal/recallquery"
	"harness/internal/session"
)

// Filing holds an answered batch only until the next successful reply.
type Filing struct {
	Result events.Message
	Asked  string
}

// RepliedResults uses the actual request, before any new calls can be appended.
func RepliedResults(records []events.Message, window int) []Filing {
	if window <= 0 {
		return nil
	}
	var batch []Filing
	for i := len(records) - 1; i >= 0; i-- {
		m := records[i]
		if m.Role == "assistant" {
			for _, call := range m.ToolCalls {
				for j := range batch {
					if batch[j].Result.ToolCallID == call.ID {
						batch[j].Asked = asked(call)
					}
				}
			}
			break
		}
		if m.Role != "tool" || m.Elided || m.ProtectedResult || len(m.Attachments) != 0 || (m.Category != "results" && m.Category != "fetched") || m.Tokens <= window*3/100 {
			continue
		}
		switch m.Name {
		case "search", "list_dir", "shell", "run_script", "process", "fetch_url", "web_search", "call_service":
			batch = append(batch, Filing{Result: m})
		}
	}
	return batch
}

func asked(call events.ToolCall) string {
	var args map[string]any
	_ = json.Unmarshal([]byte(call.Arguments), &args)
	for _, k := range []string{"command", "path", "endpoint", "query", "url", "pattern", "script", "code", "action", "service"} {
		if s, ok := args[k].(string); ok && s != "" {
			return recallquery.ShortLine(s, 36)
		}
	}
	return call.Name
}

func FileResults(s *session.Session, bus *events.Bus, runID string, batch []Filing) {
	for _, f := range batch {
		m := f.Result
		path := m.SavedResult
		if path == "" {
			id, managed, err := s.SaveRetainedResult(m.Content)
			if err != nil {
				log.Printf("filing tool result: save failed: %v", err)
				continue
			}
			if !managed {
				continue
			}
			path = id
		} else if !s.RetainedResultAvailable(path) {
			continue
		}
		line := fmt.Sprintf("%s %s (%d tokens) %s — recall {\"id\":\"%s:%s\"}", m.Name, f.Asked, m.Tokens, recallquery.Outline(m.Content, 44), m.Name, m.ID)
		tokens := estimateTokens(line)
		if tokens >= 60 || tokens >= m.Tokens || !s.FileResult(m, path, line, tokens) {
			continue
		}
		bus.Publish(events.New(events.MessageUpdated, s.ID, runID, map[string]any{"id": m.ID, "patch": map[string]any{"content": line, "tokens": tokens, "filed": path, "elided": true}}))
	}
}
