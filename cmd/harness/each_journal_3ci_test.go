package main

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestEachJournalReadsEveryOneAndNeverMoreThanThreeAtOnce3ci(t *testing.T) {
	paths := make([]string, 40)
	var running, most, done atomic.Int32
	seen := make([]bool, len(paths))
	eachJournal(paths, func(index int, _ string) {
		now := running.Add(1)
		for {
			before := most.Load()
			if now <= before || most.CompareAndSwap(before, now) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		seen[index] = true
		running.Add(-1)
		done.Add(1)
	})
	if done.Load() != int32(len(paths)) || most.Load() != 3 {
		t.Fatalf("visited %d of %d, most at once %d", done.Load(), len(paths), most.Load())
	}
	for index, ok := range seen {
		if !ok {
			t.Fatalf("journal %d was not read", index)
		}
	}
}
