package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/session"
	"harness/internal/tools"
)

func TestDefaultFolderIsNotTheNamingTopic745(t *testing.T) {
	topics := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil || len(body.Messages) != 2 {
			t.Error("invalid naming request")
			http.Error(w, "invalid naming request", http.StatusBadRequest)
			return
		}
		topics <- body.Messages[1].Content
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Weekly report"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cfg := config.Defaults(t.TempDir())
	connection := cfg.Connections[0]
	connection.BaseURL = server.URL
	runner := NewRunner(newCapturedBus().Bus, tools.New(), nil, func(string) (*config.Connection, bool) { return &connection, true }, func() config.Config { return cfg })
	runner.SetSessionRenamer(func(string, string, string) error { return nil })
	for _, test := range []struct {
		scratch bool
		topic   string
	}{{true, ""}, {false, "Folder:\nDefault\n\n"}} {
		item := &session.Session{ID: "title-fixture", Scratch: test.scratch, Workspace: filepath.Join(cfg.Workspace, "Default")}
		runner.nameAfterReply(t.Context(), item, "fixture", connection.ID, "Go", "The report is ready.")
		select {
		case got := <-topics:
			if want := test.topic + "Reply:\nThe report is ready."; got != want {
				t.Fatalf("naming topic %q, want %q", got, want)
			}
		default:
			t.Fatal("no naming request")
		}
	}
}

func TestSamplingAndThinkingCapMatchSettings32w(t *testing.T) {
	for _, model := range []string{"qwen3.8-fixture", "fixture"} {
		for _, thinking := range []bool{true, false} {
			for _, cap := range []int{0, 2048} {
				t.Run(fmt.Sprintf("%s/thinking=%t/cap=%d", model, thinking, cap), func(t *testing.T) {
					requests := make(chan map[string]any, 4)
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
						var body map[string]any
						if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
							t.Error(err)
							http.Error(w, "bad fixture body", 400)
							return
						}
						requests <- body
						if body["stream"] == true {
							streamReply(t, w, "Fixture answer.")
							return
						}
						fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Fixture answer."},"finish_reason":"stop"}]}`)
					}))
					defer server.Close()
					cfg := config.Defaults(t.TempDir())
					cfg.Context.Accounting = "estimated"
					cfg.Agents = []config.Agent{{Name: "Fixture", Thinking: thinking, B: "main"}}
					connection := cfg.Connections[0]
					connection.ID, connection.BaseURL, connection.Model = "main", server.URL, model
					connection.Context.NCtx = 32768
					connection.Capabilities.Streaming = true
					connection.Capabilities.OverflowBehavior = "error"
					connection.Reasoning.Control = "top_level"
					connection.Reasoning.Enabled, connection.Reasoning.MaxTokens = thinking, cap
					connection.Reasoning.Effort, connection.Reasoning.ValidEfforts = "high", []string{"low", "high"}
					connection.Sampling = config.DefaultSampling()
					connection.Capabilities.Findings = []string{"server reasoning budget: accepted; key: reasoning_budget_tokens"}
					lookup := func(string) (*config.Connection, bool) { return &connection, true }
					bus := newCapturedBus()
					runner := NewRunner(bus.Bus, tools.New(), &PromptRenderer{text: "Fixture system."}, lookup, func() config.Config { return cfg })
					runner.SetSessionRenamer(func(string, string, string) error { return nil })
					item := &session.Session{ID: "fixture", AgentID: "fixture", ConnectionID: "main", Workspace: t.TempDir(), Runnable: true}
					item.Append(events.Message{ID: "user", Role: "user", Category: "history", Content: "Fixture prompt."})
					if reason, detail, _ := runner.Run(t.Context(), item, "r1"); reason != "done" {
						t.Fatalf("run=%s %s", reason, detail)
					}
					user, reply := item.TitleExchange()
					runner.nameAfterReply(t.Context(), item, "r1", "main", user, reply)
					state := runState{r: runner, ctx: t.Context(), s: item, runID: "r1", connection: &connection, budget: events.Budget{NCtx: 2000, Ceiling: 2000, UsedEst: 1950}}
					item.Append(events.Message{ID: "extra", Role: "user", Category: "history", Content: "Fixture follow-up."})
					if result := state.compactBeforeRequest(); !result.Triggered {
						t.Fatal("summary did not run")
					}
					var promptBudget events.Budget
					for _, event := range bus.Recent(item.ID) {
						if budget, ok := event.Data.(events.Budget); ok && event.Type == events.BudgetEvent {
							promptBudget = budget
							break
						}
					}
					for _, operation := range []string{"run", "name", "summary"} {
						select {
						case body := <-requests:
							t.Logf("%s temperature=%v top_p=%v max_tokens=%v reasoning_budget=%v effort=%v", operation, body["temperature"], body["top_p"], body["max_tokens"], body["reasoning_budget_tokens"], body["reasoning_effort"])
							sampling := connection.Sampling.Nonthinking
							var reasoningCap any
							if operation == "run" && thinking {
								sampling = connection.Sampling.Thinking
								reasoningCap = float64(connection.Reasoning.TokenCap())
							}
							for field, want := range map[string]any{"temperature": *sampling.Temperature, "top_p": *sampling.TopP, "presence_penalty": *sampling.PresencePenalty, "reasoning_budget_tokens": reasoningCap} {
								if got := body[field]; got != want {
									t.Errorf("%s %s=%v want %v", operation, field, got, want)
								}
							}
							if operation == "run" && body["max_tokens"] != float64(requestTokenLimit(promptBudget, guardedPromptTokens(promptBudget))) {
								t.Errorf("run output limit does not match free context: %v", body["max_tokens"])
							}
						default:
							t.Errorf("%s sent no request", operation)
						}
					}
				})
			}
		}
	}
}

