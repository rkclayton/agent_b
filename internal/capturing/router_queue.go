package capturing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"harness/internal/capture"
	"harness/internal/events"
	"harness/internal/skills"
)

const routerQueueEntry = 33

// The queue is on disk, with one entry in memory while work is in flight.
// A cursor advances only after an entry has a terminal result.
type captureRouter struct {
	mu          sync.Mutex
	stop        context.CancelFunc
	done        chan struct{}
	wake        chan struct{}
	kindMu      sync.Mutex
	kinds       []skills.Skill
	kindProfile string
	kindUntil   time.Time
}

func (c *Captures) startRouter() {
	r := &c.router
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop != nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	r.stop, r.done, r.wake = stop, make(chan struct{}), make(chan struct{}, 1)
	go c.runRouter(ctx, r.done, r.wake)
}

func (r *captureRouter) close() {
	r.mu.Lock()
	stop, done := r.stop, r.done
	r.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

func (c *Captures) AutoRouteEnabled() bool {
	return len(c.cachedRouteKinds(c.deps())) != 0
}

func (c *Captures) cachedRouteKinds(d Deps) []skills.Skill {
	r := &c.router
	r.kindMu.Lock()
	defer r.kindMu.Unlock()
	if d.Kinds == nil {
		return nil
	}
	now := time.Now()
	if r.kindProfile != d.Profile || !now.Before(r.kindUntil) {
		r.kinds = d.Kinds()
		r.kindProfile, r.kindUntil = d.Profile, now.Add(3*time.Second)
	}
	return r.kinds
}

func (c *Captures) InvalidateRouteKinds() {
	r := &c.router
	r.kindMu.Lock()
	r.kindUntil = time.Time{}
	r.kindMu.Unlock()
}
func (c *Captures) EnqueueCapture(root, id string) error {
	r := &c.router
	r.mu.Lock()
	defer r.mu.Unlock()
	if !capture.ValidID(id) {
		return errors.New("invalid router capture id")
	}
	marker := filepath.Join(root, id, "router-queued")
	if _, err := os.Stat(marker); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	queue, err := os.OpenFile(filepath.Join(root, "router.queue"), os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	stat, err := queue.Stat()
	if err == nil && stat.Size()%routerQueueEntry != 0 {
		err = queue.Truncate(stat.Size() - stat.Size()%routerQueueEntry)
	}
	if err == nil {
		_, err = io.WriteString(queue, id+"\n")
	}
	if err = errors.Join(err, queue.Sync(), queue.Close()); err != nil {
		return err
	}
	if err := WriteMetadata(marker, []byte("queued\n")); err != nil {
		return err
	}
	if r.wake != nil {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (r *captureRouter) next(root string) (string, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cursor := filepath.Join(root, "router.cursor")
	var offset int64
	raw, err := os.ReadFile(cursor)
	if err == nil {
		offset, err = strconv.ParseInt(string(raw), 10, 64)
		if err != nil || offset < 0 || offset%routerQueueEntry != 0 {
			return "", 0, errors.New("invalid capture router cursor")
		}
	} else if !os.IsNotExist(err) {
		return "", 0, err
	}
	q, err := os.OpenFile(filepath.Join(root, "router.queue"), os.O_RDWR, 0600)
	if os.IsNotExist(err) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	defer q.Close()
	var entry [routerQueueEntry]byte
	if _, err := q.ReadAt(entry[:], offset); err == io.EOF {
		// Only reset at the end of a drained queue, while holding its writer.
		// Reset the cursor first. A crash before truncation merely replays
		// already completed ids, which retain their outcome.
		if offset != 0 {
			if err := WriteMetadata(cursor, []byte("0")); err != nil {
				return "", 0, err
			}
			if err := q.Truncate(0); err != nil {
				return "", 0, err
			}
		}
		return "", 0, nil
	} else if err != nil {
		return "", 0, err
	}
	id := string(entry[:32])
	if entry[32] != '\n' || !capture.ValidID(id) {
		return "", 0, errors.New("invalid capture router queue entry")
	}
	return id, offset, nil
}

func (c *Captures) runRouter(ctx context.Context, done chan<- struct{}, wake <-chan struct{}) {
	defer close(done)
	var root string
	stopWarm := func() {}
	defer func() { stopWarm() }()
	var lastSweep time.Time
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		wait := time.Minute
		current := c.Root()
		if root != current {
			stopWarm()
			root = current
			lastSweep = time.Time{}
			stopWarm = c.startReviewIndex(ctx, root)
			c.recoverRouteRemovals(ctx, root)
			c.recoverRouterQueue(ctx, root)
		}
		c.compactReviewIndex(root)
		if now := time.Now(); now.Sub(lastSweep) >= 24*time.Hour {
			lastSweep = now
			c.expireRoutedPhotos(ctx, root, now)
		}
		id, offset, err := c.router.next(root)
		if err != nil {
			log.Print("capture router step=queue class=unavailable")
		} else if id != "" {
			if retry := c.routeOne(ctx, root, id, time.Now()); retry > 0 {
				wait = retry
			} else if ctx.Err() == nil {
				if err := WriteMetadata(filepath.Join(root, "router.cursor"), []byte(strconv.FormatInt(offset+routerQueueEntry, 10))); err == nil {
					wait = 0
				} else {
					log.Print("capture router step=cursor class=unavailable")
				}
			}
		}
		timer.Reset(wait)
	}
}

func (c *Captures) startReviewIndex(ctx context.Context, root string) func() {
	warmContext, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go c.warmReviewIndex(warmContext, root, done)
	return func() {
		cancel()
		<-done
	}
}

func (c *Captures) warmReviewIndex(ctx context.Context, root string, done chan<- struct{}) {
	defer close(done)
	start := time.Now()
	if _, err := c.openReviewIndex(ctx, root, start); err != nil {
		if ctx.Err() == nil {
			log.Printf("capture review step=index_read class=unavailable duration_ms=%d", time.Since(start).Milliseconds())
		}
		return
	}
	if bus := c.deps().Bus; bus != nil && ctx.Err() == nil {
		bus.PublishTransient(events.New(CaptureReviewEvent, "", "", CaptureReviewNotice{}))
	}
}

func (c *Captures) recoverRouterQueue(ctx context.Context, root string) {
	dir, err := os.Open(root)
	if err != nil {
		return
	}
	defer dir.Close()
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) {
				continue
			}
			folder := filepath.Join(root, id)
			if _, err := os.Stat(filepath.Join(folder, "router-change.json")); err == nil {
				if err := c.queueRouteMutation(root, id); err != nil {
					log.Print("capture review step=recovery_queue class=unavailable")
				}
				continue
			}
			raw, err := os.ReadFile(filepath.Join(folder, "destination.json"))
			var dest capture.Destination
			if err != nil || json.Unmarshal(raw, &dest) != nil || !dest.Automatic {
				continue
			}
			if err := c.EnqueueCapture(root, id); err != nil {
				log.Print("capture router step=recover class=unavailable")
			}
		}
		if err != nil {
			return
		}
	}
}

func routerWaitReason(issue routeIssue) string {
	return fmt.Sprintf("Waiting: %s", issue.Detail)
}
