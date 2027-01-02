package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/connections"
	"harness/internal/llm"
)

// Item 2l1 (b). The operator could not save because his connection carried the
// literal model "model", seeded by config.Defaults, and emptiness was the only
// check — so the placeholder reached save and was refused elsewhere, in words he
// could not act on.
func TestNoConnectionIsSeededWithAModelNamedModel2l1(t *testing.T) {
	seeded := config.Defaults(".")
	for _, connection := range seeded.Connections {
		if strings.TrimSpace(connection.Model) == "model" {
			t.Fatalf("connection %q is still seeded with the placeholder model", connection.ID)
		}
		if strings.TrimSpace(connection.Model) != "" {
			t.Fatalf("connection %q is seeded with a model at all: %q", connection.ID, connection.Model)
		}
		if reason := config.ConnectionSetupReason(&connection); !strings.Contains(reason, "model is empty") {
			t.Fatalf("the reason for a connection with no model is %q", reason)
		}
	}
}

func TestUsableContextCeilingUsesTheSmallerMeasuredLimit2sv(t *testing.T) {
	ceiling, source := connections.UsableContextCeiling(config.Capabilities{NCtx: 200000, ObservedByteLimit: 400000, Findings: []string{"usable ceiling: 100000 tokens set by Eval size limit"}})
	if ceiling != 100000 || source != "local model score" {
		t.Fatalf("ceiling=%d source=%q", ceiling, source)
	}
	ceiling, source = connections.UsableContextCeiling(config.Capabilities{NCtx: 200000, Findings: []string{"usable ceiling: 100000 tokens set by Eval size limit"}})
	if ceiling != 100000 || source != "local model score" {
		t.Fatalf("saved finding written while it was named Eval still parses: %d %q", ceiling, source)
	}
	ceiling, source = connections.UsableContextCeiling(config.Capabilities{NCtx: 200000})
	if ceiling != 200000 || source != "published window" {
		t.Fatalf("ceiling=%d source=%q", ceiling, source)
	}
}

func TestLegacyLearnedLimitsLeaveOnSaveButEvalEvidenceStays2sx(t *testing.T) {
	legacy := config.Capabilities{ObservedMessageLimit: 60, ObservedByteLimit: 400000, Findings: []string{"tools: yes", "size limit: 400000 bytes observed 2026-10-01"}}
	clearLegacyLearnedLimits(&legacy)
	if legacy.ObservedMessageLimit != 0 || legacy.ObservedByteLimit != 0 || len(legacy.Findings) != 1 || legacy.Findings[0] != "tools: yes" {
		t.Fatalf("legacy cleanup=%+v", legacy)
	}
	eval := config.Capabilities{ObservedByteLimit: 400000, Findings: []string{"size limit: 400000 bytes observed 2026-10-01", "usable ceiling: 100000 tokens set by Eval size limit"}}
	clearLegacyLearnedLimits(&eval)
	if eval.ObservedByteLimit != 400000 || len(eval.Findings) != 2 {
		t.Fatalf("Eval evidence was removed with the legacy runtime field: %+v", eval)
	}
}

// (a7). The operator's `server` connection hand-set n_ctx to 200000 while its
// probed n_ctx was 0, because vLLM answers 404 to the props route. vLLM publishes
// the real window on /v1/models as max_model_len — 262144 in his case — and the
// catalog reads it.
func TestThePublishedContextLengthIsRead2l1(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.8-flash-next","owned_by":"vllm","max_model_len":262144}]}`))
	}))
	defer server.Close()
	connection := &config.Connection{ID: "server", BaseURL: server.URL, Model: "qwen3.8-flash-next", RequestTimeoutS: 10}
	entries, err := llm.New(connection).ModelCatalog(context.Background())
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	if len(entries) != 1 || entries[0].ContextLength != 262144 {
		t.Fatalf("the published window was not read: %+v", entries)
	}
	proposed := connections.ProposedValues(context.Background(), connection, []string{"qwen3.8-flash-next"})
	if proposed["context_source"] != "published" {
		t.Fatalf("the window was not reported as published: %v", proposed)
	}
	if proposed["n_ctx"] != 262144 {
		t.Fatalf("proposed n_ctx %v, want 262144", proposed["n_ctx"])
	}
	if proposed["reserve_output"] != nil {
		t.Fatalf("obsolete reserve proposed: %v", proposed["reserve_output"])
	}
}

