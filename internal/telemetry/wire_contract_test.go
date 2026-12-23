package telemetry_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/stats"
	"harness/internal/telemetry"
)

func TestSentRecordsMatchDocumentVectorsOnWire35m(t *testing.T) {
	vectors := map[string]map[string]any{}
	blocks := regexp.MustCompile("(?s)`{3}json vector:[^\\n]+\\n(.*?)`{3}")
	for _, name := range []string{"TELEMETRY.md", "telemetry-trace.md"} {
		doc, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range blocks.FindAllSubmatch(doc, -1) {
			var fields map[string]any
			if err := json.Unmarshal(block[1], &fields); err != nil {
				t.Fatal(err)
			}
			kind, _ := fields["type"].(string)
			if _, exists := vectors[kind]; !exists {
				vectors[kind] = fields
			}
		}
	}
	id := telemetry.NewInstallID()
	if !regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$").MatchString(id) {
		t.Fatal("sender did not create a v4 install_id")
	}
	var captured []byte
	sender := telemetry.New(telemetry.Options{InstallID: id, AgentVersion: "v1.0.0", DataRoot: t.TempDir(), Transport: func(_ context.Context, body []byte) error { captured = append([]byte(nil), body...); return nil }})
	if sender == nil {
		t.Fatal("sender failed to start")
	}
	defer sender.Close()
	check := func(t *testing.T, want, data map[string]any) {
		t.Helper()
		kind := want["type"].(string)
		at := want["at"].(string)
		captured = nil
		if !sender.Observe(kind, at, data) {
			t.Fatalf("did not collect %s", kind)
		}
		sender.Flush()
		var batch struct {
			Schema  int
			ID      string `json:"install_id"`
			Version string `json:"agent_version"`
			OS      string
			SentAt  time.Time `json:"sent_at"`
			Events  []map[string]any
		}
		if err := json.Unmarshal(captured, &batch); err != nil {
			t.Fatal(err)
		}
		if batch.Schema != 1 || batch.ID != id || batch.Version != "v1.0.0" || batch.OS != platformWord() || batch.SentAt.IsZero() || len(batch.Events) != 1 {
			t.Fatal("unexpected envelope")
		}
		if !reflect.DeepEqual(batch.Events[0], want) {
			t.Errorf("wire event differs: got %v, want %v", batch.Events[0], want)
		}
	}
	for _, kind := range telemetry.ClassifiedTypes() {
		if class, _ := telemetry.Classify(kind); !class.Sent {
			continue
		}
		t.Run(kind, func(t *testing.T) {
			want := vectors[kind]
			if want == nil {
				t.Fatalf("sent type %s needs a wire vector", kind)
			}
			data := maps.Clone(want)
			delete(data, "type")
			delete(data, "at")
			if kind == "run.stopped" {
				// The live tally publishes RunOutcome.Fields with nested time buckets.
				b, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				var outcome stats.RunOutcome
				if err = json.Unmarshal(b, &outcome); err != nil {
					t.Fatal(err)
				}
				if err = json.Unmarshal(b, &outcome.Time); err != nil {
					t.Fatal(err)
				}
				data = outcome.Fields()
				for _, key := range []string{"reason", "turns", "model_class"} {
					data[key] = want[key]
				}
			}
			check(t, want, data)
		})
	}
	for _, tool := range config.FullToolset() {
		t.Run("tool/"+tool, func(t *testing.T) {
			want := map[string]any{"type": "tool.result", "at": "2026-12-01T00:00:00Z", "name": tool, "ok": true, "ms": float64(2)}
			if tool == "ask_photo" || tool == "agent_skill" || tool == "ask_network" {
				// The shared contract keeps this name local until receiver admission.
				captured = nil
				if sender.Observe("tool.result", want["at"].(string), maps.Clone(want)) {
					t.Fatal("an unadmitted tool name was collected")
				}
				sender.Flush()
				if len(captured) != 0 {
					t.Fatal("an unadmitted tool name was sent")
				}
				return
			}
			check(t, want, maps.Clone(want))
		})
	}
	for _, class := range []string{"exit_nonzero", "invalid_args", "not_found", "timeout", "denied", "too_large", "internal"} {
		t.Run("failure/"+class, func(t *testing.T) {
			want := map[string]any{"type": "tool.result", "at": "2026-12-01T00:00:00Z", "name": "shell", "ok": false, "class": class, "ms": float64(2)}
			check(t, want, maps.Clone(want))
		})
	}
}

// platformWord is the receiver's word for the platform the test runs on.
func platformWord() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}
