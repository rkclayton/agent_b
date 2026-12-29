// Package chats owns the chat list: the stored tree of chats and folders, its
// categories and archive, and the operations that create, move, rename and delete
// chats. The web server and a paired phone call the same operations here.
package chats

import (
	"context"
	"path/filepath"
	"sort"
	"sync"

	"harness/internal/agent"
	"harness/internal/chatstore"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
	"harness/internal/tools"
)

// Deps is what the chat operations use from the rest of the program.
type Deps struct {
	Bus       *events.Bus
	Projector *projection.Store
	Writers   *events.Writers
	Runner    *agent.Runner
	Scheduler *agent.Scheduler
	Schedules *cron.Manager
	FileUndo  *tools.FileUndoStore
	// Root is the profile's chats folder.
	Root string
	// View is the projection and its writers, read under the server's lock.
	View            func() (*projection.Store, *events.Writers)
	DefaultAgent    func() string
	NewChatFallback func(agentID, role string) string
	// RemoveCaptures removes the capture copies a chat put in workspace.
	RemoveCaptures func(workspace string, item *session.Session) error
}

// Refusal is an operation refused. An operation answers with a status and a JSON
// body, or an error: a Refusal is answered with its status, its words and the field
// they name; any other error is a 500 about the chats.
type Refusal struct {
	Status         int
	Message, Field string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(status int, message, field string) error {
	return &Refusal{Status: status, Message: message, Field: field}
}

// actionError is a chat action's failure: a paired phone gets no detail.
func actionError(paired bool, status int, err error) error {
	if paired {
		return refuse(status, "could not complete the chat action", "chats")
	}
	return refuse(status, err.Error(), "chats")
}

// Chats is one profile's chat list. Its zero value has no store and answers with
// the empty list.
type Chats struct {
	mu          sync.RWMutex
	store       *chatstore.Store
	registry    *session.Registry
	entries     map[string]chatstore.Entry
	folders     map[string]bool
	phoneLabels map[string]string
	refresh     chan chatstore.TreeRefresh
	watchMu     sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	deleteMu    sync.Mutex
	host        func() Deps
}

// Use names where the operations find the rest of the program, read at each call.
func (s *Chats) Use(host func() Deps) { s.host = host }

func (s *Chats) deps() Deps {
	if s.host == nil {
		return Deps{}
	}
	return s.host()
}

// Reset opens the chat store at root for registry and watches it.
func (s *Chats) Reset(root string, registry *session.Registry) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	s.stopLocked()
	s.mu.Lock()
	s.entries = nil
	s.folders = nil
	s.phoneLabels = nil
	s.store = chatstore.New(root)
	s.registry = registry
	s.mu.Unlock()
	s.startLocked(registry)
}

// SetStore uses store without a watch, as a server with no live profile does.
func (s *Chats) SetStore(store *chatstore.Store) {
	s.mu.Lock()
	s.phoneLabels = nil
	s.store = store
	s.mu.Unlock()
}

// Stop ends the watch.
func (s *Chats) Stop() {
	s.watchMu.Lock()
	s.stopLocked()
	s.watchMu.Unlock()
}

func (s *Chats) Store() *chatstore.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.store
}

// LockMutation holds the watch still for one change to the tree.
func (s *Chats) LockMutation() func() {
	s.watchMu.Lock()
	return s.watchMu.Unlock
}

// LockDeletion holds off deleting any chat while it is held.
func (s *Chats) LockDeletion() func() {
	s.deleteMu.Lock()
	return s.deleteMu.Unlock
}

func (s *Chats) Count() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return int64(len(s.entries))
}

func (s *Chats) stopLocked() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.done != nil {
		<-s.done
	}
	s.cancel, s.done = nil, nil
}

func (s *Chats) startLocked(registry *session.Registry) {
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
func (s *Chats) cachedFolders() ([]string, bool) {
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

func (s *Chats) cachedEntries() ([]chatstore.Entry, error) {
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
func (s *Chats) refreshMutation(id string, paths ...string) {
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
func (s *Chats) pauseMutation(id string, paths ...string) func() {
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
