package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/modelinstall"
	"harness/internal/probe"
	"harness/internal/score"
	"harness/internal/updater"
)

// item 3cx: the first run. The page draws it; this is what it asks the PC.

type firstRunStep struct {
	Step    string `json:"step"`
	Outcome string `json:"outcome"`
	MS      int64  `json:"ms"`
	Way     string `json:"way"`
	Failure string `json:"failure_class"`
	Found   *int   `json:"found"`
	Fixed   *bool  `json:"address_fixed"`
	Key     *bool  `json:"key_needed"`
}

const (
	firstRunSteps    = "opened way_chosen detect address key models_listed model_chosen download test score_shown connected"
	firstRunWays     = "this_pc_detect this_pc_enter this_pc_install remote"
	firstRunFailures = "unreachable tls auth http_4xx http_5xx timeout refused_params model_missing no_model network disk_full access low_memory other"
)

func oneOf(value, words string) bool {
	return value != "" && slices.Contains(strings.Fields(words), value)
}

// event is the step as docs/TELEMETRY.md lists it, or nil when it is not one.
func (b firstRunStep) event() map[string]any {
	if !oneOf(b.Step, firstRunSteps+" first_chat") || !oneOf(b.Outcome, "done failed left") || b.MS < 0 || b.MS > 86400000 {
		return nil
	}
	out := map[string]any{"step": b.Step, "outcome": b.Outcome, "ms": b.MS}
	if b.Step != "opened" && !(b.Step == "way_chosen" && b.Outcome == "left") {
		if !oneOf(b.Way, firstRunWays) {
			return nil
		}
		out["way"] = b.Way
	}
	if b.Outcome == "failed" {
		out["failure_class"] = "other"
		if oneOf(b.Failure, firstRunFailures) {
			out["failure_class"] = b.Failure
		}
	}
	if b.Step == "detect" && b.Found != nil {
		out["found"] = max(0, min(*b.Found, 50))
	}
	if b.Step == "address" && b.Fixed != nil {
		out["address_fixed"] = *b.Fixed
	}
	if b.Step == "models_listed" && b.Key != nil {
		out["key_needed"] = *b.Key
	}
	return out
}

// firstRunChat remembers a finished first run until its first message is sent.
type firstRunChat struct {
	way string
	at  time.Time
}

func (s *Server) firstRunStep(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body firstRunStep
	if !decode(w, r, &body) {
		return
	}
	data := body.event()
	if data == nil || body.Step == "first_chat" {
		writeError(w, http.StatusBadRequest, "invalid first-run step", "step")
		return
	}
	if body.Step == "connected" && body.Outcome == "done" {
		s.firstRunChat.Store(&firstRunChat{way: body.Way, at: time.Now()})
	}
	s.queueRunTelemetry(events.FirstRunStep, data)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) noteFirstRunChat() {
	if waiting := s.firstRunChat.Swap(nil); waiting != nil {
		step := firstRunStep{Step: "first_chat", Outcome: "done", Way: waiting.way, MS: min(time.Since(waiting.at).Milliseconds(), 86400000)}
		s.queueRunTelemetry(events.FirstRunStep, step.event())
	}
}

var (
	oneSlash  = regexp.MustCompile(`(?i)^(https?):/*`)
	knownTail = regexp.MustCompile(`(?i)/(chat/completions|completions|models|responses|messages|embeddings)/*$`)
)

// tidyAddress undoes the usual slips: http:/host, a pasted request path, spaces.
func tidyAddress(typed string) string {
	value := strings.Join(strings.Fields(typed), "")
	value = oneSlash.ReplaceAllString(value, "$1://")
	return strings.TrimRight(knownTail.ReplaceAllString(value, ""), "/")
}

type foundAddress struct {
	BaseURL  string   `json:"base_url,omitempty"`
	Models   []string `json:"models"`
	Fixed    bool     `json:"fixed"`
	NeedsKey bool     `json:"needs_key"`
	Failure  string   `json:"failure_class,omitempty"`
	Tried    []string `json:"tried,omitempty"`
}

// findAddress tries what was typed and its variants, and lists the models of
// the first that has any. Nothing is saved.
func (s *Server) findAddress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Address string `json:"address"`
		APIKey  string `json:"api_key"`
	}
	if !decode(w, r, &body) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, findModelServer(ctx, body.Address, body.APIKey))
}

