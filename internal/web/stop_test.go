package web

import (
	"context"
	"testing"

	"harness/internal/config"
	"harness/internal/connections"
	"harness/internal/events"
)

func TestStopAllCancelsEveryInFlightProbe(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	server := newTestServer(t, &cfg, "", "", RuntimeRoots{}, events.NewBus())
	firstContext, firstCancel := context.WithCancel(context.Background())
	secondContext, secondCancel := context.WithCancel(context.Background())
	server.checks.ProbeCancels["first"] = &connections.ProbeRun{Cancel: firstCancel}
	server.checks.ProbeCancels["second"] = &connections.ProbeRun{Cancel: secondCancel}
	server.cancelProbes("", true)
	for name, ctx := range map[string]context.Context{"first": firstContext, "second": secondContext} {
		select {
		case <-ctx.Done():
		default:
			t.Fatalf("%s probe was not canceled", name)
		}
	}
}

func TestFinishingOldProbeCannotDropNewProbeCancellation(t *testing.T) {
	cfg := config.Defaults(t.TempDir())
	server := newTestServer(t, &cfg, "", "", RuntimeRoots{}, events.NewBus())
	old := &connections.ProbeRun{Cancel: func() {}}
	current := &connections.ProbeRun{Cancel: func() {}}
	server.checks.ProbeCancels["local"] = current
	server.checks.ClearProbe("local", old)
	if server.checks.ProbeCancels["local"] != current {
		t.Fatal("old probe completion removed the current probe")
	}
}
