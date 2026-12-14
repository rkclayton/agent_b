package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/direct"
	"harness/internal/projection"
	"harness/internal/tools"
)

func TestPairedModelWaitsOnADirectRoute35r(t *testing.T) {
	duration := time.Second
	if os.Getenv("AGENTB_LONG_PHONE_WAIT") != "" {
		duration = 10 * time.Second
	}
	var loadedBy atomic.Int64
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			status := "loaded"
			if time.Now().UnixNano() < loadedBy.Load() {
				status = "loading"
			}
			fmt.Fprintf(w, `{"data":[{"id":"test-model","status":{"value":%q}}]}`, status)
			return
		}
		var req struct{ Stream bool }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Stream {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Fixture title"},"finish_reason":"stop"}]}`)
			return
		}
		loadedBy.Store(time.Now().Add(9 * duration).UnixNano())
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		emit := func(after time.Duration, body string) bool {
			select {
			case <-r.Context().Done():
				return false
			case <-time.After(after):
				fmt.Fprintf(w, "data: %s\n\n", body)
				w.(http.Flusher).Flush()
				return true
			}
		}
		if !emit(15*duration, `{"choices":[{"delta":{"reasoning_content":"Fixture reasoning"}}]}`) {
			return
		}
		if !emit(2*duration, `{"choices":[{"delta":{"content":"Fixture "}}]}`) {
			return
		}
		if !emit(2*duration, `{"choices":[{"delta":{"content":"answer "}}]}`) {
			return
		}
		if !emit(2*duration, `{"choices":[{"delta":{"content":"complete"},"finish_reason":"stop"}]}`) {
			return
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	f := newAgentConnectionFixture(t, model.URL, model.URL)
	s := f.server
	s.bus.SetSink(nil)
	s.SetProjection(projection.NewStore(), f.writers)
	s.bus.SetDurableSink(f.writers.WriteRecord, s.projector.Apply, s.projector.MarkStale)
	cfg := s.ConfigSnapshot()
	lookup := func(id string) (*config.Connection, bool) {
		current, ok := s.Connection(id)
		if !ok {
			return nil, false
		}
		clone := *current
		clone.Capabilities.Server = "llama.cpp"
		clone.RequestTimeoutS = 850
		return &clone, true
	}
	runner := agent.NewRunner(s.bus, tools.New(), s.prompt, lookup, func() config.Config { return cfg })
	scheduler := agent.NewScheduler(runner, f.registry, s.bus, func() config.Config { return cfg })
	s.SetRuntime(scheduler, runner, s.prompt)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	live, phone := newPhoneStreamState(), &recordingDevice{}
	live.device = "fixture-phone"
	incoming := make(chan []byte, 4)
	host, mobile := phoneWaitDirectEnds(t, func(data []byte) { incoming <- append([]byte(nil), data...) }, func(data []byte) { _ = phone.Deliver(data) })
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-incoming:
				var req appRequestUnit
				_ = json.Unmarshal(data, &req)
				deliverPhoneAnswer(deviceSinkFunc(host.Send), s, req.ID, s.dispatchAppMessage(live.device, data, live), live)
			}
		}
	}()
	closed := make(chan struct{})
	go func() { defer close(closed); s.streamUnitsToDeviceOpening(ctx, deviceSinkFunc(host.Send), nil, live) }()
	defer func() { cancel(); <-closed }()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeat.C:
				_ = host.Keepalive()
				_ = mobile.Keepalive()
			}
		}
	}()
	phone.waitFor(t, "phone list", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		return data["type"] == "chat.list.snapshot"
	})
	if err := mobile.Send([]byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"fixture-open","route":"chat.open","body":{"session_id":%q}}`, f.session.ID))); err != nil {
		t.Fatal(err)
	}
	phone.waitFor(t, "open answer", func(unit map[string]any) bool {
		return unit["kind"] == "response" && unit["id"] == "fixture-open" && unit["status"] == float64(200)
	})
	start := time.Now()
	if err := mobile.Send([]byte(fmt.Sprintf(`{"v":1,"kind":"request","id":"fixture-run","route":"message","body":{"session_id":%q,"text":"Read the fixture."}}`, f.session.ID))); err != nil {
		t.Fatal(err)
	}
	cursor := 0
	var run string
	var wait *projection.ActivityWait
	var waits []string
	var lastChange int64
	started := false
	clearAfterThinking := false
	hostAddress := []byte(strings.TrimPrefix(model.URL, "http://"))
	for stop := time.After(22*duration + 12*time.Second); ; {
		select {
		case <-stop:
			t.Fatal("fixture did not finish")
		case <-time.After(100 * time.Millisecond):
		}
		phone.mu.Lock()
		units := append([]map[string]any(nil), phone.units[cursor:]...)
		times := append([]time.Time(nil), phone.at[cursor:]...)
		cursor = len(phone.units)
		phone.mu.Unlock()
		for n, unit := range units {
			if unit["kind"] != "patch" {
				continue
			}
			data := unit["data"]
			if data == nil {
				continue
			}
			raw, _ := json.Marshal(data)
			var patch projection.Patch
			if err := json.Unmarshal(raw, &patch); err != nil {
				t.Fatal(err)
			}
			if patch.SessionID != f.session.ID {
				continue
			}
			if bytes.Contains(raw, hostAddress) {
				t.Fatal("a paired patch disclosed the model address")
			}
			done := false
			for _, op := range patch.Operations {
				switch op.Path {
				case "/run":
					var state struct {
						Status         string
						LastStopReason string `json:"last_stop_reason"`
					}
					_ = json.Unmarshal(op.Value, &state)
					run = state.Status
					if started && run == "idle" && state.LastStopReason != "done" {
						t.Fatal("the active run was announced as idle")
					}
					started = started || run == "running"
					done = state.LastStopReason == "done"
					t.Logf("%s phone run %s reason %s", times[n].Sub(start).Round(time.Millisecond), run, state.LastStopReason)
				case "/activity":
					var activity projection.Activity
					_ = json.Unmarshal(op.Value, &activity)
					if run == "running" && activity.Stage == "" && activity.ActiveTool == "" && activity.Wait == nil {
						t.Fatal("the active run has no stage, tool, or wait")
					}
					if wait != nil && wait.Kind == "model_thinking" && activity.Wait == nil {
						clearAfterThinking = true
					}
					if activity.Wait != nil && (wait == nil || *wait != *activity.Wait) {
						if activity.Wait.SinceMS < lastChange || activity.Wait.SinceMS < start.UnixMilli() {
							t.Fatalf("wait used an invalid start time: %+v", activity.Wait)
						}
						lastChange = activity.Wait.SinceMS
						waits = append(waits, activity.Wait.Kind)
					}
					wait = activity.Wait
					t.Logf("%s phone stage %s state %s wait %+v", times[n].Sub(start).Round(time.Millisecond), activity.Stage, activity.StageState, wait)
				case "/model_busy":
					var busy struct{ Detail string }
					_ = json.Unmarshal(op.Value, &busy)
					t.Logf("%s phone busy %q", times[n].Sub(start).Round(time.Millisecond), busy.Detail)
				default:
					t.Logf("%s phone patch %s %s", times[n].Sub(start).Round(time.Millisecond), op.Op, op.Path)
				}
			}
			if done {
				want := []string{"model_waiting", "model_loading", "model_waiting", "model_thinking"}
				if !slices.Equal(waits, want) || !clearAfterThinking || wait != nil {
					t.Fatalf("wait transitions = %v, want %v then clear on text; clear=%v, final=%+v", waits, want, clearAfterThinking, wait)
				}
				a, b := host.Keepalives()
				c, d := mobile.Keepalives()
				t.Logf("direct held %s; PC sent/heard %d/%d; phone sent/heard %d/%d", time.Since(start).Round(time.Millisecond), a, b, c, d)
				if time.Since(start) >= 45*time.Second && (a < 2 || b < 2 || c < 2 || d < 2) {
					t.Fatal("direct heartbeat was absent")
				}
				return
			}
		}
	}
}

func phoneWaitDirectEnds(t *testing.T, toHost, toPhone func([]byte)) (*direct.Endpoint, *direct.Endpoint) {
	t.Helper()
	var mu sync.Mutex
	var ends [2]*direct.Endpoint
	var pending [2][]string
	forward := func(index int, raw string) {
		if raw == "" {
			return
		}
		mu.Lock()
		end := ends[index]
		if end == nil {
			pending[index] = append(pending[index], raw)
		}
		mu.Unlock()
		if end != nil {
			_ = end.AddRemote(raw)
		}
	}
	makeEnd := func(role direct.Role, index int, receive func([]byte)) *direct.Endpoint {
		end, err := direct.NewEndpoint(role, direct.Options{Loopback: true, Candidate: func(raw string) { forward(1-index, raw) }, Receive: receive})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = end.Close() })
		mu.Lock()
		ends[index] = end
		early := pending[index]
		pending[index] = nil
		mu.Unlock()
		for _, raw := range early {
			_ = end.AddRemote(raw)
		}
		return end
	}
	host, phone := makeEnd(direct.Agent, 0, toHost), makeEnd(direct.Device, 1, toPhone)
	hostLocal, err := host.Local()
	if err != nil {
		t.Fatal(err)
	}
	phoneLocal, err := phone.Local()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), direct.SetupBudget)
	defer cancel()
	started := make(chan error, 2)
	go func() { started <- host.Start(ctx, phoneLocal) }()
	go func() { started <- phone.Start(ctx, hostLocal) }()
	for range 2 {
		if err := <-started; err != nil {
			t.Fatal(err)
		}
	}
	return host, phone
}
