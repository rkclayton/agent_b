package web

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPhoneOpenConcurrentCache847(t *testing.T) {
	var c appRequestCache
	var group sync.WaitGroup
	entered := make(chan struct{}, appRequestLimit)
	release := make(chan struct{})
	var calls atomic.Int32
	start := time.Now()
	spawn := func(id string) {
		group.Add(1)
		go func() {
			defer group.Done()
			answer, _ := c.open("pairing", id, func() []byte {
				calls.Add(1)
				entered <- struct{}{}
				<-release
				return []byte(id)
			})
			if string(answer) != id {
				t.Error("wrong answer")
			}
		}()
	}
	for i := range appRequestLimit {
		spawn(fmt.Sprint(i))
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range appRequestLimit {
		select {
		case <-entered:
		case <-timer.C:
			close(release)
			group.Wait()
			t.Fatal("opens serialized")
		}
	}
	for range 30 {
		spawn("0")
	}
	close(release)
	group.Wait()
	if calls.Load() != appRequestLimit || len(c.pending) != 0 || len(c.entries) != appRequestLimit {
		t.Fatal("lost or duplicated request", calls.Load())
	}
	t.Logf("%d concurrent misses and 30 duplicate opens: %s", appRequestLimit, time.Since(start))
}
