package web

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/tools"
)

func TestImageLearningPersistsAtMostFiveConcurrentCompletions(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	backend := tools.ImageBackend{Kind: "model", Connection: &config.Connection{ID: "fixture", Model: "image", RequestTimeoutS: 120}}
	route := tools.ResolveImagePolicy(cfg, backend, nil).Route
	cfg.Images.SetTiming(config.ImageTiming{Route: route, Series: 2})
	path := filepath.Join(root, "harness.json")
	bus := events.NewBus()
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Workspace: root}, bus)
	policy := tools.ResolveImagePolicy(cfg, backend, nil)
	stale := policy
	stale.Series--
	if _, err := server.RecordImageSample(stale, 10); err != nil {
		t.Fatal(err)
	}
	var jobs sync.WaitGroup
	for range 8 {
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			if _, err := server.RecordImageSample(policy, (420001 * time.Millisecond).Nanoseconds()); err != nil {
				t.Error(err)
			}
		}()
	}
	jobs.Wait()
	saved, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	calibrated := tools.ResolveImagePolicy(*saved, backend, nil)
	if calibrated.Learning || calibrated.Samples != 5 || calibrated.AverageMS != 420001 || calibrated.TimeoutMS != 462002 {
		t.Fatalf("reopened policy = %+v", calibrated)
	}
}
