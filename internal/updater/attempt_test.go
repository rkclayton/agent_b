package updater

import (
	"maps"
	"testing"
)

func TestReplayStallAtRingCapacity(t *testing.T) {
	root := t.TempDir()
	for range pendingSlots + 1 {
		RecordStall(root, "v1.92.0", "1.92.1", "run_in_progress")
	}
	want := map[string]any{"from": "v1.92.0", "to": "v1.92.1", "reason": "run_in_progress"}
	var acknowledgements []func()
	if !ReplayAttempts(root, func(kind, at string, data map[string]any, ack func()) bool {
		if kind != "update.stall" || at == "" || !maps.Equal(data, want) {
			t.Fatalf("retained event %q %q %+v", kind, at, data)
		}
		acknowledgements = append(acknowledgements, ack)
		return true
	}) || len(acknowledgements) != pendingSlots {
		t.Fatalf("replayed %d entries, want %d", len(acknowledgements), pendingSlots)
	}
	for _, ack := range acknowledgements {
		ack()
	}
	ReplayAttempts(root, func(kind, at string, data map[string]any, ack func()) bool {
		t.Fatalf("replayed acknowledged event %q %q", kind, at)
		return false
	})
}
