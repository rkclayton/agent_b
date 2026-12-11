package chatstore

import (
	"context"
	"fmt"
	"github.com/fsnotify/fsnotify"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestWatcherReadsOnlyChangedChatAndReconcilesOverflow528(t *testing.T) {
	s := New(t.TempDir())
	var target string
	for i := 0; i < 120; i++ {
		path, err := s.Create(fmt.Sprintf("s%d", i), fmt.Sprintf("fixture-%d", i), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if i == 60 {
			target = path
		}
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var reads, walks atomic.Int32
	tree := watchedChatTree{root: s.root, watcher: w, children: map[string]map[string]bool{}, rows: map[string]Entry{},
		readMetadata: func(path string) (Metadata, error) { reads.Add(1); return ReadMetadata(path) },
		readDir:      func(path string) ([]os.DirEntry, error) { walks.Add(1); return os.ReadDir(path) },
	}
	type change struct {
		reset bool
		n     int
	}
	seen := make(chan change, 8)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- tree.watch(ctx, nil, func(reset bool, updates []Entry, removed []string) { seen <- change{reset, len(updates)} })
	}()
	defer func() { cancel(); <-done }()
	wait := func(reset bool, want int) {
		t.Helper()
		select {
		case actual := <-seen:
			if actual != (change{reset, want}) {
				t.Fatalf("unexpected batch %+v", actual)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("watch timed out")
		}
	}
	wait(true, 120)
	reads.Store(0)
	walks.Store(0)
	row, err := ReadMetadata(target)
	if err != nil {
		t.Fatal(err)
	}
	row.Label = "edited"
	if err := WriteMetadata(target, row); err != nil {
		t.Fatal(err)
	}
	wait(false, 1)
	if reads.Load() != 1 || walks.Load() != 0 {
		t.Fatalf("one edit: metadata=%d directory walks=%d", reads.Load(), walks.Load())
	}
	w.Errors <- fsnotify.ErrEventOverflow
	wait(true, 120)
	if reads.Load() != 122 || walks.Load() != 1 {
		t.Fatalf("overflow: metadata=%d directory walks=%d", reads.Load(), walks.Load())
	}
}
