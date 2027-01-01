package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

type pairedVisualizationFixture struct {
	Request json.RawMessage   `json:"request"`
	Units   []json.RawMessage `json:"units"`
}

// The design page's examples (plan/designs/38k-html-frame.html), sent as the agent would.
var frameExamples38k = []struct{ name, html string }{
	{"fleet", `<h3>Fleet status this morning</h3>
<p>Two sites are down; both lost power at 06:10.</p>
<ab-chart kind="bar" rows="call_3" x="site" y="devices_down"></ab-chart>
<ab-table rows="call_3" cols="site,devices_down,since"></ab-table>
<p>Next:</p>
<ab-steps from="todo"></ab-steps>`},
	{"diagram", "<ab-diagram>\nPhone -> Broker : relay\nBroker -> PC : relay\nPhone -> PC : direct\n</ab-diagram>"},
	{"not-filled", `<ab-chart kind="bar" rows="call_3" x="site" y="down"></ab-chart>
<p>Numbers the agent typed itself are drawn too:</p>
<ab-chart kind="bar">Hilltop: 12
Hudson: 9</ab-chart>`},
	{"free-layout", `<style>
.k{display:grid;grid-template-columns:repeat(3,1fr);gap:10px}
.k div{border-radius:10px;padding:12px;background:#1d1520}
.k b{display:block;font-size:28px}
.r b{color:#E4624F}.g b{color:#3CF08A}
</style>
<h3>Release readiness</h3>
<div class="k">
 <div class="g"><b>14/14</b>checks</div>
 <div class="r"><b>2</b>open faults</div>
 <div><b>6</b>testers</div>
</div>
<svg viewBox="0 0 200 110">
 <path d="M20 100A80 80 0 0 1 180 100" stroke="#333" stroke-width="14" fill="none"/>
 <path d="M20 100A80 80 0 0 1 150 45" stroke="#F2B233" stroke-width="14" fill="none"/>
 <text x="100" y="95" fill="#E8EEF4" text-anchor="middle">6 of 12 testers</text>
</svg>`},
	{"scripted", `<p>Tested: <b id="n">0</b> of 12 <span onclick="step()">next</span></p>
<script>let n = 0; function step() { n = (n + 1) % 13; document.getElementById("n").textContent = n; }
setInterval(step, 1000);</script>
<script src="https://example.test/library.js"></script>`},
}

const fleetResult38k = `{"status":200,"body":{"sites":[{"site":"Hilltop","devices_down":12,"since":"06:10"},{"site":"Hudson","devices_down":9,"since":"06:10"},{"site":"Maple","devices_down":1,"since":"07:42"},{"site":"Eagan","devices_down":0,"since":null},{"site":"Burnsville","devices_down":0,"since":null}]}}`

