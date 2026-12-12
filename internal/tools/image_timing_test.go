package tools

import (
	"context"
	"errors"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/llm"
)

func TestImageTimePolicyFifthSuccessAppliesToNextJob(t *testing.T) {
	cfg := config.Config{}
	backend := ImageBackend{Kind: "model", Connection: &config.Connection{ID: "test", Model: "picture", RequestTimeoutS: 60}}
	policy := ResolveImagePolicy(cfg, backend, nil)
	if policy.TimeoutMS != 60_000 {
		t.Fatalf("default policy = %+v", policy)
	}
	series := config.ImageTiming{Route: policy.Route, Series: 1}
	cfg.Images.SetTiming(series)
	policy = ResolveImagePolicy(cfg, backend, nil)
	clock := time.Unix(0, 0)
	var timeout time.Duration
	var expire func()
	limit := func(ctx context.Context, duration time.Duration, cause error) (context.Context, context.CancelFunc) {
		timeout = duration
		job, cancel := context.WithCancelCause(ctx)
		expire = func() { cancel(cause) }
		return job, func() { cancel(nil) }
	}
	record := func(_ ImagePolicy, elapsed int64) (ImagePolicy, error) {
		series.Samples[series.Count] = elapsed
		series.Count++
		cfg.Images.SetTiming(series)
		return ResolveImagePolicy(cfg, backend, nil), nil
	}
	pixels := []llm.ImageResult{{Data: []byte("\x89PNG\r\n\x1a\n")}}
	run := func(ctx context.Context, elapsed time.Duration, failure error) error {
		_, _, err := runImageJob(ctx, policy, record, func(context.Context) ([]llm.ImageResult, error) {
			clock = clock.Add(elapsed)
			if expire != nil && elapsed >= timeout {
				expire()
			}
			return pixels, failure
		}, func() time.Time { return clock }, limit)
		return err
	}
	if err := run(context.Background(), 7*time.Minute, errors.New("provider rejected the job")); err == nil || series.Count != 0 {
		t.Fatalf("failed generation counted: count=%d err=%v", series.Count, err)
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err := run(stopped, 500*time.Millisecond, nil); !errors.Is(err, context.Canceled) || series.Count != 0 {
		t.Fatalf("canceled generation counted: count=%d err=%v", series.Count, err)
	}
	for index, sample := range []time.Duration{360001, 420000, 480000, 540000, 600000} {
		if err := run(context.Background(), sample*time.Millisecond, nil); err != nil || timeout != 0 {
			t.Fatalf("learning job %d: timeout=%s err=%v", index+1, timeout, err)
		}
		policy = ResolveImagePolicy(cfg, backend, nil)
	}
	if policy.Learning || policy.AverageMS != 480000.2 || policy.TimeoutMS != 528001 {
		t.Fatalf("calibrated policy = %+v", policy)
	}
	if err := run(context.Background(), 528000*time.Millisecond, nil); err != nil || timeout != 528001*time.Millisecond {
		t.Fatalf("job just inside learned limit: timeout=%s err=%v", timeout, err)
	}
	if err := run(context.Background(), 528002*time.Millisecond, nil); !errors.Is(err, errImageDeadline) {
		t.Fatalf("job past learned limit: err=%v", err)
	}
	other := backend
	other.Connection = &config.Connection{ID: "test", Model: "another-picture-model", RequestTimeoutS: 60}
	if changed := ResolveImagePolicy(cfg, other, nil); changed.Route == policy.Route || changed.TimeoutMS != 60_000 {
		t.Fatalf("another model inherited the policy: %+v", changed)
	}
}
