package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

type pairedVisualizationCell struct {
	Text   string `json:"text"`
	Number bool   `json:"number,omitempty"`
}

// The fixtures use the real visualization formatter, projector, and paired
// sender. A fresh projector reads the durable journal for the reopened view.
func TestPairedVisualizationFixtures(t *testing.T) {
	rows := []any{
		map[string]any{"region": "North", "planned": 12, "actual": 9, "identifier": "007", "reading": json.Number("12.2500")},
		map[string]any{"region": "South", "planned": 8, "actual": 11, "identifier": "008"},
	}
	for _, test := range []struct {
		name, view string
		args       map[string]any
		fields     []string
		want       [][]*pairedVisualizationCell
		rows       []any
	}{
		{
			name: "chart", view: "bar",
			args:   map[string]any{"label": "region", "value": "planned", "value2": "actual"},
			fields: []string{"Region", "Planned", "Actual"},
			want: [][]*pairedVisualizationCell{
				{{Text: "North"}, {Text: "12", Number: true}, {Text: "9", Number: true}},
				{{Text: "South"}, {Text: "8", Number: true}, {Text: "11", Number: true}},
			},
		},
		{
			name: "table", view: "table",
			args:   map[string]any{"fields": []any{"region", "identifier", "reading"}},
			fields: []string{"Region", "Identifier", "Reading"},
			want: [][]*pairedVisualizationCell{
				{{Text: "North"}, {Text: "007"}, {Text: "12.2500", Number: true}},
				{{Text: "South"}, {Text: "008"}, nil},
			},
		},
		{
			name: "line", view: "line", args: map[string]any{"title": "Visits"},
			fields: []string{"Day", "Visits"},
			rows: []any{
				map[string]any{"day": "2026-04-03", "visits": 9},
				map[string]any{"day": "2026-04-04", "visits": 12},
			},
			want: [][]*pairedVisualizationCell{
				{{Text: "2026-04-03"}, {Text: "9", Number: true}},
				{{Text: "2026-04-04"}, {Text: "12", Number: true}},
			},
		},
		{
			name: "pie", view: "pie", args: map[string]any{"title": "Channel share"},
			fields: []string{"Channel", "Visits"},
			rows: []any{
				map[string]any{"channel": "Direct", "visits": 9},
				map[string]any{"channel": "Referral", "visits": 3},
			},
			want: [][]*pairedVisualizationCell{
				{{Text: "Direct"}, {Text: "9", Number: true}},
				{{Text: "Referral"}, {Text: "3", Number: true}},
			},
		},
		{
			name: "timeline", view: "timeline", args: map[string]any{"title": "Outage"},
			fields: []string{"At", "Event"},
			rows: []any{
				map[string]any{"at": "2026-04-03T11:00:00.123", "event": "Recovered"},
				map[string]any{"at": "2026-04-03T08:00:00", "event": "Detected"},
			},
			want: [][]*pairedVisualizationCell{
				{{Text: "2026-04-03T08:00:00"}, {Text: "Detected"}},
				{{Text: "2026-04-03T11:00:00.123"}, {Text: "Recovered"}},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			chosen := test.rows
			if chosen == nil {
				chosen = rows
			}
			test.args["view"], test.args["sample_rows"] = test.view, chosen
			test.args["column_labels"] = map[string]any{"region": "Region", "planned": "Planned", "actual": "Actual", "identifier": "Identifier", "reading": "Reading"}
			live, reopened := capturePairedVisualization(t, "fixture-"+test.name, test.args)
			live = pairedVisualizationGolden(t, test.name+"-live", live)
			reopened = pairedVisualizationGolden(t, test.name+"-reopened", reopened)
			liveView := pairedVisualizationFromUnits(t, live)
			reopenedView := pairedVisualizationFromUnits(t, reopened)
			if !bytes.Equal(liveView, reopenedView) {
				t.Fatalf("live and reopened visualization differ:\n%s\n%s", liveView, reopenedView)
			}
			var view struct {
				View   string                       `json:"view"`
				Fields []string                     `json:"fields"`
				Rows   [][]*pairedVisualizationCell `json:"rows"`
				Loaded int                          `json:"loaded"`
				Sample bool                         `json:"sample"`
			}
			if err := json.Unmarshal(liveView, &view); err != nil {
				t.Fatal(err)
			}
			if view.View != test.view || !view.Sample || view.Loaded != 2 || !reflect.DeepEqual(view.Fields, test.fields) || !reflect.DeepEqual(view.Rows, test.want) {
				t.Fatalf("fixture did not preserve the exact bounded values: %s", liveView)
			}
		})
	}
}

func TestPairedVisualizationComposition37k(t *testing.T) {
	args := map[string]any{"view": "table", "result_id": "fixture-source", "composition": map[string]any{
		"version":  1,
		"html":     `<section layout="columns"><h2>Device readings</h2><ab-value ref="current"/><ab-table ref="detail"/></section>`,
		"bindings": []map[string]any{{"id": "current", "result_id": "fixture-source", "field": "temperature", "row": 0, "unit": "unit"}},
		"components": []map[string]any{{"id": "detail", "result_id": "fixture-source", "options": map[string]any{
			"view": "table", "fields": []string{"station", "temperature", "unit"},
		}}},
	}}
	results := map[string]string{"fixture-source": `{"status":200,"body":[{"station":"007","temperature":-7.250,"unit":"C"}]}`}
	live, reopened := capturePairedVisualization(t, "fixture-composition", args, results)
	live = pairedVisualizationGolden(t, "composition-live", live)
	reopened = pairedVisualizationGolden(t, "composition-reopened", reopened)
	view := pairedVisualizationFromUnits(t, live)
	if !bytes.Equal(view, pairedVisualizationFromUnits(t, reopened)) {
		t.Fatal("reopened composition differs from the live patch")
	}
	var payload struct {
		View        string                       `json:"view"`
		Rows        [][]*pairedVisualizationCell `json:"rows"`
		Composition struct {
			Version int `json:"version"`
			Slots   map[string]struct {
				Value  *pairedVisualizationCell `json:"value"`
				Status string                   `json:"status"`
			} `json:"slots"`
		} `json:"composition"`
	}
	if err := json.Unmarshal(view, &payload); err != nil {
		t.Fatal(err)
	}
	slot := payload.Composition.Slots["current"]
	if payload.View != "table" || payload.Composition.Version != 1 || slot.Value == nil || slot.Value.Text != "-7.250" ||
		slot.Status != "checked" || len(payload.Rows) != 5 || payload.Rows[0][2].Text != "Device readings" || payload.Rows[1][2].Text != "-7.250" ||
		payload.Rows[2][2].Text != "007" || !payload.Rows[1][2].Number {
		t.Fatalf("wire fallback or composition lost exact values: %s", view)
	}
}

func capturePairedVisualization(t *testing.T, id string, args map[string]any, results ...map[string]string) (pairedVisualizationFixture, pairedVisualizationFixture) {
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
	result := tools.NewVisualization(resolve).CallDetailed(ctx, &session.Session{ID: id}, args)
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