func TestThinkingCutoffSendsOneRequest32w(t *testing.T) {
	var requests int
	runner, item, closeServer := backstopFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		writeStreamChunk(t, w, map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": "Fixture thinking."}, "finish_reason": "length"}}})
	}, func(cfg *config.Config) {
		cfg.Connections[0].Reasoning = config.Reasoning{Enabled: true, Control: "top_level"}
		cfg.Agents = nil
	})
	defer closeServer()
	reason, detail, _ := runner.Run(t.Context(), item, "r1")
	if requests != 1 || reason != "length" || !strings.Contains(detail, "Thinking used the whole") {
		t.Fatalf("requests=%d reason=%q detail=%q", requests, reason, detail)
	}
}

func TestFreeContextReplyCeiling2yf(t *testing.T) {
	for _, saved := range []int{-1, 8192, 999999} {
		c := &config.Connection{Context: config.Context{NCtx: 64000, ReserveOutput: saved}}
		for _, tc := range []struct{ prompt, want int }{{2000, 62000}, {63000, 1000}} {
			got := requestTokenLimit(events.Budget{NCtx: 64000}, tc.prompt)
			body := llm.BuildRequest(c, llm.Request{MaxTokens: got}, false)
			if body["max_tokens"] != tc.want {
				t.Fatalf("saved=%d prompt=%d body=%v", saved, tc.prompt, body)
			}
		}
	}
}
func TestUnknownContextReplyCeiling2yf(t *testing.T) {
	c := &config.Connection{}
	got := requestTokenLimit(events.Budget{}, 2000)
	if got != 0 || llm.BuildRequest(c, llm.Request{MaxTokens: got}, false)["max_tokens"] != 10240 {
		t.Fatalf("unknown ceiling=%d", got)
	}
}

func TestReplyRoomStaysInside200KWindow2zx(t *testing.T) {
	const window, prompt = 200_000, 199_000
	c := &config.Connection{Context: config.Context{NCtx: window, ReserveOutput: 10_240}}
	budget := events.Budget{NCtx: window, UsedEst: prompt, UsedMeasured: 198_950, Mode: "estimated"}
	got := requestTokenLimit(budget, guardedPromptTokens(budget))
	cfg := config.Defaults(t.TempDir())
	budget.Ceiling = window - c.Context.OutputReserve()
	runner := NewRunner(events.NewBus(), tools.New(), &PromptRenderer{}, nil, func() config.Config { return cfg })
	state := runState{r: runner, ctx: t.Context(), connection: c, s: &session.Session{ID: "fixture"},
		budget: budget, request: llm.Request{MaxTokens: got}, recheckSummary: true}
	if outcome := state.fitWindow(); outcome != runGoOnOutcome {
		t.Fatalf("near-window request after the existing compaction check stopped: %+v", outcome)
	}
	body := llm.BuildRequest(c, state.request, false)
	if got != window-prompt || body["max_tokens"] != window-prompt {
		t.Fatalf("prompt=%d reply=%v window=%d", prompt, body["max_tokens"], window)
	}
}

