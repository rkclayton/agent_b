package web

import (
	"slices"
	"sync"

	"harness/internal/agent"
	"harness/internal/capturing"
	"harness/internal/events"
	"harness/internal/projection"
)

// The bus calls this before the durable append. Consult only the live owner,
// never load chat files on a publisher. The final message carries the answer
// for a mirror. Token deltas travel only in the projection.
func (s *Server) phoneEvent(e events.Event) bool {
	switch e.Type {
	case events.ModelDelta, events.SessionUpdated:
		return false
	case agent.PhotoRequested, agent.PhotoClosed, agent.NetworkRequested, agent.NetworkClosed, capturing.JobEvent, capturing.CaptureReviewEvent, events.SchedulesChanged:
		return true
	}
	if e.SessionID == "" {
		if slices.Contains(deviceSessionlessEvents, e.Type) {
			return true
		}
		s.phone.Stream.NoteDropped(e.Type)
		return false
	}
	if s.projector == nil {
		return false
	}
	row, found := s.projector.CurrentChat(e.SessionID, false)
	return found && row.Owner == "pc"
}

// At most 128 pending changes and a bounded spill of 512. A full first
// queue retains only the pending suffix, with no list replay. The open chat
// receives a stationary cursor after the spill as on older links. If even
// the reserve runs out the connection can still use the normal fresh join.
const (
	phoneQueueSize  = 128
	phoneSpillSize  = 512
	phoneMergeBytes = 32 << 10
)

type phoneChange struct {
	event       *events.Event
	patch       projection.Patch
	batch       *deviceTextBatch
	epoch       uint64
	size, count int
	checkpoint  bool
}

type phoneQueue struct {
	mu            sync.Mutex
	live          *phoneStreamState
	ready         chan struct{}
	pending       [phoneQueueSize + phoneSpillSize]phoneChange
	head, n       int
	patchOverflow bool
}

func newPhoneQueue(live *phoneStreamState) *phoneQueue {
	return &phoneQueue{live: live, ready: make(chan struct{}, 1)}
}

func (q *phoneQueue) push(change phoneChange) bool {
	if q.n == len(q.pending) {
		return false
	}
	change.checkpoint = change.checkpoint && q.n == phoneQueueSize
	q.pending[(q.head+q.n)%len(q.pending)] = change
	q.n++
	if q.n == 1 {
		q.ready <- struct{}{}
	}
	return true
}

func (q *phoneQueue) offerEvent(e events.Event) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.push(phoneChange{event: &e})
}

func (q *phoneQueue) offerPatch(p projection.Patch) bool {
	text := !p.LastSaidChanged && deviceTextPatch(p)
	var epoch uint64
	checkpoint := false
	if q.live != nil {
		q.live.mu.Lock()
		mode, session, prepared := q.live.mode, q.live.session, q.live.prepared
		epoch = q.live.epoch
		q.live.mu.Unlock()
		// An opening answer already supplies its own checkpoint.
		checkpoint = mode == 2 && session == p.SessionID
		if text && mode != 0 && session != p.SessionID {
			return true
		}
		// The answer's cursor may bisect a batch while chat.open is reading.
		if mode == 1 && !prepared {
			text = false
		}
	}
	change := phoneChange{patch: p, count: 1, epoch: epoch, checkpoint: checkpoint}
	if text {
		for _, op := range p.Operations {
			change.size += len(op.Value) + len(op.Path) + 1
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if text && q.n != 0 {
		tail := &q.pending[(q.head+q.n-1)%len(q.pending)]
		if tail.size > 0 && tail.epoch == epoch && tail.size+change.size <= phoneMergeBytes && tail.patch.SessionID == p.SessionID && tail.patch.Cursor == p.PreviousCursor {
			if tail.batch == nil {
				tail.batch = &deviceTextBatch{}
				tail.batch.add(tail.patch, "")
			}
			if tail.batch.add(p, "") {
				tail.size += change.size
				tail.patch.Cursor = p.Cursor
				tail.count++
				return true
			}
		}
	}
	ok := q.push(change)
	q.patchOverflow = !ok
	return ok
}

func (q *phoneQueue) patchFailure() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.patchOverflow {
		return "queue=patches reason=overflow"
	}
	return "queue=patches reason=stale"
}

// Only the delivery loop takes a change, after receiving ready. Finish any
// accumulated text outside the lock so publishers never wait for encoding.
func (q *phoneQueue) take() phoneChange {
	q.mu.Lock()
	item := q.pending[q.head]
	q.pending[q.head] = phoneChange{}
	q.head = (q.head + 1) % len(q.pending)
	q.n--
	if q.n != 0 {
		q.ready <- struct{}{}
	}
	q.mu.Unlock()
	if item.batch != nil {
		item.patch = item.batch.take()
	}
	return item
}