// A paired phone receives the frame finished: every element filled, the HTML sealed, its
// text form and the stylesheet's version; live and reopened are the same record. The
// vector file holds each example as sent, for the phone repositories.
func TestPairedPhonesReceiveTheFinishedFrame38k(t *testing.T) {
	type vector struct {
		Name   string          `json:"name"`
		Sent   string          `json:"agent_html"`
		Record json.RawMessage `json:"record"`
	}
	var vectors []vector
	for _, example := range frameExamples38k {
		t.Run(example.name, func(t *testing.T) {
			args := map[string]any{"html": example.html}
			live, reopened := capturePairedVisualization(t, "fixture-"+example.name, args, nil, map[string]string{"call_3": fleetResult38k})
			if example.name == "fleet" {
				live = pairedVisualizationGolden(t, "frame-live", live)
				reopened = pairedVisualizationGolden(t, "frame-reopened", reopened)
			}
			record := pairedVisualizationFromUnits(t, live)
			if !bytes.Equal(record, pairedVisualizationFromUnits(t, reopened)) {
				t.Fatalf("live and reopened frames differ:\n%s", record)
			}
			var sent struct {
				HTML   string   `json:"html"`
				Text   string   `json:"text"`
				Style  string   `json:"style"`
				Errors []string `json:"errors"`
			}
			if err := json.Unmarshal(record, &sent); err != nil {
				t.Fatal(err)
			}
			lower := strings.ToLower(sent.HTML)
			// the agent's inline scripts and handlers travel to the phone; a script from an
			// address does not, and neither does an unfilled element
			scripted := example.name == "scripted"
			if sent.Style != "ab-frame-1" || sent.Text == "" || strings.Contains(lower, "<ab-") || strings.Contains(lower, "example.test") ||
				strings.Contains(lower, "<script>") != scripted || strings.Contains(lower, "onclick=") != scripted || strings.Contains(sent.Text, "setInterval") {
				t.Fatalf("record: %s", record)
			}
			if (example.name == "not-filled") != (len(sent.Errors) == 1) {
				t.Fatalf("errors: %q", sent.Errors)
			}
			vectors = append(vectors, vector{Name: example.name, Sent: example.html, Record: record})
		})
	}
	encoded, err := json.MarshalIndent(map[string]any{"style": "ab-frame-1", "stylesheet": "web/css/frame.css", "examples": vectors}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "appmessage", "testdata", "visualization-frame-vectors.json")
	if os.Getenv("AGENTB_REFRESH_PAIRED_VISUALIZATION") == "1" {
		if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(strings.ReplaceAll(string(want), "\r\n", "\n")) != string(encoded) {
		t.Fatalf("vector file changed: %v", err)
	}
}

// An older chat's visualization, saved by the old form, reopens drawn by the new elements.
func TestAnOlderChatsSavedVisualizationReopens38k(t *testing.T) {
	saved := map[string]any{"view": "bar", "title": "Visits", "fields": []any{"Day", "Visits"}, "loaded": 2, "mark": "checked against source",
		"rows": []any{[]any{map[string]any{"text": "Mon"}, map[string]any{"text": "9", "number": true}}, []any{map[string]any{"text": "Tue"}, map[string]any{"text": "12", "number": true}}}}
	live, reopened := capturePairedVisualization(t, "fixture-saved", map[string]any{"view": "bar"}, saved)
	for _, record := range [][]byte{pairedVisualizationFromUnits(t, live), pairedVisualizationFromUnits(t, reopened)} {
		var sent struct{ HTML, Text, Style string }
		if err := json.Unmarshal(record, &sent); err != nil {
			t.Fatal(err)
		}
		if sent.Style != "ab-frame-1" || strings.Count(sent.HTML, "<rect ") != 2 || !strings.Contains(sent.HTML, "<h3>Visits</h3>") || !strings.Contains(sent.HTML, "checked against the rows") || !strings.Contains(sent.Text, "Mon 9") {
			t.Fatalf("saved record: %s", record)
		}
	}
}

func capturePairedVisualization(t *testing.T, id string, args map[string]any, saved any, results ...map[string]string) (pairedVisualizationFixture, pairedVisualizationFixture) {
	t.Helper()
	server := measuredServer(t, 0, 0)
	path, err := server.writers.OpenSession(id)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	publish := func(kind, run string, data any) {
		event := events.New(kind, id, run, data)
		event.TS = stamp.Format(time.RFC3339)
		stamp = stamp.Add(time.Second)
		server.bus.Publish(event)
	}
	publish(events.SessionCreated, "", map[string]any{"session": map[string]any{"id": id, "label": "Visualization fixture", "run": map[string]any{"status": "idle"}, "created_at": stamp.Format(time.RFC3339)}})
	ctx, cancel := context.WithCancel(context.Background())
	liveState, device := newPhoneStreamState(), &recordingDevice{}
	done := make(chan struct{})
	go func() { defer close(done); server.streamUnitsToDeviceOpening(ctx, device, nil, liveState) }()
	defer func() { cancel(); <-done }()
	device.waitFor(t, "paired join", func(unit map[string]any) bool {
		return unit["kind"] == "snapshot" && unit["session_id"] == id
	})
	open := func(requestID string, state *phoneStreamState, sink *recordingDevice) json.RawMessage {
		request := json.RawMessage(fmt.Sprintf(`{"v":1,"kind":"request","id":%q,"route":"chat.open","body":{"session_id":%q}}`, requestID, id))
		answer := server.dispatchAppMessage("fixture-device", request, state)
		if left := deliverPhoneAnswer(sink, server, requestID, answer, state); len(left) != 0 {
			t.Fatalf("paired response did not reach the transport: %s", left)
		}
		return request
	}
	request := open("fixture-open", liveState, device)
	const run, call = "fixture-run", "fixture-call"
	resolve := func(owner *session.Session, key string) (string, bool) {
		if owner == nil || owner.ID != id || len(results) == 0 {
			return "", false
		}
		value, ok := results[0][key]
		return value, ok
	}
	owner := &session.Session{ID: id}
	tasks, err := events.ParseTaskItems([]any{map[string]any{"text": "Read the fleet status", "status": "done"},
		map[string]any{"text": "Ask the two sites' contacts about power", "status": "doing"}, map[string]any{"text": "Recheck at 09:00", "status": "pending"}})
	if err != nil {
		t.Fatal(err)
	}
	owner.SetTaskItems(tasks)
	result := tools.CallDetail{Content: "Saved by the old form.", Metadata: map[string]any{"visualization": saved}}
	if saved == nil {
		result = tools.NewVisualization(resolve).CallDetailed(ctx, owner, args)
	}
	if result.Err != nil || result.Metadata["visualization"] == nil {
		t.Fatalf("visualization tool result: %v", result.Err)
	}
	publish(events.MessageAppended, "", events.MessageAppendData{Message: events.Message{ID: "fixture-message", Role: "user", Content: "Show a visualization of the sample regions."}})
	publish(events.RunStarted, run, map[string]any{"run_id": run, "user_message_id": "fixture-message"})
	publish(events.ModelRequest, run, map[string]any{"turn": 1})
	publish(events.ModelResponse, run, map[string]any{"turn": 1, "tool_calls": []events.ToolCall{{ID: call, Name: "visualization"}}})
	publish(events.ToolCallEvent, run, map[string]any{"turn": 1, "call_id": call, "name": "visualization", "args": args})
	publish(events.ToolResult, run, map[string]any{
		"turn": 1, "call_id": call, "name": "visualization", "ok": true, "operator_context": false,
		"untrusted": false, "ms": 1, "bytes": len(result.Content), "tokens": 8, "preview": result.Content,
		"visualization": result.Metadata["visualization"],
	})
	publish(events.ModelResponse, run, map[string]any{"turn": 2, "content": "North and South are shown in the sample."})
	publish(events.RunStopped, run, map[string]any{"run_id": run, "reason": "done", "turns": 2})
	current, _ := server.projector.CurrentChat(id, false)
	device.waitFor(t, "final chat patch", func(unit map[string]any) bool {
		data, _ := unit["data"].(map[string]any)
		cursor, _ := data["cursor"].(map[string]any)
		return unit["kind"] == "patch" && data["session_id"] == id && cursor["offset"] == float64(current.Cursor.Offset)
	})
	cancel()
	<-done
	fixture := pairedVisualizationFixture{Request: request}
	collect := func(target *pairedVisualizationFixture, recorded *recordingDevice, requestID string) {
		t.Helper()
		for _, unit := range recorded.units {
			if unit["kind"] != "patch" && (unit["kind"] != "response" || unit["id"] != requestID) {
				continue
			}
			raw, err := appCanonical(unit)
			if err != nil || len(raw) >= appWireMax {
				t.Fatalf("capture bytes: %d, error: %v", len(raw), err)
			}
			target.Units = append(target.Units, json.RawMessage(strings.ReplaceAll(string(raw), filepath.Base(path), id+".jsonl")))
		}
	}
	collect(&fixture, device, "fixture-open")
	server.SetProjection(projection.NewStore(), server.writers)
	reopened := &recordingDevice{}
	reopenedRequest := open("fixture-reopen", newPhoneStreamState(), reopened)
	reopenedFixture := pairedVisualizationFixture{Request: reopenedRequest}
	collect(&reopenedFixture, reopened, "fixture-reopen")
	if id == "fixture-diagram" {
		converted := false
		for _, raw := range fixture.Units {
			var unit struct {
				Kind string
				Data projection.Patch
			}
			if err := json.Unmarshal(raw, &unit); err != nil {
				t.Fatal(err)
			}
			if unit.Kind != "patch" {
				continue
			}
			before, _ := json.Marshal(unit.Data)
			if !bytes.Contains(before, []byte("ab-frame-1")) {
				continue
			}
			after, err := json.Marshal(server.displayPatch(unit.Data))
			if err != nil || !bytes.Contains(after, []byte("ab-frame-2")) {
				t.Fatalf("style of live patch: %s, %v", after, err)
			}
			untouched, _ := json.Marshal(unit.Data)
			if !bytes.Equal(untouched, before) {
				t.Fatal("mutated retained patch")
			}
			converted = true
		}
		if !converted {
			t.Fatal("missing live visualization patch")
		}
		raw, err := os.ReadFile(filepath.Join("..", "appmessage", "testdata", "visualization-look.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cases []struct {
			Accepts []string
			Style   string
		}
		if err = json.Unmarshal(raw, &cases); err != nil {
			t.Fatal(err)
		}
		state := newPhoneStreamState()
		for _, tc := range cases {
			body, _ := json.Marshal(map[string]any{"session_id": id, "accepts": tc.Accepts})
			answer := server.dispatchChatOpen(appRequestUnit{ID: "fixture-look", Body: body}, state)
			if !bytes.Contains(answer, []byte(`"style":"`+tc.Style+`"`)) || state.displaysFrames() != (tc.Style == "ab-frame-2") {
				t.Fatalf("accepts %v: %s", tc.Accepts, answer)
			}
		}
	}
	return fixture, reopenedFixture
}

func pairedVisualizationGolden(t *testing.T, name string, captured pairedVisualizationFixture) pairedVisualizationFixture {
	t.Helper()
	path := filepath.Join("..", "appmessage", "testdata", "visualization-"+name+".json")
	encoded, err := json.MarshalIndent(captured, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if os.Getenv("AGENTB_REFRESH_PAIRED_VISUALIZATION") == "1" {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	replay := func(raw []byte) string {
		t.Helper()
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			t.Fatal(err)
		}
		return compact.String()
	}
	if replay(want) != replay(encoded) {
		t.Fatalf("paired capture changed for %s", path)
	}
	var fixture pairedVisualizationFixture
	if err := json.Unmarshal(want, &fixture); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d units, %d JSON bytes", name, len(fixture.Units), len(want))
	return fixture
}

func pairedVisualizationFromUnits(t *testing.T, fixture pairedVisualizationFixture) []byte {
	t.Helper()
	var retained projection.Cursor
	var view json.RawMessage
	readRow := func(row projection.ChatEntry) {
		if row.Key != "tool:fixture-call" {
			return
		}
		if value := row.Result["visualization"]; value != nil {
			raw, err := appCanonical(value)
			if err != nil {
				t.Fatal(err)
			}
			view = raw
		}
	}
	for _, raw := range fixture.Units {
		var unit struct {
			Kind   string           `json:"kind"`
			Status int              `json:"status"`
			Data   projection.Patch `json:"data"`
			Body   struct {
				Snapshot projection.Snapshot `json:"snapshot"`
			} `json:"body"`
		}
		if err := json.Unmarshal(raw, &unit); err != nil {
			t.Fatal(err)
		}
		switch unit.Kind {
		case "response":
			if unit.Status != 200 || unit.Body.Snapshot.Cursor.Generation == "" {
				t.Fatal("fixture open must return a successful snapshot")
			}
			retained = unit.Body.Snapshot.Cursor
			for _, row := range unit.Body.Snapshot.Chat {
				readRow(row)
			}
		case "patch":
			if unit.Data.PreviousCursor != retained {
				t.Fatalf("fixture cursor gap: %+v to %+v", retained, unit.Data.PreviousCursor)
			}
			retained = unit.Data.Cursor
			for _, op := range unit.Data.Operations {
				if op.Op == "upsert" && op.Path == "/chat/tool:fixture-call" {
					var row projection.ChatEntry
					if err := json.Unmarshal(op.Value, &row); err != nil {
						t.Fatal(err)
					}
					readRow(row)
				}
			}
		default:
			t.Fatalf("unexpected paired unit %q", unit.Kind)
		}
	}
	if len(view) == 0 {
		t.Fatal("paired projection omitted the visualization")
	}
	return view
}
