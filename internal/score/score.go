// Package score turns five measurements of a local model into one number.
// docs/SCORE.md is the account of the formula: a change here is a change there
// and a new Formula number.
package score

import "math"

// Formula is the version of the weights and ranges below.
const Formula = 1

// Facts are measured on this machine in the quick test, never estimated.
type Facts struct {
	TokensPerSecond float64 `json:"tokens_per_second"`
	FirstAnswerMS   int64   `json:"first_answer_ms"`
	ContextTokens   int     `json:"context_tokens"`
	ToolCalls       int     `json:"tool_calls"` // right, of ten
	MemoryLeftBytes int64   `json:"memory_left_bytes"`
	PromptTokens    int     `json:"prompt_tokens"`
	Cold            bool    `json:"cold,omitempty"` // the test had to load the model first
}

// Result is what the screen shows. Shares are 0-100, in the order of Facts.
type Result struct {
	Formula    int    `json:"formula"`
	Score      int    `json:"score"`
	Line       string `json:"line"`
	Suggestion string `json:"suggestion,omitempty"`
	Shares     [5]int `json:"shares"`
	Facts      Facts  `json:"facts"`
}

const (
	speed = iota
	firstAnswer
	contextWindow
	toolUse
	memoryLeft
)

var weights = [5]float64{speed: .30, firstAnswer: .20, contextWindow: .15, toolUse: .25, memoryLeft: .10}

const floorShare = .01 // keeps one empty factor from hiding the other four

const gib = 1 << 30

// Known says whether all five were measured; without that there is no score.
func (f Facts) Known() bool {
	return f.TokensPerSecond > 0 && f.FirstAnswerMS > 0 && f.ContextTokens > 0 && f.ToolCalls >= 0 && f.MemoryLeftBytes >= 0
}

// Of computes the score: the weighted geometric mean of five shares.
func Of(f Facts) Result {
	shares := [5]float64{
		speed:         between(f.TokensPerSecond, 2, 60),
		firstAnswer:   1 - between(float64(f.FirstAnswerMS)/1000, .5, 30),
		contextWindow: between(float64(f.ContextTokens), 4<<10, 128<<10),
		toolUse:       min(1, float64(f.ToolCalls)/10),
		memoryLeft:    between(float64(f.MemoryLeftBytes)/gib, .5, 8),
	}
	result, sum, weakest := Result{Formula: Formula, Facts: f}, 0.0, speed
	for i, share := range shares {
		result.Shares[i] = int(math.Round(share * 100))
		if share < shares[weakest] {
			weakest = i
		}
		if i == toolUse {
			share = share * share * share // three calls in a row have to work
		}
		sum += weights[i] * math.Log(max(share, floorShare))
	}
	result.Score = int(math.Round(100 * math.Exp(sum)))
	if f.ToolCalls < 7 {
		weakest = toolUse
	}
	result.Line, result.Suggestion = words(result.Score, weakest)
	return result
}

// between places a value on a logarithmic scale from low (0) to high (1).
func between(value, low, high float64) float64 {
	if value <= low {
		return 0
	}
	return min(1, math.Log(value/low)/math.Log(high/low))
}

func words(score, weakest int) (string, string) {
	if score >= 80 {
		return "Good. This should feel quick.", ""
	}
	problem := [5]string{
		speed:         "Long tasks will feel slow.",
		firstAnswer:   "Every answer will start late.",
		contextWindow: "Long chats will not fit.",
		toolUse:       "It often gets tool use wrong.",
		memoryLeft:    "Little memory is left for anything else.",
	}[weakest]
	suggestion := "try a smaller model · or connect a faster machine"
	switch weakest {
	case contextWindow:
		suggestion = "raise the context size · or try a smaller model"
	case toolUse:
		suggestion = "try a larger model · or connect one from a provider"
	}
	switch {
	case score >= 50:
		return "Usable. " + problem, suggestion
	case score >= 25:
		return "Weak. " + problem, suggestion
	}
	return "Poor. " + problem, suggestion
}

// Bands are the telemetry's fixed bands: docs/TELEMETRY.md, first_run.score.
func (r Result) Bands() map[string]any {
	f := r.Facts
	prompt := "under_1k"
	switch {
	case f.PromptTokens >= 16<<10:
		prompt = "over_16k"
	case f.PromptTokens >= 4<<10:
		prompt = "4k_16k"
	case f.PromptTokens >= 1<<10:
		prompt = "1k_4k"
	}
	load := "warm"
	if f.Cold {
		load = "cold"
	}
	return map[string]any{
		"formula": r.Formula, "score": min(9, r.Score/10),
		"speed": band(f.TokensPerSecond, 2, 5, 10, 15, 20, 30, 50, 80),
		// quicker is better, so the borders are counted from the slow end
		"first_answer": band(-float64(f.FirstAnswerMS)/1000, -60, -30, -15, -8, -4, -2, -1, -.5),
		"context":      band(float64(f.ContextTokens)/1024, 4, 8, 16, 32, 64, 128, 256),
		"tools":        f.ToolCalls,
		"memory":       band(float64(f.MemoryLeftBytes)/gib, .5, 1, 2, 4, 8, 16, 32),
		"prompt":       prompt, "load": load,
	}
}

func band(value float64, borders ...float64) int {
	n := 0
	for _, border := range borders {
		if value >= border {
			n++
		}
	}
	return n
}
