package projection

import (
	"harness/internal/events"
	"slices"
)

// Keep only consecutive durable patches. A gap costs a first screen, never
// a second projection of the journal. Slots rotate independently of chat count.
const recentChats = 32
const recentDepth = 32
const recentBytes = 16 << 10

type recentChain struct {
	seed        *Snapshot
	patches     [recentDepth]Patch
	next, count int
}

type recentChanges struct {
	chains map[string]*recentChain
	ids    [recentChats]string
	next   int
}

// Before the first subscriber a new chat has no projected state. Keep only
// its small opening cut, so early edits can still be served as patches.
// Bulk imports and long histories stay lazy until their first snapshot.
func (r *recentChanges) beforeSubscription(event events.Event, cursor Cursor) {
	id := event.SessionID
	c := r.chains[id]
	if cursor.Offset > recentBytes || (c != nil && c.count == recentDepth) {
		if c != nil {
			c.seed = nil
		}
		return
	}
	var previous Snapshot
	if event.Type == events.SessionCreated {
		previous = Empty(id)
	} else if c != nil && c.seed != nil && c.seed.Cursor.Generation == cursor.Generation && c.seed.Cursor.Offset < cursor.Offset {
		previous = *c.seed
		c.seed = nil
	} else {
		return
	}
	next, p, err := nextLive(previous, Record{Cursor: cursor, Event: event})
	if err != nil {
		return
	}
	r.add(p)
	if chain := r.chains[id]; chain != nil {
		chain.seed = &next
	}
}

// Caller holds Store.mu. Live patches are immutable once published.
func (r *recentChanges) add(p Patch) {
	id := p.SessionID
	if p.Transient || id == "" {
		return
	}
	size := 0
	for _, op := range p.Operations {
		size += 64 + len(op.Path) + len(op.Op) + cap(op.Value)
		if size > recentBytes {
			return
		}
	}
	c := r.chains[id]
	if c == nil {
		if r.chains == nil {
			r.chains = make(map[string]*recentChain)
		}
		delete(r.chains, r.ids[r.next])
		r.ids[r.next] = id
		r.next = (r.next + 1) % recentChats
		c = new(recentChain)
		r.chains[id] = c
	}
	c.seed = nil
	p.Operations = slices.Clone(p.Operations)
	c.patches[c.next] = p
	c.next = (c.next + 1) % recentDepth
	c.count = min(c.count+1, recentDepth)
}

func (r *recentChanges) forget(id string) {
	delete(r.chains, id)
	for i, v := range r.ids {
		if v == id {
			r.ids[i] = ""
		}
	}
}

// RecentPatches returns a complete chain from have through the captured
// boundary. Later appends belong to the live stream.
func (s *Store) RecentPatches(id string, have, end Cursor) []Patch {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.recent.chains[id]
	if c == nil || have.Generation != end.Generation || have.Offset >= end.Offset {
		return nil
	}
	var out []Patch
	for i := c.count; i > 0; i-- {
		p := c.patches[(c.next+recentDepth-i)%recentDepth]
		if p.PreviousCursor != have {
			continue
		}
		out = append(out, p)
		have = p.Cursor
		if have == end {
			return out
		}
	}
	return nil
}
