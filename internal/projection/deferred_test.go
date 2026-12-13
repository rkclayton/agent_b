package projection

import (
	"sync"
	"testing"
	"time"
)

func TestDeferredProjectionDoesNotBlockOtherChats(t *testing.T) {
	store := NewStore()
	blocked, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	store.SeedChatList(Snapshot{ID: "waiting", Label: "Waiting"}, func() (Snapshot, error) {
		close(blocked)
		<-release
		return Snapshot{ID: "waiting", Label: "Old transcript"}, nil
	})
	store.SeedChatList(Snapshot{ID: "healthy"}, func() (Snapshot, error) {
		return Snapshot{ID: "healthy", Cursor: Cursor{Generation: "retained", Offset: 1}}, nil
	})
	finished := make(chan bool, 1)
	go func() {
		_, found, _ := store.OpenDeferred("waiting")
		finished <- found
	}()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("fixture did not open the waiting transcript")
	}
	checked := make(chan bool, 1)
	go func() {
		list := store.CurrentList("-")
		value, found, err := store.OpenDeferred("healthy")
		store.Delete("waiting")
		checked <- len(list) == 2 && found && err == nil && value.Cursor.Offset == 1
	}()
	select {
	case ok := <-checked:
		if !ok {
			t.Fatal("the unrelated list or transcript was missing")
		}
	case <-time.After(time.Second):
		t.Fatal("the pending read blocked another chat")
	}
	// Closing the barrier after deletion must not restore the stale transcript.
	unblock()
	select {
	case found := <-finished:
		if found {
			t.Fatal("a pending read returned a deleted chat")
		}
	case <-time.After(time.Second):
		t.Fatal("the pending read did not finish")
	}
	if _, ok := store.CurrentChat("waiting", true); ok {
		t.Fatal("deleted chat remains visible")
	}
}
