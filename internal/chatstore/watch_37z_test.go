package chatstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Item 37z: a refresh registers new folders with the watcher while the watcher's own reader may be
// waiting to hand over a notification or an error. On Windows the registration is answered by
// that same reader, so the two must never wait on each other: the reader's notifications are
// taken off it whatever the loop is doing.
func TestRefreshRegistersWhileTheWatcherHasSomethingToDeliver37z(t *testing.T) {
	s := New(t.TempDir())
	paused, err := s.Create("s1", "fixture-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.Create("s2", "fixture-2", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	refresh := make(chan TreeRefresh)
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.WatchChanges(ctx, refresh, func(reset bool, _ []Entry, _ []string) {
			if reset {
				select {
				case started <- struct{}{}:
				default:
				}
			}
		})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the watch loop did not end")
		}
	}()
	<-started
	for round := range 3 {
		request := TreeRefresh{Pause: make(chan struct{}), Resume: make(chan struct{}), Done: make(chan struct{})}
		// a paused refresh re-registers the chat it paused, as a move or a restore does
		request.Paths = []string{paused}
		refresh <- request
		<-request.Pause
		// while the loop is paused the watched tree changes past the watcher's own small buffer, so
		// its reader is left holding a notification it cannot hand over (an error is the same send)
		for i := range 120 {
			if err := os.WriteFile(filepath.Join(chat, fmt.Sprintf("note-%d-%d", round, i)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(200 * time.Millisecond)
		close(request.Resume)
		select {
		case <-request.Done:
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: the refresh is waiting on the watcher's registration while the watcher waits to deliver", round)
		}
	}
}
