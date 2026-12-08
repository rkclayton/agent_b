package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

// Item 35u: a stand-in fleet service of the shape the operator's helpers read — devices
// by cursor in pages of 100, alerts by cursor with a 24-hour cap on their window — and a
// stand-in helper model that reads with reads and counts with aggregate.

type fleetDevice struct {
	ID    string `json:"id"`
	Site  string `json:"site"`
	State string `json:"state"`
}

type fleetAlert struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Opened   string `json:"opened"`
}

type fleetFixture struct {
	devices []fleetDevice
	alerts  []fleetAlert
	days    []string
	hits    int
	mu      sync.Mutex
}

func newFleet() *fleetFixture {
	f := &fleetFixture{}
	sites, states := []string{"north", "south", "east", "west", "harbour"}, []string{"online", "offline", "degraded"}
	for index := range 437 {
		f.devices = append(f.devices, fleetDevice{ID: fmt.Sprintf("d%04d", index), Site: sites[(index*7)%len(sites)], State: states[(index*index)%len(states)]})
	}
	severities := []string{"critical", "high", "medium", "low"}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	serial := 0
	for day := range 7 {
		f.days = append(f.days, start.AddDate(0, 0, day).Format("2006-01-02"))
		for index := range 90 + day*23 {
			serial++
			at := start.AddDate(0, 0, day).Add(time.Duration(index*6) * time.Minute)
			f.alerts = append(f.alerts, fleetAlert{ID: fmt.Sprintf("a%05d", serial), Severity: severities[(serial*5+index)%len(severities)], Opened: at.Format(time.RFC3339)})
		}
	}
	return f
}

func (f *fleetFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits++
	f.mu.Unlock()
	cursor, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	page := func(total int, item func(int) any) {
		items := []any{}
		for index := cursor; index < min(total, cursor+100); index++ {
			items = append(items, item(index))
		}
		body := map[string]any{"items": items}
		if cursor+100 < total {
			body["next_cursor"] = strconv.Itoa(cursor + 100)
		}
		_ = json.NewEncoder(w).Encode(body)
	}
	switch r.URL.Path {
	case "/devices":
		page(len(f.devices), func(index int) any { return f.devices[index] })
	case "/alerts":
		from, errFrom := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
		to, errTo := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
		if errFrom != nil || errTo != nil || to.Sub(from) > 24*time.Hour || !to.After(from) {
			http.Error(w, `{"error":"from and to are required and at most 24 hours apart"}`, http.StatusBadRequest)
			return
		}
		window := []fleetAlert{}
		for _, alert := range f.alerts {
			at, _ := time.Parse(time.RFC3339, alert.Opened)
			if !at.Before(from) && !at.After(to) {
				window = append(window, alert)
			}
		}
		page(len(window), func(index int) any { return window[index] })
	default:
		http.NotFound(w, r)
	}
}

// helperRequest is what the stand-in model was sent: its tools and its last tool results.
type helperRequest struct {
	Tools []struct {
		Function struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Parameters  map[string]any `json:"parameters"`
		} `json:"function"`
	} `json:"tools"`
	Messages []struct {
		Role       string `json:"role"`
		Content    any    `json:"content"`
		ToolCallID string `json:"tool_call_id"`
	} `json:"messages"`
}

func toolCallChunk(calls ...[3]string) map[string]any {
	list := []any{}
	for index, call := range calls {
		list = append(list, map[string]any{"index": index, "id": call[0], "type": "function", "function": map[string]any{"name": call[1], "arguments": call[2]}})
	}
	return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": list}, "finish_reason": "tool_calls"}}}
}

