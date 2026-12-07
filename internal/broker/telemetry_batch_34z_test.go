package broker

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/events"
	"harness/internal/recorder"
	"harness/internal/telemetry"
)

// Item 34z check 3: a disposable run, wired as the app wires it (internal/web: the broker
// client's OnTelemetry and the recorder's sink both feed the sender), with a phone that
// goes direct and a command confirmation answered "Run once". The batch the sender would
// post is logged for the report and must carry direct.attempt and approval.wait with
// its additions.
func TestADisposableRunsBatchCarriesTheDirectAndApprovalRecords34z(t *testing.T) {
	var mu sync.Mutex
	var bodies [][]byte
	sender := telemetry.New(telemetry.Options{
		InstallID: "11111111-2222-4333-8444-555555555555", DataRoot: t.TempDir(), AgentVersion: "v0.0.0-test",
		Transport: func(_ context.Context, body []byte) error {
			mu.Lock()
			bodies = append(bodies, append([]byte(nil), body...))
			mu.Unlock()
			return nil
		},
	})
	t.Cleanup(sender.Close)
	observe := func(kind string, data map[string]any) {
		sender.Observe(kind, time.Now().UTC().Format(time.RFC3339Nano), data)
	}

	b := newStandIn(t)
	replies := make(chan string, 4)
	agent, device := linkDirectVia(t, b, Dial(b.address), true, true, echoPrefix, func(plaintext []byte) { replies <- string(plaintext) },
		func(agent *Client) { agent.OnTelemetry(observe) })
	waitRoute(t, agent, device, "direct", 10*time.Second)

	record := recorder.New()
	record.Settle = 10 * time.Millisecond
	record.SetSink(observe)
	bus := events.NewBus()
	bus.SetObserver(record.Observe)
	bus.Publish(events.New(events.RunStarted, "c1", "r1", nil))
	bus.Publish(events.New(events.ApprovalRequired, "c1", "r1", map[string]any{"call_id": "k1", "name": "shell.operator_override",
		"args": map[string]any{"untrusted_operator_confirmation": true, "outside_kind": "web_page", "purpose": "to read the log"}}))
	bus.Publish(events.New(events.ApprovalDecided, "c1", "r1", map[string]any{"call_id": "k1", "decision": "once"}))
	bus.Publish(events.New(events.RunStopped, "c1", "r1", map[string]any{"reason": "done"}))
	time.Sleep(300 * time.Millisecond) // the recorder's settle
	sender.Flush()

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) == 0 {
		t.Fatal("no batch")
	}
	found := map[string]map[string]any{}
	for _, body := range bodies {
		var batch struct {
			Events []map[string]any `json:"events"`
		}
		if err := json.Unmarshal(body, &batch); err != nil {
			t.Fatal(err)
		}
		for _, event := range batch.Events {
			kind, _ := event["type"].(string)
			if kind == "direct.attempt" || kind == "approval.wait" {
				found[kind] = event
				line, _ := json.Marshal(event)
				t.Logf("%s", line)
			}
		}
	}
	attempt, wait := found["direct.attempt"], found["approval.wait"]
	if attempt == nil || attempt["stage"] != "route_pinned" || attempt["fell_back"] != false {
		t.Fatalf("direct.attempt = %v", attempt)
	}
	if wait == nil || wait["outcome"] != "once" || wait["outside_kind"] != "web_page" || wait["purpose_present"] != true {
		t.Fatalf("approval.wait = %v", wait)
	}
	for _, body := range bodies {
		if strings.Contains(string(body), "to read the log") {
			t.Fatal("the purpose sentence left the machine")
		}
	}
}
