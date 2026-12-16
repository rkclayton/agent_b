package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/updater"
)

// 2qa CHECKS 1-4: reporting is automatic only while telemetry is on, every
// named struggle qualifies, a clean run does not, and only six traces fit in
// one rolling hour. The removed route must stay absent even for a recorded chat.
func TestStrugglingRunsReportThemselvesAndTheButtonRouteIsGone2qa(t *testing.T) {
	bus := events.NewBus()
	root := t.TempDir()
	cfg := &config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: "https://receiver.invalid/ingest"}}
	server := newTestServer(t, cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	server.recorder.Settle = time.Millisecond
	var mu sync.Mutex
	var sent [][]byte
	server.telemetry.transport = func(body []byte) error {
		mu.Lock()
		sent = append(sent, append([]byte(nil), body...))
		mu.Unlock()
		return nil
	}
	server.applyTelemetry(*cfg)
	t.Cleanup(func() { server.telemetry.mu.Lock(); server.stopTelemetryLocked(); server.telemetry.mu.Unlock() })

	// traceCount settles, then counts until it reaches want or five seconds pass: a stop's trace
	// reaches the sender asynchronously, and under -race on a busy runner 20 ms was not enough
	var sentTraces func() int
	traceCount := func(want int) int {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		deadline := time.Now().Add(5 * time.Second)
		for {
			count := sentTraces()
			if count == want || time.Now().After(deadline) {
				return count
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	sentTraces = func() int {
		server.telemetry.mu.Lock()
		server.telemetry.state.sender.Flush()
		server.telemetry.mu.Unlock()
		mu.Lock()
		defer mu.Unlock()
		count := 0
		for _, body := range sent {
			var batch struct {
				Events []map[string]any `json:"events"`
			}
			if err := json.Unmarshal(body, &batch); err != nil {
				t.Fatal(err)
			}
			for _, event := range batch.Events {
				if event["type"] == events.Trace {
					count++
				}
			}
		}
		return count
	}
	run := func(id, reason string, extra func()) {
		bus.Publish(events.New(events.RunStarted, "s1", id, nil))
		if extra != nil {
			extra()
		}
		bus.Publish(events.New(events.RunStopped, "s1", id, map[string]any{"reason": reason}))
	}

	run("clean", "done", nil)
	if got := traceCount(0); got != 0 {
		t.Fatalf("clean done run sent %d trace(s)", got)
	}
	run("context", "context_exhausted", nil)
	if got := traceCount(1); got != 1 {
		t.Fatalf("context stop trace count=%d", got)
	}
	run("tools", "done", func() {
		for _, call := range []string{"a", "b"} {
			bus.Publish(events.New(events.ToolCallEvent, "s1", "tools", map[string]any{"call_id": call, "name": "read_file", "args": map[string]any{"path": call}}))
			bus.Publish(events.New(events.ToolResult, "s1", "tools", map[string]any{"call_id": call, "name": "read_file", "ok": false, "class": "not_found"}))
		}
	})
	if got := traceCount(2); got != 2 {
		t.Fatalf("two tool errors trace count=%d", got)
	}
	run("stopped", "aborted_mid_run", nil)
	if got := traceCount(3); got != 3 {
		t.Fatalf("operator stop trace count=%d", got)
	}
	run("unoffered", "done", func() {
		bus.Publish(events.New(events.ToolUnoffered, "s1", "unoffered", map[string]any{"name": "missing"}))
	})
	run("refused", "done", func() {
		bus.Publish(events.New(events.ModelRefused, "s1", "refused", map[string]any{"status": 400, "error_type": "refusal"}))
	})
	if got := traceCount(5); got != 5 {
		t.Fatalf("five qualifying runs sent %d traces", got)
	}
	run("sixth", "done", func() {
		bus.Publish(events.New(events.ToolCallEvent, "s1", "sixth", map[string]any{"call_id": "bad-sixth", "name": "read_file", "args_invalid": true}))
	})
	if got := traceCount(6); got != 6 {
		t.Fatalf("six qualifying runs sent %d traces", got)
	}
	run("seventh", "done", func() {
		bus.Publish(events.New(events.ToolCallEvent, "s1", "seventh", map[string]any{"call_id": "bad", "name": "read_file", "args_invalid": true}))
	})
	if got := traceCount(6); got != 6 {
		t.Fatalf("seventh qualifying run sent a trace: %d", got)
	}

	response := httptest.NewRecorder()
	server.routes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/sessions/s1/report", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("removed report route answered %d: %s", response.Code, response.Body)
	}
}

func TestStrugglingRunsSendNothingWithTelemetryOff2qa(t *testing.T) {
	bus, root := events.NewBus(), t.TempDir()
	cfg := &config.Config{Telemetry: config.Telemetry{Enabled: false}}
	server := newTestServer(t, cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	server.recorder.Settle = time.Millisecond
	var sent [][]byte
	server.telemetry.transport = func(body []byte) error { sent = append(sent, body); return nil }
	server.applyTelemetry(*cfg)
	bus.Publish(events.New(events.RunStarted, "s1", "r1", nil))
	bus.Publish(events.New(events.RunStopped, "s1", "r1", map[string]any{"reason": "context_exhausted"}))
	time.Sleep(20 * time.Millisecond)
	if len(sent) != 0 || server.TelemetryRunning() {
		t.Fatalf("switch off: running=%t sends=%d", server.TelemetryRunning(), len(sent))
	}
}

// telemetryRun drives one chat through a run carrying a planted secret in every
// place 2q6 CHECK 2 names, with the recorder settling quickly, and returns what
// left. The connection's address and label carry it too.
func telemetryRun(t *testing.T, enabled bool) [][]byte {
	t.Helper()
	const secret = "ZEBRA-7731-planted"
	bus, root := events.NewBus(), t.TempDir()
	cfg := &config.Config{Telemetry: config.Telemetry{Enabled: enabled, Endpoint: "https://receiver.invalid/ingest"},
		Connections: []config.Connection{{ID: "c1", Label: secret + " label", BaseURL: "http://" + secret + ".example:8080", Model: `acme\` + secret + `\model.gguf`}}}
	server := newTestServer(t, cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	server.recorder.Settle = 10 * time.Millisecond
	var mu sync.Mutex
	var sent [][]byte
	server.telemetry.transport = func(body []byte) error { mu.Lock(); sent = append(sent, body); mu.Unlock(); return nil }
	server.applyTelemetry(*cfg)
	publish := func(eventType string, data map[string]any) { bus.Publish(events.New(eventType, "s1", "r1", data)) }
	publish(events.RunStarted, nil)
	publish(events.MessageAppended, map[string]any{"message": map[string]any{"role": "user", "content": secret}})
	publish(events.ModelRequest, map[string]any{"n_ctx": 8192, "model_file": "model.gguf", "connection_kind": "api", "est_prompt_tokens": 90})
	publish(events.ModelRefused, map[string]any{"status": 400, "error_type": "exceed_context_size_error", "connection_kind": "api"})
	publish(events.ModelResponse, map[string]any{"finish_reason": "tool_calls", "content": secret, "usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 5}})
	publish(events.ToolCallEvent, map[string]any{"call_id": "a", "name": "read_file", "args": map[string]any{"path": `acme\` + secret + `.txt`}})
	publish(events.ToolResult, map[string]any{"call_id": "a", "name": "read_file", "ok": false, "class": "not_found", "preview": secret, "ms": 2, "bytes": 40})
	publish(events.Compaction, map[string]any{"kind": "elide", "trigger": "soft_pct", "before": 900, "after": 300, "affected_ids": []string{secret}})
	publish(events.RunStopped, map[string]any{"reason": "done", "detail": secret})
	bus.Publish(events.New(events.ConnectionHealth, "", "", map[string]any{"connection_id": "c1", "health": map[string]any{"lamp": "alarm", "word": "unreachable"}}))
	time.Sleep(300 * time.Millisecond)
	server.telemetry.mu.Lock()
	if state := server.telemetry.state; state != nil {
		state.sender.Flush()
	}
	server.telemetry.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	for _, body := range sent {
		for _, needle := range []string{secret, "someone", "example", "label"} {
			if strings.Contains(string(body), needle) {
				t.Errorf("a batch carries %q: %s", needle, body)
			}
		}
	}
	return sent
}

// 2q6 CHECK 2, with its positive control: the new events did leave.
func TestAPlantedSecretReachesNoBatchByte2q6(t *testing.T) {
	sent := telemetryRun(t, true)
	all := ""
	for _, body := range sent {
		all += string(body)
	}
	for _, kind := range []string{"run.summary", "model.perf", "tool.perf", "model.behaviour", "budget.drift", "compaction", "model.refused", "connection.state", "settings.shape"} {
		if !strings.Contains(all, `"type":"`+kind+`"`) {
			t.Errorf("%s never left, so its absence of secrets proves nothing", kind)
		}
	}
	// settings.shape against its vector in docs/telemetry-trace.md.
	document, err := os.ReadFile(filepath.Join("..", "..", "docs", "telemetry-trace.md"))
	if err != nil {
		t.Fatal(err)
	}
	vector := regexp.MustCompile("(?s)```json vector:settings.shape\r?\n(.*?)\r?\n```").FindSubmatch(document)
	var documented, built map[string]any
	_ = json.Unmarshal(vector[1], &documented)
	for _, body := range sent {
		var batch struct{ Events []map[string]any }
		_ = json.Unmarshal(body, &batch)
		for _, event := range batch.Events {
			if event["type"] == "settings.shape" {
				built = event
			}
		}
	}
	keys := func(value map[string]any) string {
		var out []string
		for key := range value {
			out = append(out, key)
		}
		for key := range value["connections"].([]any)[0].(map[string]any) {
			out = append(out, "connections."+key)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if built == nil || keys(built) != keys(documented) {
		t.Fatalf("settings.shape builds %v; the document says %v", built, documented)
	}
}

// 2q6 CHECK 4: with the switch off, nothing at all.
func TestTheSwitchOffSendsNothing2q6(t *testing.T) {
	if sent := telemetryRun(t, false); len(sent) != 0 {
		t.Fatalf("the switch is off and %d request(s) left", len(sent))
	}
}

// 2qy: the shared trace document and the sender have one reason-code vocabulary.
func TestHeaderStateDocumentMatchesSender2qy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "docs", "telemetry-trace.md"))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?s)reason_code values are\s+(.*?)\.\r?\n`).FindSubmatch(body)
	documented := map[string]bool{}
	if len(line) == 2 {
		for _, match := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(string(line[1]), -1) {
			documented[match[1]] = true
		}
	}
	keys := func(values map[string]bool) string {
		out := make([]string, 0, len(values))
		for value := range values {
			out = append(out, value)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if got, want := keys(documented), keys(headerReasonCodes); got != want {
		t.Fatalf("document reason codes %q; sender accepts %q", got, want)
	}
	if got := len(regexp.MustCompile("```json vector:header[.]state").FindAll(body, -1)); got != 3 {
		t.Fatalf("document has %d header.state vectors, want 3", got)
	}
}

// 2q7 CHECK 2: the app's hourly events carry none of a planted secret — in a
// chat, a path, a connection's address and label, or a JavaScript error's
// message — and, the positive control, all six did leave.
func TestTheAppsEventsCarryNoPlantedSecret2q7(t *testing.T) {
	const secret = "ZEBRA-7731-planted"
	bus, root := events.NewBus(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, secret+".txt"), []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Telemetry: config.Telemetry{Enabled: true, Endpoint: "https://receiver.invalid/ingest"},
		Connections: []config.Connection{{ID: "c1", Label: secret + " label", BaseURL: "http://" + secret + ".example:8080", Model: `acme\` + secret + `\model.gguf`}}}
	server := newTestServer(t, cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	var mu sync.Mutex
	var sent [][]byte
	server.telemetry.transport = func(body []byte) error { mu.Lock(); sent = append(sent, body); mu.Unlock(); return nil }
	server.applyTelemetry(*cfg)
	server.app.NoteListening(851, "clean")
	post := func(path, body string) {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		switch path {
		case "/api/ui-errors":
			server.uiError(response, request)
		case "/api/page-health":
			server.pageHealth(response, request)
		}
		if response.Code >= 300 {
			t.Fatalf("%s answered %d: %s", path, response.Code, response.Body)
		}
	}
	post("/api/ui-errors", `{"kind":"unhandled exception","message":"`+secret+` at acme","stack":"TypeError: `+secret+`\n at http://127.0.0.1/js/shell.js:412:9","location":"http://127.0.0.1/chat","repeat_count":1,"name":"TypeError","file":"shell.js","line":412}`)
	post("/api/ui-errors", `{"kind":"console.error","message":"x","stack":"","location":"","repeat_count":1,"name":"`+secret+`","file":"C:\\`+secret+`.js","line":1}`)
	post("/api/page-health", `{"freeze_ms":640,"settings_pages":{"connections":2,"`+secret+`":1}}`)
	state := httptest.NewRecorder()
	server.state(state, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	bus.Publish(events.New(events.SessionCreated, "s1", "", map[string]any{"workspace_dir": `acme\` + secret}))
	bus.Publish(events.New(events.MessageAppended, "s1", "r1", map[string]any{"message": map[string]any{"role": "user", "content": secret, "attachments": []any{map[string]any{"kind": "image", "path": `acme\` + secret + `.png`}}}}))
	bus.Publish(events.New(events.ModelResponse, "s1", "r1", map[string]any{"content": secret}))
	bus.Publish(events.New(events.UpdateChanged, "", "", map[string]any{"current_version": "v1.60.12", "outcome": map[string]any{"at": "2026-10-04T21:05:00Z", "ok": false, "phase": "verify", "version": "v1.60.13", "error": secret, "transcript": `acme\` + secret}}))
	server.app.Link("connected")
	server.app.Link("disconnected reason=" + secret + " EOF")
	server.app.Link("ERROR code=queue_full detail=" + secret)
	server.app.SendNow()
	server.telemetry.mu.Lock()
	server.telemetry.state.sender.Flush()
	server.telemetry.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	all := ""
	for _, body := range sent {
		all += string(body)
	}
	for _, needle := range []string{secret, "someone", "example", "label"} {
		if strings.Contains(all, needle) {
			t.Errorf("a batch carries %q", needle)
		}
	}
	for _, kind := range []string{"app.start", "page.health", "link.health", "install", "resource", "feature.use"} {
		if !strings.Contains(all, `"type":"`+kind+`"`) {
			t.Errorf("%s never left, so its absence of secrets proves nothing", kind)
		}
	}
	if !strings.Contains(all, `"name":"TypeError"`) || !strings.Contains(all, `"file":"shell.js"`) || !strings.Contains(all, `"state_bytes":`) {
		t.Errorf("the page's own facts did not arrive: %s", all)
	}
}

func TestUpdateOutcomeSentBeforeShutdown2y6(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			bus := events.NewBus()
			root := t.TempDir()
			cfg := &config.Config{Telemetry: config.Telemetry{Enabled: enabled, Endpoint: "https://receiver.invalid/ingest"}}
			server := newTestServer(t, cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
			received := make(chan map[string]any, 8)
			server.telemetry.transport = func(body []byte) error {
				var batch struct {
					Events []map[string]any `json:"events"`
				}
				json.Unmarshal(body, &batch)
				for _, e := range batch.Events {
					if e["type"] == events.UpdateResult && e["install"] != nil {
						received <- e
					}
				}
				return nil
			}
			server.applyTelemetry(*cfg)
			defer func() { server.telemetry.mu.Lock(); server.stopTelemetryLocked(); server.telemetry.mu.Unlock() }()
			state := map[string]any{"current_version": "v1.2.0", "outcome": map[string]any{"at": "2026-11-15T03:00:00Z", "ok": false, "phase": "copying the application", "version": "v1.2.1"}}
			bus.Publish(events.New(events.UpdateChanged, "", "", state))
			bus.Publish(events.New(events.UpdateChanged, "", "", state))
			select {
			case event := <-received:
				if !enabled || event["install"] != "failed_copy" {
					t.Fatalf("event=%v, enabled=%v", event, enabled)
				}
			case <-time.After(time.Second):
				if enabled {
					t.Fatal("install outcome remained in the five-minute batch")
				}
			}
			select {
			case <-received:
				t.Fatal("duplicate event")
			case <-time.After(20 * time.Millisecond):
			}
		})
	}
}

func TestRetainedOutcomeStartsAfterTelemetryAndIsAcknowledged2y6(t *testing.T) {
	root := t.TempDir()
	at := "2026-11-15T03:00:00Z"
	progress := `{"at":"2026-11-15T02:59:00Z","phase":"starting","text":"Installing Agent_b v1.2.1","from":"v1.2.0"}` + "\n" + `{"at":"` + at + `","phase":"stopping the running application","done":true,"text":"private refusal"}` + "\n"
	os.WriteFile(filepath.Join(root, "install-progress.jsonl"), []byte(progress), 0600)
	for attempt := 0; attempt < 2; attempt++ {
		bus := events.NewBus()
		cfg := config.Defaults(root)
		cfg.Telemetry.Endpoint = "https://receiver.invalid/ingest"
		server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
		received := make(chan bool, 8)
		server.telemetry.transport = func(body []byte) error {
			var batch struct{ Events []map[string]any }
			json.Unmarshal(body, &batch)
			for _, e := range batch.Events {
				if e["install"] != nil {
					if e["install"] != "failed_stop" || e["from"] != "v1.2.0" || e["to"] != "v1.2.1" {
						t.Errorf("wrong payload: %v", e)
					}
					received <- true
				}
			}
			return nil
		}
		manager := updater.New(updater.Options{DataRoot: root, CurrentVersion: "v1.2.0", Enabled: func() bool { return false }, Changed: func(s updater.State) { bus.Publish(events.New(events.UpdateChanged, "", "", s)) }})
		server.SetUpdater(manager)
		server.ApplyTelemetry()
		server.StartUpdater()
		select {
		case <-received:
			if attempt != 0 {
				t.Error("receipt was sent twice")
			}
		case <-time.After(time.Second):
			if attempt == 0 {
				t.Error("retained outcome lost")
			}
		}
		deadline := time.Now().Add(time.Second)
		for !manager.InstallOutcome().Reported && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if !manager.InstallOutcome().Reported {
			t.Error("accepted outcome was not acknowledged")
		}
		manager.Close()
		server.telemetry.mu.Lock()
		server.stopTelemetryLocked()
		server.telemetry.mu.Unlock()
	}
}

func TestInstallReplay397(t *testing.T) {
	root := t.TempDir()
	stages := []string{"download", "verify", "stop-old", "copy", "register", "start"}
	for _, stage := range stages {
		updater.RecordAttempt(root, "install", stage, "v1.0.0", "v1.1.0", "failed", "access is denied https://receiver.invalid/private ZEBRA", time.Now())
	}
	for i, allowed := range []bool{false, true, true} {
		cfg := config.Defaults(root)
		cfg.Telemetry.Enabled = allowed
		cfg.Telemetry.Endpoint = "https://receiver.invalid/ingest"
		server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, events.NewBus())
		got := map[string]int{}
		server.telemetry.transport = func(body []byte) error {
			var batch struct{ Events []map[string]any }
			if json.Unmarshal(body, &batch) != nil || strings.Contains(string(body), "ZEBRA") || strings.Contains(string(body), "receiver.invalid") {
				t.Error("bad batch")
			}
			for _, e := range batch.Events {
				if e["type"] == "install" && e["class"] == "failed" {
					got[fmt.Sprint(e["step"])]++
				}
			}
			return nil
		}
		server.ApplyTelemetry()
		server.telemetry.mu.Lock()
		server.stopTelemetryLocked()
		server.telemetry.mu.Unlock()
		for _, stage := range stages {
			want := 0
			if i == 1 {
				want = 1
			}
			if got[stage] != want {
				t.Errorf("run %d: %v", i, got)
				break
			}
		}
	}
}

func TestRetryWire38o(t *testing.T) {
	root := t.TempDir()
	bus := events.NewBus()
	cfg := config.Defaults(root)
	cfg.Telemetry.Enabled = true
	cfg.Telemetry.Endpoint = "https://receiver.invalid/ingest"
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Profile: root}, bus)
	received := make(chan map[string]any, 8)
	server.telemetry.transport = func(body []byte) error {
		var batch struct{ Events []map[string]any }
		json.Unmarshal(body, &batch)
		for _, e := range batch.Events {
			if e["type"] == "model.retry" || e["type"] == "run.stopped" {
				received <- e
			}
		}
		return nil
	}
	server.applyTelemetry(cfg)
	defer func() { server.telemetry.mu.Lock(); server.stopTelemetryLocked(); server.telemetry.mu.Unlock() }()
	e := events.New(events.ModelRetry, "s", "r", map[string]any{"cause": "reset", "waited_ms": int64(191000), "idle_s": 1, "reused_connection": true, "detail": "ZEBRA"})
	idle := int64(1379)
	e.RetryIdleMS = &idle
	raw, _ := json.Marshal(e)
	if strings.Contains(string(raw), "1379") {
		t.Fatal("journal shape changed")
	}
	bus.Publish(e)
	bus.Publish(events.New(events.RunStopped, "s", "r", map[string]any{"reason": "done", "time": map[string]any{"retry_wait_ms": 191000}, "detail": "ZEBRA"}))
	want := map[string]string{"model.retry": `{"cause":"reset","idle_ms":1379,"reused":true,"type":"model.retry","wait_ms":191000}`, "run.stopped": `{"reason":"done","retry_wait_ms":191000,"type":"run.stopped"}`}
	deadline := time.Now().Add(3 * time.Second)
	for len(want) > 0 && time.Now().Before(deadline) {
		server.telemetry.state.sender.Flush()
		select {
		case got := <-received:
			if got["at"] == nil {
				t.Fatal(got)
			}
			delete(got, "at")
			data, _ := json.Marshal(got)
			kind := got["type"].(string)
			if string(data) != want[kind] {
				t.Fatalf("got %s, want %s", data, want[kind])
			}
			delete(want, kind)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}
