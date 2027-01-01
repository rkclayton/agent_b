package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/cron"
	"harness/internal/session"
)

func TestCronjobListReturnsArrayThroughRegistry(t *testing.T) {
	manager := cron.New(t.TempDir(), time.Now, nil)
	registry := New(NewCronjob(manager))
	item := &session.Session{ToolsEnabled: map[string]bool{"cronjob": true}}
	for size := 0; size <= 2; size++ {
		outcome := registry.CallDetailed(t.Context(), item, "cronjob", map[string]any{"action": "list"})
		var jobs []cron.Job
		if err := json.Unmarshal([]byte(outcome.Content), &jobs); !outcome.OK || err != nil || len(jobs) != size || jobs == nil || size == 0 && outcome.Content != "[]" {
			t.Fatalf("list at %d: %+v, jobs=%v, err=%v", size, outcome, jobs, err)
		}
		if size < 2 {
			_, err := manager.Apply(t.Context(), cron.Args{Action: "create", Name: fmt.Sprintf("job %d", size), Schedule: "every 6h", Prompt: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCronjobHermesCallShape2qs(t *testing.T) {
	m := cron.New(t.TempDir(), func() time.Time { return time.Date(2026, 10, 6, 12, 0, 0, 0, time.Local) }, nil)
	tool := NewCronjob(m)
	item := &session.Session{ID: "fixture-chat", CreatedAt: time.Now(), ToolsEnabled: map[string]bool{"cronjob": true}}
	result, err := tool.Call(context.Background(), item, map[string]any{"action": "create", "schedule": "every 6h", "prompt": "check it", "deliver": "origin"})
	if err != nil || !strings.Contains(result, "created") || len(m.Jobs()) != 1 || strings.Contains(fmt.Sprint(tool.Schema()), "deliver") {
		t.Fatalf("result=%q jobs=%+v err=%v", result, m.Jobs(), err)
	}
	if got := tool.Name(); got != "cronjob" {
		t.Fatalf("name=%s", got)
	}
	if owner := m.Jobs()[0].Owner; owner == nil || owner.ID != item.ID || owner.CreatedAt != item.CreatedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("owner = %+v", owner)
	}
}

func TestLegacyJobDeliveryIgnored764(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "cron", "jobs.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"id":"0123456789abcdef","schedule":"every 6h","prompt":"fixture","deliver":"origin"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	jobs := cron.New(root, time.Now, nil).Jobs()
	raw, err := json.Marshal(jobs)
	if err != nil || len(jobs) != 1 || jobs[0].Prompt != "fixture" || strings.Contains(string(raw), "deliver") {
		t.Fatal(string(raw), err)
	}
}

func TestScheduledContextAloneRefusesCronjob2zc(t *testing.T) {
	ctx := context.Background()
	manager := cron.New(t.TempDir(), time.Now, nil)
	created, err := manager.Apply(ctx, cron.Args{Action: "create", Schedule: "in 1h", Prompt: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewCronjob(manager)
	args := map[string]any{"action": "remove", "job_id": created.Job.ID}
	for _, item := range []*session.Session{{Origin: "scheduled"}, {Origin: "delegate"}} {
		if _, err := tool.Call(session.WithScheduledRun(ctx), item, args); err == nil {
			t.Fatal("scheduled context changed a job")
		}
	}
	if _, err := tool.Call(ctx, &session.Session{Origin: "scheduled"}, args); err != nil {
		t.Fatal(err)
	}
	if len(cron.New(filepath.Dir(manager.Root()), time.Now, nil).Jobs()) != 0 {
		t.Fatal("removed job remains")
	}
}