// (a7) again: where nothing publishes a window the field says the value is
// unverified rather than presenting a guess as a measurement.
func TestAnUnpublishedWindowIsReportedUnverified2l1(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"m"}]}`))
	}))
	defer server.Close()
	proposed := connections.ProposedValues(context.Background(), &config.Connection{ID: "c", BaseURL: server.URL, Model: "m", RequestTimeoutS: 5}, []string{"m"})
	if proposed["context_source"] != "unverified" {
		t.Fatalf("an unpublished window was not reported unverified: %v", proposed)
	}
	if _, present := proposed["n_ctx"]; present {
		t.Fatalf("a window was proposed anyway: %v", proposed)
	}
}

// (a3). A server offering exactly one model has it selected; several are left to
// the picker, which keeps the previous choice.
func TestOneModelIsSelectedAndSeveralAreNot2l1(t *testing.T) {
	if got := connections.OnlyModel([]string{"only-one"}); got != "only-one" {
		t.Fatalf("a single model was not selected: %q", got)
	}
	if got := connections.OnlyModel([]string{"a", "b"}); got != "" {
		t.Fatalf("a choice was made for a multi-model server: %q", got)
	}
	if got := connections.OnlyModel(nil); got != "" {
		t.Fatalf("a model was invented for a server that listed none: %q", got)
	}
}

// (d) and the acme case, reproduced from W0's live finding: Ollama on the
// operator's tailnet answers /v1/models with HTTP 200 and
// `{"object":"list","data":null}`, because no model is pulled there. The refusal
// must say that, not accuse his model of not being served.
func TestAServerThatListsNoModelsSaysSo2l1(t *testing.T) {
	message := connections.ModelRefusal("", "http://acme:11434", nil)
	for _, want := range []string{"model is empty", "listed no models at all", "Pull or load a model"} {
		if !strings.Contains(message, want) {
			t.Fatalf("the empty-list refusal does not say %q: %s", want, message)
		}
	}
	named := connections.ModelRefusal("model", "http://acme:11434", nil)
	if !strings.Contains(named, "listed no models at all") {
		t.Fatalf("a named model against an empty list still blames the model: %s", named)
	}
	chosen := connections.ModelRefusal("", "http://server", []string{"a", "b", "c"})
	for _, want := range []string{"model is empty", "3 models"} {
		if !strings.Contains(chosen, want) {
			t.Fatalf("the choose-one refusal does not say %q: %s", want, chosen)
		}
	}
}
func TestDiscoverySavesOnlyPublishedSampling398(t *testing.T) {
	for _, mode := range []string{"llama", "ollama", "silent"} {
		t.Run(mode, func(t *testing.T) {
			server, _ := reasoningServer36j(t)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					fmt.Fprintf(w, `{"data":[{"id":"fixture","owned_by":%q}]}`, mode)
				case "/props":
					if mode == "llama" {
						fmt.Fprint(w, `{"default_generation_settings":{"params":{"temperature":0.7,"top_p":0.9}}}`)
					} else {
						http.NotFound(w, r)
					}
				case "/api/show":
					fmt.Fprint(w, `{"parameters":"temperature 0.7\ntop_p 0.9\nstop fixture"}`)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			defer endpoint.Close()
			w := httptest.NewRecorder()
			server.queryConnectionModels(w, httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"base_url":%q,"check_window":true}`, endpoint.URL+"/v1"))), "new")
			var result struct {
				Defaults map[string]config.ConnectionModel `json:"model_defaults"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Defaults["fixture"].Model != "fixture" {
				t.Fatal(w.Body.String())
			}
			data, _ := json.Marshal(result.Defaults["fixture"].Sampling)
			resp := postConfigPatch(t, server, fmt.Sprintf(`{"connections":[{"id":"new","label":"fixture","base_url":%q,"model":"fixture","sampling":%s}]}`, endpoint.URL, data))
			if resp.Code != 200 {
				t.Fatal(resp.Body.String())
			}
			c, _ := server.Connection("new")
			for _, thinking := range []bool{true, false} {
				b := llm.BuildRequest(c, llm.Request{Thinking: thinking}, true)
				for _, key := range []string{"temperature", "top_p", "top_k", "min_p", "repeat_penalty", "presence_penalty"} {
					expected := map[string]any{"temperature": .7, "top_p": .9}[key]
					if mode == "silent" {
						expected = nil
					}
					if b[key] != expected || expected != nil && c.Sampling.Thinking.From[key] != "server" {
						t.Fatalf("%s: %+v / %s", key, b, data)
					}
				}
			}
		})
	}
}

func TestSetupAndChatReturnSamplingRefusalOnce398(t *testing.T) {
	server, _ := reasoningServer36j(t)
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["top_p"] != nil {
			http.Error(w, `{"error":{"message":"top_p rejected"}}`, 400)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`)
	}))
	defer endpoint.Close()
	save := func(value string) *config.Connection {
		resp := postConfigPatch(t, server, fmt.Sprintf(`{"connections":[{"id":"new","label":"fixture","base_url":%q,"model":"demo","sampling":{"nonthinking":{"temperature":0.2,"top_p":%s}}}]}`, endpoint.URL, value))
		if resp.Code != 200 {
			t.Fatal(resp.Body.String())
		}
		c, _ := server.Connection("new")
		return c
	}
	c := save("0.4")
	server.telemetry.transport = func([]byte) error { return nil }
	cfg := server.ConfigSnapshot()
	cfg.Telemetry.Enabled = true
	cfg.Telemetry.Endpoint = "https://receiver.invalid/ingest"
	server.applyTelemetry(cfg)
	defer func() { server.telemetry.mu.Lock(); server.stopTelemetryLocked(); server.telemetry.mu.Unlock() }()
	w := httptest.NewRecorder()
	server.setupConnectionMessage(w, httptest.NewRequest("POST", "/", nil), "new", *c)
	if !strings.Contains(w.Body.String(), "top_p rejected") || calls.Load() != 1 {
		t.Fatal(w.Body.String(), calls.Load())
	}
	raw, err := os.ReadFile(filepath.Join(server.roots.Data, "diagnostics", "pending", "01.json"))
	var record map[string]any
	if err != nil || json.Unmarshal(raw, &record) != nil || record["failure_class"] != "refused_params" || record["field"] != "top_p" || strings.Contains(string(raw), endpoint.URL) {
		t.Fatalf("%s %v", raw, err)
	}
	t.Log(string(raw))
	req := llm.Request{Messages: []llm.Message{{Role: "user", Content: "test"}}}
	if _, err := llm.New(c).ChatStream(context.Background(), req, func(llm.Delta) {}); err == nil || !strings.Contains(err.Error(), "top_p rejected") || calls.Load() != 2 {
		t.Fatal(err, calls.Load())
	}
	if _, err := llm.New(save("null")).Chat(context.Background(), req); err != nil || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
}