// Item 2l9. Production chat s28, run r410: `reason: "length"`,
// `detail: "model output was truncated"`, 672,376 ms on one turn, and the
// operator was shown "The run stopped because of length." The stop must name the
// cap, its value and where it is set.
func TestATruncatedAnswerNamesTheCapAndWhereItIsSet2l9(t *testing.T) {
	connection := &config.Connection{ID: "server", Label: "Acmeholding", Context: config.Context{NCtx: 200000, ReserveOutput: 10240}}
	detail := truncationDetail(connection, llm.Response{Content: "a partial answer", FinishReason: "length"}, 4096)
	for _, want := range []string{"200000 tokens", "ran out of room", "kept above, marked truncated"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("the stop line does not say %q: %s", want, detail)
		}
	}
	if detail == "model output was truncated" {
		t.Fatal("the old bare line survived")
	}
}

// (d): thinking taking the whole allowance is a different sentence from the
// answer being cut short, because the operator fixes them differently.
func TestThinkingUsingTheBudgetSaysSo2l9(t *testing.T) {
	connection := &config.Connection{ID: "server", Label: "Acmeholding", Reasoning: config.Reasoning{Enabled: true}, Context: config.Context{NCtx: 200000, ReserveOutput: 10240}}
	detail := truncationDetail(connection, llm.Response{Reasoning: "a very long think", FinishReason: "length"}, 12500)
	if !strings.Contains(detail, "Thinking used the whole") {
		t.Fatalf("thinking exhausting the budget is not distinguished: %s", detail)
	}
	if !strings.Contains(detail, "12500") {
		t.Fatalf("the stop line does not name thinking's own share: %s", detail)
	}
}

// (c): a new connection on a large window does not get the fixed 10,240.
func TestTheProposedOutputReserveFollowsTheWindow2l9(t *testing.T) {
	if got := config.ReserveOutputFor(262144); got != config.MaxProposedReserveOutput {
		t.Fatalf("a 262,144-token window proposes %d, want %d", got, config.MaxProposedReserveOutput)
	}
	if got := config.ReserveOutputFor(200000); got != 25000 {
		t.Fatalf("a 200,000-token window proposes %d, want 25000", got)
	}
	// item 36s: one eighth at every size; the 10,240 floor is gone
	if got := config.ReserveOutputFor(4096); got != 512 {
		t.Fatalf("a small window proposes %d, want one eighth, 512", got)
	}
	if got := config.ReserveOutputFor(32768); got != 4096 {
		t.Fatalf("a 32,768-token window proposes %d, want 4096", got)
	}
	if got := config.ReserveOutputFor(0); got != config.DefaultReserveOutput {
		t.Fatalf("an unknown window proposes %d, want the old default", got)
	}
}

