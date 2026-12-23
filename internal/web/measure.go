package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/connections"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/probe"
	"harness/internal/score"
)

const measurementProvenance = "setup-wizard-ten-briefs-n1"
const initialCapacityPending = "first-reply-capacity-pending"

// the state carries the COUNT as numbers, not only inside a
// sentence. The screen shows the determinate bar while the harness runs,
// and a bar cannot be drawn from prose -- the briefs are a known ten per arm, so
// the honest mode here is determinate and the numbers have to travel.
type measureState struct {
	Running   bool                `json:"running"`
	Text      string              `json:"text"`
	Processed int                 `json:"processed,omitempty"`
	Total     int                 `json:"total,omitempty"`
	Error     string              `json:"error,omitempty"`
	Result    *config.Measurement `json:"result,omitempty"`
}

var measurementBriefs = []string{
	"Read README.md and report its first heading.",
	"List the files in the current folder.",
	"Search Go files for the text TODO.",
	"Read lines 1 through 5 of go.mod.",
	"List the files below internal.",
	"Search Markdown files for the word security.",
	"Read INTERFACES.md and report its first heading.",
	"List the files below scripts.",
	"Search JavaScript files for setup-step.",
	"Read SECURITY.md and report its first heading.",
}

var measurementTool = map[string]any{
	"type": "function",
	"function": map[string]any{
		"name":        "inspect_workspace",
		"description": "Inspect the workspace to answer the brief.",
		"parameters": map[string]any{
			"type":       "object",
			"properties": map[string]any{"request": map[string]any{"type": "string"}},
			"required":   []string{"request"},
		},
	},
}

