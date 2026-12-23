package agent

import (
	"fmt"
	"strings"
	"testing"
)

func TestARunsRecordSaysItsModelInListedWords3cs(t *testing.T) {
	cfg, _, item, scheduler := schedulerFixtureAccounting(t, "http://127.0.0.1:1", "estimate")
	cfg.Connections[0].Model = `C:\models\Private-Qwen3-30B.gguf` // the slice is the scheduler's own
	cfg.Connections[0].Capabilities.Server = "llama.cpp"
	received, stop := scheduler.bus.Subscribe()
	defer stop()
	scheduler.mu.Lock()
	scheduler.publishRunStoppedLocked(item.ID, "r1", "done", "", 1, false, "")
	scheduler.mu.Unlock()
	data := (<-received).Data.(map[string]any)
	for key, want := range map[string]string{"model_class": "local", "model_family": "qwen", "size_band": "16-40B", "context_band": "32-64k", "server_kind": "llama.cpp"} {
		if data[key] != want {
			t.Errorf("%s = %v, want %s", key, data[key], want)
		}
	}
	if strings.Contains(fmt.Sprint(data), "Private") {
		t.Fatalf("the model's name is in the record: %v", data)
	}
}