func TestAHelperCountsTheFleetWithReadsAndAggregate35u(t *testing.T) {
	fleet := newFleet()
	service := httptest.NewTLSServer(http.HandlerFunc(fleet.serve))
	t.Cleanup(service.Close)
	var (
		mu       sync.Mutex
		requests []int // bytes of each helper request
		offered  helperRequest
		answers  int
	)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var request helperRequest
		_ = json.Unmarshal(body, &request)
		mu.Lock()
		answers++
		turn := answers
		requests = append(requests, len(body))
		if turn == 1 {
			offered = request
		}
		mu.Unlock()
		usage := map[string]any{"prompt_tokens": len(body) / 4, "completion_tokens": 40}
		var chunk map[string]any
		switch turn {
		case 1:
			days, _ := json.Marshal(fleet.days)
			chunk = toolCallChunk(
				[3]string{"devices-read", "call_service", `{"service":"fleet","reads":{"path":"devices","page":{"param":"cursor","cursor":"next_cursor"}}}`},
				[3]string{"alerts-read", "call_service", `{"service":"fleet","reads":{"path":"alerts","ids":` + string(days) + `,"query":{"from":"{id}T00:00:00Z","to":"{id}T23:59:59Z"},"page":{"param":"cursor","cursor":"next_cursor"}}}`},
			)
		case 2:
			chunk = toolCallChunk(
				[3]string{"devices-count", "call_service", `{"aggregate":{"result_id":"devices-read","rows":"results.*.items[]","group_by":["site","state"]}}`},
				[3]string{"alerts-count", "call_service", `{"aggregate":{"result_id":"alerts-read","rows":"results.*.items[]","group_by":["severity"]}}`},
			)
		default:
			lines := []string{}
			for _, message := range request.Messages {
				if message.Role != "tool" || !strings.HasSuffix(message.ToolCallID, "-count") {
					continue
				}
				text, _ := message.Content.(string)
				var counted struct {
					Summary string `json:"summary"`
				}
				_ = json.Unmarshal([]byte(text), &counted)
				lines = append(lines, message.ToolCallID+": "+counted.Summary)
			}
			chunk = map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": strings.Join(lines, "\n")}, "finish_reason": "stop"}}}
		}
		chunk["usage"] = usage
		writeStreamChunk(t, w, chunk)
	}))
	t.Cleanup(model.Close)

	cfg := config.Defaults(t.TempDir())
	cfg.Context.Accounting, cfg.Approval.Mode = "estimated", config.ApprovalModeMutating
	connection := cfg.Connections[0]
	connection.ID, connection.BaseURL, connection.Model = "main", model.URL, "fake"
	connection.Capabilities.NCtx, connection.Capabilities.Streaming, connection.Capabilities.ToolCalls = 131072, true, true
	connection.Context.NCtx, connection.Context.ReserveOutput = 131072, 4096
	cfg.Connections = []config.Connection{connection}
	cfg.Services = map[string]config.Service{"fleet": {Kind: "http", BaseURL: service.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 512}}
	callService := tools.NewCallService(cfg.Services)
	callService.SetHTTPClientForTest(service.Client())
	delegate := tools.NewDelegate()
	registry := tools.New(tools.NewReadFile(cfg.Tools.ReadFile), callService, delegate)
	bus := events.NewBus()
	runner := NewRunner(bus, registry, &PromptRenderer{text: "system", delegate: "helper"}, func(id string) (*config.Connection, bool) { return &connection, id == connection.ID }, func() config.Config { return cfg })
	runner.BindDelegate(delegate)
	callService.SetHelperResultSource(runner.HelperResult)
	parent := &session.Session{ID: "chat", ConnectionID: "main", Workspace: t.TempDir(), Runnable: true, Run: session.RunState{RunID: "run", Status: "running"}, ToolsEnabled: map[string]bool{"read_file": true, "call_service": true, "delegate": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	result, err := runner.runDelegate(ctx, parent, tools.DelegateRequest{Task: "how many devices, by site and by state; alerts of the last seven days by severity", ReadService: "fleet"})
	if err != nil {
		t.Fatalf("helper: %v (%+v)", err, result)
	}

	// check 4: the batch read and the exact count are in the helper's tool set, as the parent has them
	var grantedProps map[string]any
	for _, tool := range offered.Tools {
		if tool.Function.Name == "call_service" {
			grantedProps, _ = tool.Function.Parameters["properties"].(map[string]any)
		}
	}
	full, _ := callService.Schema()["properties"].(map[string]any)
	for _, name := range []string{"reads", "aggregate"} {
		got, _ := grantedProps[name].(map[string]any)
		want, _ := full[name].(map[string]any)
		if got == nil || got["description"] != want["description"] {
			t.Fatalf("the helper's call_service has no %s as the parent has it: %#v", name, grantedProps[name])
		}
	}

	// check 5: every figure exact
	wantDevices := map[string]int{}
	for _, device := range fleet.devices {
		wantDevices[device.Site+" / "+device.State]++
	}
	wantAlerts := map[string]int{}
	for _, alert := range fleet.alerts {
		wantAlerts[alert.Severity]++
	}
	figures := func(line string) map[string]int {
		out := map[string]int{}
		for _, part := range strings.Split(line, "; ")[1:] {
			cut := strings.LastIndex(part, " ")
			count, _ := strconv.Atoi(part[cut+1:])
			out[part[:cut]] = count
		}
		return out
	}
	var devicesLine, alertsLine string
	for _, line := range strings.Split(result.Summary, "\n") {
		switch {
		case strings.HasPrefix(line, "devices-count: "):
			devicesLine = strings.TrimPrefix(line, "devices-count: ")
		case strings.HasPrefix(line, "alerts-count: "):
			alertsLine = strings.TrimPrefix(line, "alerts-count: ")
		}
	}
	if strings.HasPrefix(devicesLine, "PARTIAL") || strings.HasPrefix(alertsLine, "PARTIAL") {
		t.Fatalf("a count was partial:\n%s", result.Summary)
	}
	if got := figures(devicesLine); !mapsEqual(got, wantDevices) || !strings.HasPrefix(devicesLine, fmt.Sprintf("%d rows", len(fleet.devices))) {
		t.Fatalf("devices: got %v from %q, want %v", got, devicesLine, wantDevices)
	}
	if got := figures(alertsLine); !mapsEqual(got, wantAlerts) || !strings.HasPrefix(alertsLine, fmt.Sprintf("%d rows", len(fleet.alerts))) {
		t.Fatalf("alerts: got %v from %q, want %v", got, alertsLine, wantAlerts)
	}
	mu.Lock()
	peakBytes := slices.Max(requests)
	answersMade := answers
	mu.Unlock()
	// before (W0, the operator's run): 18 and 7 model answers, peak prompts 89,585 and
	// 88,343 tokens. A third of the fewer answers is 2; this helper needs one to read, one
	// to count and one to answer: 3 is a sixth of 18. Half the peak is 44,171 tokens.
	if answersMade > 3 || peakBytes/4 > 44171 {
		t.Fatalf("model answers %d, peak prompt about %d tokens", answersMade, peakBytes/4)
	}
	t.Logf("devices %d and alerts %d counted exactly in %d model answers; peak prompt about %d tokens; %d service requests", len(fleet.devices), len(fleet.alerts), answersMade, peakBytes/4, fleet.hits)

	// check 5a: the helper's steps carry the times and sizes of its calls, and nothing of their text
	if len(result.Steps) != 3 || len(result.Steps[0].Tools) != 2 || len(result.Steps[1].Tools) != 2 {
		t.Fatalf("steps=%+v", result.Steps)
	}
	for _, step := range result.Steps {
		if step.PromptTokens == 0 || step.FirstOutputMS < 0 {
			t.Fatalf("step without its figures: %+v", step)
		}
		for _, call := range step.Tools {
			if call.Name != "call_service" || !call.OK || call.Bytes == 0 || call.Tokens == 0 {
				t.Fatalf("tool step=%+v", call)
			}
		}
	}
	encoded, _ := json.Marshal(result.Steps)
	for _, hidden := range []string{"fleet", "devices", "next_cursor", "north", "critical", "T00:00:00Z", "result_id"} {
		if strings.Contains(string(encoded), hidden) {
			t.Fatalf("a step carries %q: %s", hidden, encoded)
		}
	}
}

func mapsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

// Check 2: a service's name in model is refused invalid_args with the models that exist
// and where a service goes; the same in connection, the old word, gets the same; a valid
// connection from an old journal still selects its model.
func TestAServiceNamedAsTheHelpersModelIsRefused35u(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	first := cfg.Connections[0]
	first.ID, first.Label, first.Model = "main", "Home server", "qwen-coder"
	second := first
	second.ID, second.Label, second.Model = "second", "Work server", "llama-large"
	cfg.Connections = []config.Connection{first, second}
	cfg.Services = map[string]config.Service{"FleetDesk": {Kind: "http", BaseURL: "https://fleet.example.test", Auth: "none", AllowedMethods: []string{"GET"}}}
	delegate := tools.NewDelegate()
	runner := NewRunner(events.NewBus(), tools.New(delegate), &PromptRenderer{}, func(id string) (*config.Connection, bool) { return cfg.Connection(id) }, func() config.Config { return cfg })
	runner.BindDelegate(delegate)
	parent := &session.Session{ID: "chat", ConnectionID: "main", Workspace: t.TempDir(), Run: session.RunState{RunID: "run"}, ToolsEnabled: map[string]bool{"delegate": true}, ToolCalls: map[string]int{}, SchemaTokens: map[string]int{}, MarginalTokens: map[string]int{}}
	for _, word := range []string{"model", "connection"} {
		detail := delegate.CallDetailed(context.Background(), parent, map[string]any{"task": "fleet status", word: "FleetDesk"})
		if detail.Err == nil {
			t.Fatalf("%s: a service as the helper's model was not refused", word)
		}
		text := detail.Err.Error()
		if class := ToolErrorClass("error: " + text); class != ClassInvalidArgs {
			t.Fatalf("%s: class %s for %q", word, class, text)
		}
		for _, want := range []string{`model "FleetDesk"`, "qwen-coder", "llama-large", "read_service"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: refusal %q lacks %q", word, text, want)
			}
		}
		if strings.Contains(strings.ToLower(text), "connection") {
			t.Fatalf("%s: refusal says connection: %q", word, text)
		}
	}
	// a name that is no service gets the list without the read_service sentence
	if _, _, err := runner.delegateConnection(context.Background(), parent, "nothing-here"); err == nil || strings.Contains(err.Error(), "read_service") || !strings.Contains(err.Error(), "llama-large") {
		t.Fatalf("unknown model: %v", err)
	}
	// the old word with a valid value still selects its model, as the picker names it or by label
	for _, value := range []string{"qwen-coder", "Home server", "main", "qwen-coder · Home server"} {
		id, _, err := runner.delegateConnection(context.Background(), parent, value)
		if err != nil || id != "main" {
			t.Fatalf("%q: id=%q err=%v", value, id, err)
		}
	}
	var got tools.DelegateRequest
	delegate.SetRunner(func(_ context.Context, _ *session.Session, request tools.DelegateRequest) (tools.DelegateResult, error) {
		got = request
		return tools.DelegateResult{Outcome: tools.DelegateDone}, nil
	})
	if detail := delegate.CallDetailed(context.Background(), parent, map[string]any{"task": "x", "connection": "Home server"}); detail.Err != nil || got.Connection != "Home server" {
		t.Fatalf("an old journal's connection did not start its helper: %v %+v", detail.Err, got)
	}
	if detail := delegate.CallDetailed(context.Background(), parent, map[string]any{"task": "x", "model": "llama-large", "connection": "Home server"}); detail.Err != nil || got.Connection != "llama-large" {
		t.Fatalf("model did not win over connection: %v %+v", detail.Err, got)
	}
	properties := delegate.Schema()["properties"].(map[string]any)
	if _, ok := properties["connection"]; ok {
		t.Fatal("the schema still offers connection")
	}
	model, _ := properties["model"].(map[string]any)
	if description, _ := model["description"].(string); !strings.Contains(description, "read_service") || !strings.Contains(description, "agent picker") {
		t.Fatalf("model description=%q", description)
	}
	if strings.Contains(delegate.Description(), "connection") {
		t.Fatalf("description=%q", delegate.Description())
	}
}