func (s *Server) measureConnection(w http.ResponseWriter, r *http.Request) {
	connectionID := strings.TrimSpace(r.URL.Query().Get("connection_id"))
	switch r.Method {
	case http.MethodGet:
		state, ok := s.pageMeasurements.measurement(connectionID)
		if !ok {
			state = measureState{Text: "unmeasured"}
		}
		writeJSON(w, http.StatusOK, state)
	case http.MethodPost:
		var body struct {
			ConnectionID string `json:"connection_id"`
		}
		if !decode(w, r, &body) {
			return
		}
		connectionID = strings.TrimSpace(body.ConnectionID)
		connection, ok := s.Connection(connectionID)
		if !ok {
			writeError(w, http.StatusNotFound, "connection not found", "connection_id")
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		state, started := s.pageMeasurements.start(connectionID, cancel, len(measurementBriefs))
		if !started {
			cancel()
			writeError(w, http.StatusConflict, "this connection is already being measured", "connection_id")
			return
		}
		go s.runEvaluation(ctx, connectionID, *connection)
		writeJSON(w, http.StatusAccepted, state)
	case http.MethodDelete:
		if connectionID == "" {
			writeError(w, http.StatusBadRequest, "connection_id is required", "connection_id")
			return
		}
		state, stopped := s.pageMeasurements.stop(connectionID)
		if !stopped {
			writeError(w, http.StatusConflict, "this connection is not being measured", "connection_id")
			return
		}
		writeJSON(w, http.StatusAccepted, state)
	default:
		method(w)
	}
}

func (s *Server) runEvaluation(ctx context.Context, connectionID string, connection config.Connection) {
	cold := config.LocalServerAddress(connection.BaseURL) && !modelLoaded(ctx, connection) // before the checks load it
	caps, findings, err := probe.Eval(ctx, &connection)
	if err != nil {
		s.pageMeasurements.clearCancel(connectionID)
		s.setMeasurement(connectionID, measureState{Error: err.Error(), Text: "Eval failed during capability checks"})
		return
	}
	caps.Findings = findings
	if ceiling, by := connections.UsableContextCeiling(caps); ceiling > 0 {
		findings = append(findings, fmt.Sprintf("usable ceiling: %d tokens set by %s", ceiling, by))
		if connection.Context.NCtx > ceiling {
			findings = append(findings, fmt.Sprintf("saved context %d is %d above measured ceiling; saved value is kept", connection.Context.NCtx, connection.Context.NCtx-ceiling))
		}
	}
	caps.Findings = findings
	s.mu.Lock()
	for i := range s.cfg.Connections {
		if s.cfg.Connections[i].ID == connectionID {
			s.cfg.Connections[i].Capabilities = caps
			_ = s.saveMachineConfig(*s.cfg)
			connection.Capabilities = caps
			break
		}
	}
	s.mu.Unlock()
	s.runMeasurement(ctx, connectionID, connection, cold)
}

func (s *Server) runMeasurement(ctx context.Context, connectionID string, connection config.Connection, cold ...bool) {
	started := time.Now()
	defer func() {
		s.pageMeasurements.clearCancel(connectionID)
	}()

	var detail []string
	for _, finding := range connection.Capabilities.Findings {
		detail = append(detail, "check: "+finding)
	}
	measured, runErr := s.measureArm(ctx, connectionID, connection, &detail)
	// item 3cx: a model on this PC is timed too, once the ten calls have loaded it
	local := config.LocalServerAddress(connection.BaseURL)
	var facts score.Facts
	var timeErr error
	if local && ctx.Err() == nil && measured.BriefsRun == len(measurementBriefs) {
		s.setMeasurement(connectionID, measureState{Running: true, Text: "speed", Processed: len(measurementBriefs), Total: len(measurementBriefs)})
		facts, timeErr = quickTest(ctx, connection)
		facts.Cold = len(cold) > 0 && cold[0]
		measured.Stopped = measured.Stopped || ctx.Err() == context.Canceled
		if timeErr != nil {
			detail = append(detail, "speed: "+timeErr.Error())
		}
	}
	runsAtOnce, steps := 0, []probe.ConcurrencyStep(nil)
	if ctx.Err() == nil && measured.BriefsRun > 0 && measured.Passed+measured.ToolErrors+measured.EmptyReplies > 0 {
		s.setMeasurement(connectionID, measureState{Running: true, Text: "runs at once", Processed: len(measurementBriefs), Total: len(measurementBriefs)})
		runsAtOnce, steps = probe.MeasureConcurrency(ctx, concurrencySend(connection))
		for _, step := range steps {
			detail = append(detail, fmt.Sprintf("runs at once: level %d answered %d tokens %d in %d ms, %.1f tokens/s %s", step.Level, step.Answered, step.Tokens, step.Elapsed.Milliseconds(), step.TokensPerSecond, step.Failure))
		}
		detail = append(detail, fmt.Sprintf("runs at once: measured %d", runsAtOnce))
	}
	window := 0
	if ctx.Err() == nil {
		window = connections.ServerContextWindow(ctx, &connection)
		detail = append(detail, fmt.Sprintf("context window reported by the server: %d", window))
	}
	result := &config.Measurement{
		Passed: measured.Passed, Total: len(measurementBriefs), BriefsRun: measured.BriefsRun,
		ToolErrors: measured.ToolErrors, ToolErrorRate: measurementErrorRate(measured.ToolErrors, measured.BriefsRun), Trials: 1,
		Provenance: measurementProvenance, MeasuredAt: time.Now().UTC().Format(time.RFC3339),
		DurationMS:   time.Since(started).Milliseconds(),
		CompletionMS: measured.CompletionMS,
		Capped:       measured.Capped, Stopped: measured.Stopped,
		NCtx: connection.Context.NCtx, WindowTokens: connection.Context.NCtx - connection.Context.OutputReserve(),
		Grade: evaluationGrade(measured.Passed, len(measurementBriefs), measured.BriefsRun), RunsAtOnce: runsAtOnce, ContextWindow: window,
	}
	if local && timeErr == nil && measured.BriefsRun == len(measurementBriefs) && !measured.Stopped && !measured.Capped {
		result.Score, result.Scored = s.scoreConnection(ctx, connection, facts, measured.Passed, window)
	} else if local && runErr == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		runErr = errors.New("This model is too slow here: the test did not finish in five minutes.")
	} else if local && timeErr != nil {
		result.NoScore = timeErr.Error()
	}
	if result.Score != nil && !result.Scored {
		result.NoScore = "the memory left could not be measured"
	}
	detail = append(detail, fmt.Sprintf("tool-call test: %d of %d passed, %d tool errors, %d empty replies; grade %s", measured.Passed, len(measurementBriefs), measured.ToolErrors, measured.EmptyReplies, result.Grade))
	s.writeEvaluationLog(connectionID, detail)

	if err := s.storeMeasurement(connectionID, result); err != nil {
		runErr = err
	}
	state := measureState{Text: "grade " + result.Grade, Result: result}
	if runErr != nil {
		state.Error = runErr.Error()
	}
	s.setMeasurement(connectionID, state)
}

