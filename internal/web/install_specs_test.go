package web

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"

	"harness/internal/events"
	"harness/internal/telemetry"
)

func TestInstallSpecsAreBandsAndStayHere3cs(t *testing.T) {
	server, _, writers, _, cfg, _ := consoleServer(t)
	defer writers.Close()
	cfg.Telemetry.Enabled = false
	asked := 0
	server.detectLocal = func(context.Context) (any, error) {
		asked++
		return map[string]any{"gpus": []map[string]any{{"vendor": "Intel", "name": "a private name", "vram_bytes": 1 << 30}, {"vendor": "NVIDIA", "vram_bytes": int64(24) << 30}}}, nil
	}
	if got := server.installSpecs(); len(got) != 0 || asked != 0 {
		t.Fatalf("telemetry is off and the machine was read: %v", got)
	}
	server.mu.Lock()
	server.cfg.Telemetry.Enabled = true
	server.mu.Unlock()
	got := server.installSpecs()
	if len(got) != 7 || got["arch"] == "" || got["account"] != "none" || got["cores_band"] == "unknown" {
		t.Fatalf("install specs: %v", got)
	}
	if runtime.GOOS == "windows" && (got["gpu_vendor"] != "nvidia" || got["vram_band"] != "16-24" || got["memory_band"] == "unknown") {
		t.Fatalf("install specs: %v", got)
	}
	// the intake does not admit them yet: none of it leaves
	class, _ := telemetry.Classify(events.AppStart)
	if sent := telemetry.Pick(class, got); len(sent) != 0 {
		t.Fatalf("sent before the intake admits it: %v", sent)
	}
	if text, _ := json.Marshal(got); len(text) > 250 {
		t.Fatalf("unbounded: %s", text)
	}
}
