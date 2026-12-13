package agent

import (
	"strings"
	"time"

	"harness/internal/events"
	"harness/internal/llm"
)

// This state belongs to one provider attempt. Publish its measurements with the
// successful response, after the retry loop has discarded any failed attempts.
type modelOutputTiming struct {
	started, firstToken, firstText time.Time
}

func (m *modelOutputTiming) observe(delta llm.Delta) {
	if delta.Text == "" || (!m.firstToken.IsZero() && !m.firstText.IsZero()) {
		return
	}
	switch delta.Kind {
	case "content", "reasoning", "tool_call":
		visible := delta.Kind == "content" && m.firstText.IsZero() && strings.TrimSpace(delta.Text) != ""
		if !m.firstToken.IsZero() && !visible {
			return
		}
		now := time.Now()
		if m.firstToken.IsZero() {
			m.firstToken = now
		}
		if visible {
			m.firstText = now
		}
	}
}

func (m modelOutputTiming) result(content string, ended time.Time) *events.ModelOutputTiming {
	if m.started.IsZero() {
		return nil
	}
	result := events.ModelOutputTiming{FirstTokenMS: -1, FirstVisibleTextMS: -1}
	if !m.firstToken.IsZero() {
		result.FirstTokenMS = m.firstToken.Sub(m.started).Milliseconds()
	}
	if strings.TrimSpace(content) != "" {
		if m.firstText.IsZero() {
			m.firstText = ended
		}
		if !m.firstText.Before(m.started) {
			result.FirstVisibleTextMS = m.firstText.Sub(m.started).Milliseconds()
		}
	}
	if result.FirstTokenMS < 0 && result.FirstVisibleTextMS < 0 {
		return nil
	}
	return &result
}