func (s *Server) measureArm(ctx context.Context, connectionID string, connection config.Connection, detail *[]string) (config.MeasurementArm, error) {
	armConnection := connection
	armConnection.Reasoning.Enabled = false
	client := llm.New(&armConnection)
	arm := config.MeasurementArm{Total: len(measurementBriefs)}
	var runErr error
	var completions []int64
	for index, brief := range measurementBriefs {
		if ctx.Err() != nil {
			break
		}
		s.setMeasurement(connectionID, measureState{
			Running:   true,
			Text:      fmt.Sprintf("brief %d of %d", index+1, len(measurementBriefs)),
			Processed: index + 1,
			Total:     len(measurementBriefs),
		})
		arm.BriefsRun++
		at := time.Now()
		response, err := client.Chat(ctx, llm.Request{
			Messages: []llm.Message{
				{Role: "system", Content: "Call inspect_workspace exactly once. Put the brief in its request argument. Do not answer in prose."},
				{Role: "user", Content: brief},
			},
			Tools: []any{measurementTool}, ToolChoice: "required", MaxTokens: 256,
		})
		completions = append(completions, time.Since(at).Milliseconds())
		*detail = append(*detail, briefDetail(index, response, err))
		if err != nil {
			if ctx.Err() != nil {
				arm.Capped = ctx.Err() == context.DeadlineExceeded
				arm.Stopped = ctx.Err() == context.Canceled
				break
			}
			runErr = err
			arm.ToolErrors++
			continue
		}
		switch {
		case validMeasurementCall(response.ToolCalls, brief):
			arm.Passed++
		case len(response.ToolCalls) == 0 && strings.TrimSpace(response.Content) == "":
			// (b)'s empty-reply rate: a turn that finished with neither a call nor
			// prose. saw one of these on a live model, and it is the
			// clause the decision rule vetoes on.
			arm.EmptyReplies++
		default:
			arm.ToolErrors++
		}
		arm.ReasoningP95 = maxInt(arm.ReasoningP95, len(response.Reasoning))
	}
	arm.Ran = arm.BriefsRun > 0 && !arm.Stopped
	arm.CompletionMS = percentile95(completions)
	return arm, runErr
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// percentile95 is the 95th percentile of what was observed, which is what (c)
// derives the reasoning cap from. An empty sample is zero, and zero means the
// cap is left alone rather than invented.
func percentile95(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := (len(sorted) * 95) / 100
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func measurementErrorRate(toolErrors, briefsRun int) float64 {
	if briefsRun == 0 {
		return 0
	}
	return float64(toolErrors) / float64(briefsRun)
}

// validMeasurementCall checks the call's shape: one call of the offered tool with its required
// argument as text. Item 356 check 2: the brief's exact words were also required, which failed a
// working model that put the brief in its own words.
func validMeasurementCall(calls []llm.ToolCall, _ string) bool {
	if len(calls) != 1 || calls[0].Function.Name != "inspect_workspace" {
		return false
	}
	var args struct {
		Request string `json:"request"`
	}
	return json.Unmarshal([]byte(calls[0].Function.Arguments), &args) == nil && strings.TrimSpace(args.Request) != ""
}

// evaluationGrade is the one grade Evaluate shows (docs/RULES.md, item 356): the share of the ten
// tool-call briefs answered with a well-formed call. A: all ten; B: eight or nine; C: five to
// seven; F: fewer, or the test could not run.
func evaluationGrade(passed, total, briefsRun int) string {
	switch {
	case briefsRun == 0 || total == 0:
		return "F"
	case passed >= total:
		return "A"
	case passed*10 >= total*8:
		return "B"
	case passed*10 >= total*5:
		return "C"
	}
	return "F"
}

const evaluationDetailLimit = 400

func briefDetail(index int, response llm.Response, err error) string {
	cut := func(text string) string {
		text = strings.Join(strings.Fields(text), " ")
		if len(text) > evaluationDetailLimit {
			return text[:evaluationDetailLimit] + "…"
		}
		return text
	}
	if err != nil {
		return fmt.Sprintf("brief %d: error: %s", index+1, cut(err.Error()))
	}
	line := fmt.Sprintf("brief %d: finish %q, %d calls", index+1, response.FinishReason, len(response.ToolCalls))
	for _, call := range response.ToolCalls {
		line += fmt.Sprintf("; call %s(%s)", cut(call.Function.Name), cut(call.Function.Arguments))
	}
	if text := strings.TrimSpace(response.Content); text != "" {
		line += "; text: " + cut(text)
	}
	if response.Reasoning != "" {
		line += fmt.Sprintf("; reasoning %d characters", len(response.Reasoning))
	}
	return line
}

// concurrencySend is one short request with reasoning off, counting the tokens that came back.
func concurrencySend(connection config.Connection) probe.ConcurrencySend {
	connection.Reasoning.Enabled = false
	client := llm.New(&connection)
	return func(ctx context.Context) (int, error) {
		response, err := client.Chat(ctx, llm.Request{Messages: []llm.Message{{Role: "user", Content: "Count from one to twenty in words."}}, MaxTokens: 64})
		if err != nil {
			return 0, err
		}
		if response.Usage.CompletionTokens > 0 {
			return response.Usage.CompletionTokens, nil
		}
		return max(1, len(strings.Fields(response.Content))), nil
	}
}

func capacityServer(connection config.Connection) [32]byte {
	key := connection.Credential
	if key != "" {
		key = "credential:" + key
	} else {
		key = "inline:" + connection.APIKey
	}
	return sha256.Sum256([]byte(strings.TrimRight(strings.TrimSpace(connection.BaseURL), "/") + "\x00" + key))
}

func markNewServerCapacity(previous, next []config.Connection) {
	known := make(map[[32]byte]bool, len(previous))
	for _, connection := range previous {
		known[capacityServer(connection)] = true
	}
	for i := range next {
		connection := &next[i]
		if connection.MaxConcurrent == 0 && connection.Measurement == nil && !known[capacityServer(*connection)] {
			connection.Measurement = &config.Measurement{Provenance: initialCapacityPending}
		}
	}
}

// rules: Initial server capacity
func (s *Server) measureInitialCapacity(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	connection, found := s.cfg.Connection(id)
	if !found || connection.Measurement == nil || connection.Measurement.Provenance != initialCapacityPending || s.autoCapacityContext.Err() != nil {
		return
	}
	key := capacityServer(*connection)
	if s.autoCapacityActive[key] || !s.canMeasureInitialCapacity(key) {
		return
	}
	s.autoCapacityActive[key] = true
	s.autoCapacityWorkers.Add(1)
	go s.runInitialCapacity(*connection, key)
}

// Called with s.mu held. An explicit setting or evaluation takes precedence.
func (s *Server) canMeasureInitialCapacity(key [32]byte) bool {
	for _, connection := range s.cfg.Connections {
		if capacityServer(connection) != key {
			continue
		}
		state, _ := s.pageMeasurements.measurement(connection.ID)
		if connection.MaxConcurrent > 0 || connection.Measurement != nil && connection.Measurement.Provenance != initialCapacityPending || state.Running {
			return false
		}
	}
	return true
}

func (s *Server) runInitialCapacity(connection config.Connection, key [32]byte) {
	defer s.autoCapacityWorkers.Done()
	start := time.Now()
	ctx, cancel := context.WithTimeout(s.autoCapacityContext, 12*time.Second)
	defer cancel()
	value, steps := probe.MeasureInitialConcurrency(ctx, concurrencySend(connection))
	outcome := "measured"
	if len(steps) == 0 || steps[0].Failure != "" {
		value, outcome = 0, "baseline_failed"
	}
	s.mu.Lock()
	delete(s.autoCapacityActive, key)
	saved := false
	if s.autoCapacityContext.Err() == nil && s.canMeasureInitialCapacity(key) {
		next := *s.cfg
		next.Connections = slices.Clone(next.Connections)
		for i := range next.Connections {
			if capacityServer(next.Connections[i]) == key {
				next.Connections[i].Measurement = &config.Measurement{Provenance: "first-reply-capacity", MeasuredAt: start.UTC().Format(time.RFC3339), RunsAtOnce: value, DurationMS: time.Since(start).Milliseconds()}
				saved = true
			}
		}
		if saved {
			if err := s.saveMachineConfig(next); err != nil {
				saved, outcome = false, "save_failed"
			} else {
				*s.cfg = next
			}
		}
	}
	s.mu.Unlock()
	if saved {
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
	}
	log.Printf("automatic model capacity: result=%s value=%d steps=%d duration_ms=%d", outcome, value, len(steps), time.Since(start).Milliseconds())
}

// writeEvaluationLog keeps the last evaluation's detail for a connection in AgentB's data; the
// screen shows none of it. One file per connection, replaced each time, a bounded number of lines.
func (s *Server) writeEvaluationLog(connectionID string, lines []string) {
	if s.roots.Data == "" {
		return
	}
	if len(lines) > 200 {
		lines = lines[:200]
	}
	path := evaluationLogPath(s.roots.Data, connectionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	body := "evaluated " + time.Now().UTC().Format(time.RFC3339) + "\n" + strings.Join(lines, "\n") + "\n"
	_ = os.WriteFile(path, []byte(body), 0o600)
}

func evaluationLogPath(dataRoot, connectionID string) string {
	sum := sha256.Sum256([]byte(connectionID))
	return filepath.Join(dataRoot, "logs", "evaluations", hex.EncodeToString(sum[:4])+".log")
}

func (s *Server) setMeasurement(connectionID string, state measureState) {
	s.pageMeasurements.set(connectionID, state)
}

func (s *Server) storeMeasurement(connectionID string, result *config.Measurement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.cfg.Connections {
		if s.cfg.Connections[index].ID != connectionID {
			continue
		}
		s.cfg.Connections[index].Measurement = result
		if err := s.saveMachineConfig(*s.cfg); err != nil {
			return err
		}
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.cfg.Masked()}))
		return nil
	}
	return fmt.Errorf("connection %q disappeared during measurement", connectionID)
}
