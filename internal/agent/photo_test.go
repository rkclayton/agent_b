package agent

import (
	"context"
	"strconv"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
)

func TestPhotoQuestionTimeoutReacquiresModelSlot(t *testing.T) {
	gate := NewGate(events.NewBus(), func() config.Config { return config.Config{} })
	released, restored := 0, 0
	gate.setModelHooks(func(string, string) { released++ }, func(ctx context.Context, _, _ string) error {
		restored++
		return ctx.Err()
	})
	item := &session.Session{ID: "fixture-chat"}
	got, files, err := gate.WaitPhoto(t.Context(), item, "fixture-run", "model-call", "Photograph the label.", "fixture-phone", 25*time.Millisecond)
	if err != nil || got != "timeout" || len(files) != 0 || released != 1 || restored != 1 ||
		len(gate.PendingPhotos("fixture-phone")) != 0 {
		t.Fatalf("timeout did not reopen the model slot: %q %v slot=%d/%d", got, err, released, restored)
	}
}

func TestPhotoQuestionPendingCapacity(t *testing.T) {
	gate := NewGate(events.NewBus(), func() config.Config { return config.Config{} })
	gate.photos = make(map[string]*approvalWait, pendingPhotoLimit)
	for i := range pendingPhotoLimit {
		key := strconv.Itoa(i)
		gate.photos[key] = &approvalWait{photo: &photoWait{request: PhotoRequest{ID: key, Pairing: "fixture-phone"}}}
	}
	if got := len(gate.PendingPhotos("fixture-phone")); got != pendingPhotoLimit {
		t.Fatalf("pending photo count %d", got)
	}
	got, _, err := gate.WaitPhoto(t.Context(), &session.Session{ID: "fixture-extra"}, "fixture-run", "fixture-call", "Photograph it.", "fixture-phone", time.Minute)
	if err != nil || got != "Too many photo requests are waiting." {
		t.Fatalf("an overflow request could wait: %q %v", got, err)
	}
}
