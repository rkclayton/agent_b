package web

import (
	"context"
	"path/filepath"
	"sort"
	"sync"

	"harness/internal/chatstore"
	"harness/internal/session"
)

type chatState struct {
	mu      sync.RWMutex
	store   *chatstore.Store
	entries map[string]chatstore.Entry
	folders map[string]bool
	refresh chan chatstore.TreeRefresh
	watchMu sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
}

func (s *chatState) reset(root string, registry *session.Registry) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	s.stopLocked()
	s.mu.Lock()
	s.entries = nil
	s.folders = nil
	s.store = chatstore.New(root)
	s.mu.Unlock()
	s.startLocked(registry)
}

func (s *chatState) storeSnapshot() *chatstore.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store
}

func (s *chatState) lockForMutation() func() {
	s.watchMu.Lock()
	return s.watchMu.Unlock
}

func (s *chatState) count() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return int64(len(s.entries))
}

func (s *chatState) stopLocked() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		<-s.done
	}
	s.cancel, s.done = nil, nil
}

func (s *chatState) startLocked(registry *session.Registry) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	done := make(chan struct{})
	s.done = done
	s.refresh = make(chan chatstore.TreeRefresh)
	go func() {
		defer close(done)
		_ = s.store.WatchChanges(ctx, s.refresh, func(reset bool, entries []chatstore.Entry, removed []string) {
			s.mu.Lock()
			if reset || s.entries == nil {
				s.entries = map[string]chatstore.Entry{}
				s.folders = map[string]bool{}
			}
			for _, path := range removed {
				delete(s.entries, path)
				delete(s.folders, path)
			}
			for _, entry := range entries {
				if entry.Metadata.ID == "" {
					delete(s.entries, entry.Path)
					s.folders[entry.Path] = true
				} else {
					s.entries[entry.Path] = entry
					delete(s.folders, entry.Path)
				}
			}
			s.mu.Unlock()
			registry.ReconcileChatHomes(entries)
		})
	}()
}

// cachedFolders returns false while the initial watch registration is pending.
func (s *chatState) cachedFolders() ([]string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.folders == nil {
		return nil, false
	}
	rows := make([]string, 0, len(s.folders))
	for path := range s.folders {
		if rel, err := filepath.Rel(s.store.Root(), path); err == nil {
			rows = append(rows, filepath.ToSlash(rel))
		}
	}
	sort.Strings(rows)
	return rows, true
}

func (s *chatState) cachedEntries() ([]chatstore.Entry, error) {
	s.mu.RLock()
	if s.entries == nil {
		store := s.store
		s.mu.RUnlock()
		if store == nil {
			return nil, nil
		}
		return store.Scan()
	}
	rows := make([]chatstore.Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		rows = append(rows, entry)
	}
	s.mu.RUnlock()
	return rows, nil
}

// Called while holding watchMu, so the reply belongs to the same profile.
func (s *chatState) refreshMutation(id string, paths ...string) {
	if s.done == nil {
		return
	}
	request := chatstore.TreeRefresh{Paths: paths, ChatID: id, Done: make(chan struct{})}
	select {
	case s.refresh <- request:
	case <-s.done:
		return
	}
	select {
	case <-request.Done:
	case <-s.done:
	}
}

// A Windows directory watch holds a handle that can prevent a folder rename.
// Pause only the affected subtree for the filesystem operation.
func (s *chatState) pauseMutation(id string, paths ...string) func() {
	request := chatstore.TreeRefresh{Paths: paths, ChatID: id, Done: make(chan struct{}), Pause: make(chan struct{}), Resume: make(chan struct{})}
	if s.done == nil {
		return func() {}
	}
	select {
	case s.refresh <- request:
	case <-s.done:
		return func() {}
	}
	select {
	case <-request.Pause:
	case <-s.done:
		return func() {}
	}
	return func() {
		close(request.Resume)
		select {
		case <-request.Done:
		case <-s.done:
		}
	}
}
