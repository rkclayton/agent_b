package modelinstall

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAnInstalledModelGrowsOnlyWhenAsked3de(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "model.gguf")
	if err := os.WriteFile(model, ggufFixture(t, "qwen", 131072, 2, 2, 64, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(ContextSizing{WeightsBytes: 1 << 20, AvailableBytes: 8 << 30})
	if err := os.WriteFile(filepath.Join(root, "context-sizing.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewController(nil)
	defer c.Close()
	stops, starts := 0, []Spec{}
	c.find = func(Spec) (*managedProcess, error) { return nil, nil }
	c.launch = func(s Spec) (*managedProcess, error) {
		starts = append(starts, s)
		return &managedProcess{stop: func() error { stops++; return nil }, exited: func() bool { return false }}, nil
	}
	c.health = func(context.Context, Spec) error { return nil }
	spec := Spec{ID: "installed-local", Root: root, Executable: filepath.Join(root, "server"), Args: []string{"-m", model, contextArgument, "32768"}}
	if err := c.Configure(spec); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(context.Background(), spec.ID); err != nil {
		t.Fatal(err)
	}
	if got := c.Larger(spec.ID); got != 131072 {
		t.Fatalf("larger = %d", got)
	}
	if stops != 0 || len(starts) != 1 {
		t.Fatal("asking about a larger size touched the model")
	}
	release, err := c.Acquire(context.Background(), spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.StartLarger(spec.ID); err == nil || stops != 0 {
		t.Fatalf("a model in use was restarted: %v", err)
	}
	release()
	if got, err := c.StartLarger(spec.ID); err != nil || got != 131072 {
		t.Fatalf("restart = %d, %v", got, err)
	}
	for deadline := time.Now().Add(10 * time.Second); c.State(spec.ID).State != "running"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the model did not come back")
		}
	}
	if stops != 1 || len(starts) != 2 || starts[1].Args[3] != "131072" {
		t.Fatalf("stops %d, starts %+v", stops, starts)
	}
	if c.Larger(spec.ID) != 0 {
		t.Fatal("the largest size still offers a larger one")
	}
	saved, err := os.ReadFile(filepath.Join(root, "managed-model.json"))
	var kept Spec
	if err != nil || json.Unmarshal(saved, &kept) != nil || kept.Args[3] != "131072" {
		t.Fatalf("saved %s, %v", saved, err)
	}
}