// Legacy reserve values no longer impose a validation rule.
func TestLegacyReserveDoesNotRestrictSave2yf(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	for _, n := range []int{-1, 50001, 999999} {
		cfg.Connections[0].Context.ReserveOutput = n
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

// (e2): the ceiling is a soft, per-answer value and defaults to no ceiling.
func TestTheAnswerCeilingIsOptionalAndNamedWhenItFires2l9(t *testing.T) {
	connection := &config.Connection{ID: "server", Label: "Acmeholding"}
	if answerCeiling(connection) != 0 {
		t.Fatal("an unset ceiling is not no ceiling")
	}
	connection.Context.AnswerCeilingSeconds = 600
	if answerCeiling(connection) != 600*time.Second {
		t.Fatalf("ceiling %v, want 10m", answerCeiling(connection))
	}
	detail := answerCeilingDetail(connection, 672*time.Second)
	for _, want := range []string{"600-second", "672", "answer_ceiling_seconds", "kept above"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("the ceiling stop line does not say %q: %s", want, detail)
		}
	}
}

func TestModelThinkingDecidesEachRequestForm3au(t *testing.T) {
	base := config.Connection{Reasoning: config.Reasoning{Control: "chat_template_kwargs", Effort: "high", ValidEfforts: []string{"high"}, MaxTokens: 400}, Capabilities: config.Capabilities{Findings: []string{"server reasoning budget: accepted; key: reasoning_budget_tokens"}}}
	for _, on := range []bool{false, true} {
		base.Reasoning.Enabled = on
		connection := connectionWithProfileThinking(base, config.Agent{Thinking: !on})
		body := llm.BuildRequest(&connection, llm.Request{Thinking: connection.Reasoning.Enabled, MaxTokens: 800}, false)
		kwargs := body["chat_template_kwargs"].(map[string]any)
		if kwargs["enable_thinking"] != on {
			t.Fatalf("template on=%v body=%v", on, body)
		}
		connection.Reasoning.Control = "top_level"
		body = llm.BuildRequest(&connection, llm.Request{Thinking: connection.Reasoning.Enabled, MaxTokens: 800}, false)
		if (body["reasoning_effort"] != nil) != on || (body["reasoning_budget_tokens"] != nil) != on {
			t.Fatalf("top-level on=%v body=%v", on, body)
		}
	}
	plain := base
	plain.Reasoning.Control = "none"
	if connectionWithProfileThinking(plain, config.Agent{Thinking: true}).Reasoning.Enabled {
		t.Fatal("a server that cannot think was sent thinking")
	}
}

func TestProfileEffortOverlaysOnlyWhenTheConnectionAcceptsIt2y1(t *testing.T) {
	base := config.Connection{Reasoning: config.Reasoning{Control: "top_level", Enabled: true, Effort: "medium", ValidEfforts: []string{"low", "medium", "high"}}}
	if got := connectionWithProfileThinking(base, config.Agent{Thinking: true, Effort: "low"}).Reasoning.Effort; got != "low" {
		t.Fatalf("accepted profile effort=%q, want low", got)
	}
	if got := connectionWithProfileThinking(base, config.Agent{Thinking: true, Effort: ""}).Reasoning.Effort; got != "medium" {
		t.Fatalf("model-default effort=%q, want connection medium", got)
	}
	unsupported := base
	unsupported.Reasoning.ValidEfforts = nil
	if got := connectionWithProfileThinking(unsupported, config.Agent{Thinking: true, Effort: "high"}).Reasoning.Effort; got != "medium" {
		t.Fatalf("unsupported profile effort=%q, want connection medium", got)
	}
	if !connectionWithProfileThinking(base, config.Agent{Thinking: false, Effort: "low"}).Reasoning.Enabled {
		t.Fatal("agent overrode the selected model thinking setting")
	}
}

func TestServerWallOffersOnlyMeasuredContext3b5(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"length"}],"usage":{"prompt_tokens":96000,"completion_tokens":2304,"total_tokens":98304}}`)
	}))
	defer server.Close()
	connection := &config.Connection{ID: "fixture", BaseURL: server.URL, Model: "fixture", Context: config.Context{NCtx: 126000}}
	response, err := llm.New(connection).Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: "user", Content: "answer"}}, MaxTokens: 10000})
	if err != nil {
		t.Fatal(err)
	}
	advice := lengthContextAdvice(connection, response, 10000)
	if advice["set_context"] != 126000 || advice["server_context"] != 98304 || advice["suggest_context"] != 90000 {
		t.Fatalf("advice=%v", advice)
	}
	if connection.Context.NCtx != 126000 || lengthContextAdvice(connection, response, 2304) != nil {
		t.Fatal("changed context or suggested for requested limit")
	}
}

func TestRepeatedThinkingOffersPenaltyOnlyOnSupportedServer3b7(t *testing.T) {
	response := llm.Response{Reasoning: strings.Repeat("Check the answer.\nRecheck the answer.\n", 12), FinishReason: "length", DurationMS: 600000, Usage: llm.Usage{CompletionTokens: 4096}}
	request := llm.Request{MaxTokens: 4096, Thinking: true}
	connection := &config.Connection{ID: "model", Capabilities: config.Capabilities{Server: "llama.cpp"}}
	if advice := repetitionAdvice(connection, response, request); advice["presence_penalty"] != 1.5 || advice["thinking_ms"] != int64(600000) {
		t.Fatalf("advice=%v", advice)
	}
	connection.Protocol = config.ProtocolAnthropicMessages
	if advice := repetitionAdvice(connection, response, request); advice["repeated_reasoning"] != true || advice["presence_penalty"] != nil {
		t.Fatalf("native advice=%v", advice)
	}
	response.Content = "answer"
	if repetitionAdvice(connection, response, request) != nil {
		t.Fatal("answered reply offered penalty")
	}
}