func findModelServer(ctx context.Context, typed, key string) foundAddress {
	address := tidyAddress(typed)
	tested := config.Connection{ID: "first-run", BaseURL: address, APIKey: key, RequestTimeoutS: 30, Protocol: config.ProtocolForAddress(address)}
	found, err := probe.DiscoverEndpoint(ctx, &tested)
	out := foundAddress{BaseURL: found.BaseURL, Models: found.Models, NeedsKey: found.NeedsKey}
	// no port was typed: the first usual port that lists models is taken, and
	// the page shows the whole address it came to
	for _, port := range found.Ports {
		if port.Models > 0 && out.BaseURL == "" {
			tested.BaseURL = port.Address
			if models, listErr := llm.New(&tested).Models(ctx); listErr == nil {
				out.BaseURL, out.Models = port.Address, models
			}
		}
	}
	for _, attempt := range found.Attempts {
		out.NeedsKey = out.NeedsKey || out.BaseURL == "" && (attempt.Status == http.StatusUnauthorized || attempt.Status == http.StatusForbidden)
		if out.NeedsKey && out.BaseURL == "" {
			out.BaseURL = attempt.BaseURL
		}
		out.Tried = append(out.Tried, attempt.BaseURL)
	}
	out.Fixed = out.BaseURL != "" && out.BaseURL != strings.TrimSpace(typed)
	switch {
	case out.NeedsKey:
		out.Failure, out.Models = "auth", nil
	case len(out.Models) > 0:
	case out.BaseURL != "":
		out.Failure = "no_model"
	default:
		out.Failure = "unreachable"
		for _, attempt := range found.Attempts {
			if attempt.Answered && attempt.Status >= 500 {
				out.Failure = "http_5xx"
			} else if attempt.Answered && attempt.Status >= 400 {
				out.Failure = "http_4xx"
			}
		}
		if err != nil && out.Failure == "unreachable" {
			if class, _ := updater.SetupFailure(err.Error()); class == "tls" || class == "timeout" {
				out.Failure = class
			}
		}
	}
	return out
}

// quickTest measures speed and the first answer on one streamed reply. It runs
// after the ten tool calls, so loading time is in neither reading.
func quickTest(ctx context.Context, connection config.Connection) (score.Facts, error) {
	connection.Reasoning.Enabled = false
	facts := score.Facts{MemoryLeftBytes: -1}
	client := llm.New(&connection)
	var text strings.Builder
	fmt.Fprintf(&text, "Notes taken at %d.\n", time.Now().UnixNano()) // so no cache holds it
	for i := 1; i <= 75; i++ {
		fmt.Fprintf(&text, "%d. The gauge in room %d read %d degrees at %d past the hour.\n", i, i*7%31, 40+i*13%37, i*11%60)
	}
	text.WriteString("Write a short report of these readings in plain sentences.")
	started, first, last, pieces := time.Now(), time.Time{}, time.Time{}, 0
	answer, err := client.ChatStream(ctx, llm.Request{Messages: []llm.Message{{Role: "user", Content: text.String()}}, MaxTokens: 128}, func(delta llm.Delta) {
		if delta.Text == "" {
			return
		}
		last = time.Now()
		if pieces++; first.IsZero() {
			first = last
		}
	})
	if err != nil {
		return facts, err
	}
	tokens := max(answer.Usage.CompletionTokens, pieces)
	if first.IsZero() || tokens < 2 || !last.After(first) {
		return facts, fmt.Errorf("the model did not stream an answer that could be timed")
	}
	facts.FirstAnswerMS = max(1, first.Sub(started).Milliseconds())
	facts.TokensPerSecond = float64(tokens-1) / last.Sub(first).Seconds()
	facts.PromptTokens = answer.Usage.PromptTokens
	if facts.PromptTokens == 0 {
		facts.PromptTokens = text.Len() / 4
	}
	return facts, nil
}

// modelLoaded asks Ollama, the one server here that loads on demand and says so.
func modelLoaded(ctx context.Context, connection config.Connection) bool {
	base := strings.TrimSuffix(strings.TrimRight(connection.BaseURL, "/"), "/v1")
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/ps", nil)
	if err != nil {
		return true
	}
	response, err := (&http.Client{Transport: &http.Transport{}}).Do(request)
	if err != nil {
		return true
	}
	defer response.Body.Close()
	var loaded struct{ Models []struct{ Name string } }
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&loaded) != nil {
		return true
	}
	return slices.ContainsFunc(loaded.Models, func(m struct{ Name string }) bool {
		return strings.TrimSuffix(m.Name, ":latest") == strings.TrimSuffix(connection.Model, ":latest")
	})
}

// scoreConnection finishes the facts and stores no guess: without all five
// there is a result with no score.
func (s *Server) scoreConnection(ctx context.Context, connection config.Connection, facts score.Facts, tools, window int) (*score.Result, bool) {
	facts.ToolCalls, facts.ContextTokens = tools, window
	if window <= 0 {
		facts.ContextTokens = connection.Context.NCtx
	}
	if address, err := url.Parse(connection.BaseURL); err == nil {
		port, _ := strconv.Atoi(address.Port())
		if left, err := s.memoryLeft(ctx, port); err == nil {
			facts.MemoryLeftBytes = left
		}
	}
	result := score.Of(facts)
	if !facts.Known() {
		result.Score, result.Line, result.Suggestion = 0, "", ""
		return &result, false
	}
	s.queueRunTelemetry(events.FirstRunScore, result.Bands())
	return &result, true
}

// startModelFile runs a model file that is already on this PC. The file stays
// where it is and is never removed with the model.
func (s *Server) startModelFile(ctx context.Context, path, backend string) error {
	path = strings.Trim(strings.TrimSpace(path), `"`)
	available, ram, gpu, err := s.modelInstallResources(ctx, backend)
	request := modelinstall.Request{ModelPath: path, Backend: backend, AvailableBytes: available, RAMBytes: ram, GPUBytes: gpu}
	if err != nil {
		return s.modelInstaller.RejectMemory(request, err)
	}
	return s.modelInstaller.Start(context.Background(), request)
}
