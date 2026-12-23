package web

import (
	"context"
	"fmt"
	"math"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/llm"
)

func scoreBand(value float64, borders ...float64) int {
	band := 0
	for _, border := range borders {
		if value >= border {
			band++
		}
	}
	return band
}

func (s *Server) localScore(ctx context.Context, connection config.Connection, measured *config.Measurement) (*config.LocalScore, error) {
	if !config.LocalServerAddress(connection.BaseURL) {
		return nil, nil
	}
	if measured.BriefsRun != 10 || measured.ContextWindow <= 0 {
		return nil, fmt.Errorf("tool calls or context window were not measured")
	}
	started, first := time.Now(), time.Time{}
	response, err := llm.New(&connection).ChatStream(ctx, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Write a short paragraph explaining how a bicycle works."}}, MaxTokens: 128}, func(delta llm.Delta) {
		if first.IsZero() && delta.Text != "" && (delta.Kind == "content" || delta.Kind == "reasoning" || delta.Kind == "tool_call") {
			first = time.Now()
		}
	})
	finished := time.Now()
	if err != nil {
		return nil, err
	}
	if first.IsZero() || response.Usage.CompletionTokens < 2 || response.Usage.PromptTokens <= 0 || !finished.After(first) {
		return nil, fmt.Errorf("model did not report streaming token measurements")
	}
	available, err := hostplatform.AvailableMemory(ctx)
	if err != nil {
		return nil, err
	}
	result := &config.LocalScore{Formula: 1, Speed: float64(response.Usage.CompletionTokens-1) / finished.Sub(first).Seconds(), FirstAnswer: first.Sub(started).Seconds(), Context: measured.ContextWindow, Tools: measured.Passed, Memory: float64(available) / (1 << 30)}
	speed := scoreBand(result.Speed, 2, 5, 10, 15, 20, 30, 50, 80)
	firstAnswer := scoreBand(-result.FirstAnswer, -60, -30, -15, -8, -4, -2, -1, -.5)
	window := scoreBand(float64(result.Context), 4096, 8192, 16384, 32768, 65536, 131072, 262144)
	memory := scoreBand(result.Memory, .5, 1, 2, 4, 8, 16, 32)
	result.Value = int(math.Round(25*float64(speed)/8 + 20*float64(firstAnswer)/8 + 15*float64(window)/7 + 25*float64(result.Tools)/10 + 15*float64(memory)/7))
	prompt := []string{"under_1k", "1k_4k", "4k_16k", "over_16k"}[scoreBand(float64(response.Usage.PromptTokens), 1024, 4096, 16385)]
	s.queueRunTelemetry(events.FirstRunScore, map[string]any{"formula": 1, "score": min(9, result.Value/10), "speed": speed, "first_answer": firstAnswer, "context": window, "tools": result.Tools, "memory": memory, "prompt": prompt, "load": "warm"})
	return result, nil
}
