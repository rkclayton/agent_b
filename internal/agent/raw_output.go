package agent

import (
	"regexp"
	"strconv"

	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func (r *Runner) outputSaver(s *session.Session) func(string) (string, error) {
	return func(raw string) (string, error) {
		path, offset, err := r.saveToolResult(s, raw)
		if err != nil {
			return "", err
		}
		return s.RetainedResultID(path, offset, raw), nil
	}
}

// Repair the active model history before accounting or summarisation.
// The journal still contains the original result.
func (r *Runner) restoreOutputText(s *session.Session, messages []events.Message) {
	for _, m := range messages {
		if m.Role != "tool" || m.Elided {
			continue
		}
		path := ""
		text := tools.OutputText(m.Content, func(raw string) (string, error) {
			var err error
			path, err = r.outputSaver(s)(raw)
			return path, err
		})
		if text != m.Content {
			s.FileResult(m, path, text, inspectionEstimate(text))
		}
	}
}

// Match only a server's reported input count. A maximum alone and the
// requested output allowance are not measurements of the prompt.
var reportedInput = regexp.MustCompile(`(?i)\b(?:request|input|prompt|messages? (?:resulted in|contain)|you requested)\s*(?:has |length[: ]+|size[: ]+|is )?\(?([0-9]+) tokens\b`)

func (x *runState) retryCountedRefusal() bool {
	failure := llm.StreamFailureOf(x.callErr)
	if failure == nil || failure.Kind != llm.StreamRefused || x.answerBegan || x.countedRetryTurn == x.turn {
		return false
	}
	count := failure.PromptTokens
	if count <= 0 {
		if match := reportedInput.FindStringSubmatch(failure.RefusalMessage()); len(match) > 1 {
			parsed, err := strconv.Atoi(match[1])
			if err == nil {
				count = parsed
			}
		}
	}
	if count <= 0 {
		return false
	}
	x.countedRetryTurn = x.turn
	result := x.compactAt(x.hardLine(), "server_refusal", count)
	if !result.Changed {
		return false
	}
	if x.modelRetries != nil {
		x.modelRetries.Add(1)
	}
	x.compacted = true
	x.compactionBefore = count
	x.r.bus.Publish(events.New(events.ModelRetry, x.s.ID, x.runID, map[string]any{"turn": x.turn, "reason": "context_rejected", "attempt": 1, "max_attempts": 1, "prompt_tokens": count}))
	x.turn--
	return true
}
