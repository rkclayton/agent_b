package chatstore

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Scan reads the directory tree itself; there is deliberately no second index.
func (s *Store) Scan() ([]Entry, error) {
	var entries []Entry
	err := filepath.WalkDir(s.root, func(path string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !item.IsDir() || path == s.root {
			return nil
		}
		metadata, err := ReadMetadata(path)
		if err == nil {
			entries = append(entries, Entry{Path: path, Metadata: metadata})
			return filepath.SkipDir
		}
		return nil
	})
	if os.IsNotExist(err) {
		return entries, nil
	}
	return entries, err
}

// Watch retains the full-snapshot API for callers that need a complete list.
func (s *Store) Watch(ctx context.Context, changed func([]Entry)) error {
	rows := map[string]Entry{}
	return s.WatchChanges(ctx, nil, func(reset bool, updates []Entry, removed []string) {
		if reset {
			clear(rows)
		}
		for _, path := range removed {
			delete(rows, path)
		}
		for _, entry := range updates {
			if entry.Metadata.ID != "" {
				rows[entry.Path] = entry
			} else {
				delete(rows, entry.Path)
			}
		}
		list := make([]Entry, 0, len(rows))
		for _, entry := range rows {
			list = append(list, entry)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
		changed(list)
	})
}

type watchedChatTree struct {
	readMetadata func(string) (Metadata, error)
	readDir      func(string) ([]os.DirEntry, error)
	root         string
	watcher      *fsnotify.Watcher
	children     map[string]map[string]bool
	rows         map[string]Entry
}

func (t *watchedChatTree) discover(path string, updates *[]Entry) error {
	if rel, err := filepath.Rel(t.root, path); err == nil && AppOwnedFolder(rel) {
		return nil
	}
	if _, exists := t.children[path]; exists {
		return nil
	}
	if err := t.watcher.AddWith(path, fsnotify.WithBufferSize(64*1024)); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	t.children[path] = map[string]bool{}
	if siblings := t.children[filepath.Dir(path)]; siblings != nil {
		siblings[path] = true
	}
	if metadata, err := t.readMetadata(path); err == nil {
		entry := Entry{Path: path, Metadata: metadata}
		t.rows[path] = entry
		*updates = append(*updates, entry)
		return nil
	}
	if path != t.root {
		*updates = append(*updates, Entry{Path: path})
	}
	dirs, err := t.readDir(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if dir.IsDir() {
			if err := t.discover(filepath.Join(path, dir.Name()), updates); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *watchedChatTree) forget(path string, removed *[]string) {
	for child := range t.children[path] {
		t.forget(child, removed)
	}
	*removed = append(*removed, path)
	delete(t.rows, path)
	delete(t.children, path)
	delete(t.children[filepath.Dir(path)], path)
	_ = t.watcher.Remove(path)
}

// watchFeed takes every notification and error off the watcher as it arrives, whatever the loop
// is doing. On Windows a registration (AddWith, Remove) is answered by the same reader that hands
// these over, so a loop that registers while the reader waits to hand one over would wait forever
// (item 37z). The queue is bounded; past the bound it is a lost-notification reset, as an overflow.
type watchFeed struct {
	mu     sync.Mutex
	events []fsnotify.Event
	errs   []error
	lost   bool
	ready  chan struct{}
	closed chan struct{}
}

const watchFeedLimit = 4096

func pumpWatcher(w *fsnotify.Watcher) *watchFeed {
	f := &watchFeed{ready: make(chan struct{}, 1), closed: make(chan struct{})}
	add := func(event *fsnotify.Event, err error) {
		f.mu.Lock()
		switch {
		case len(f.events)+len(f.errs) >= watchFeedLimit:
			f.lost = true
		case event != nil:
			f.events = append(f.events, *event)
		default:
			f.errs = append(f.errs, err)
		}
		f.mu.Unlock()
		select {
		case f.ready <- struct{}{}:
		default:
		}
	}
	go func() {
		defer close(f.closed)
		events, errs := w.Events, w.Errors
		for events != nil || errs != nil {
			select {
			case event, ok := <-events:
				if !ok {
					return
				}
				add(&event, nil)
			case err, ok := <-errs:
				if !ok {
					return
				}
				add(nil, err)
			}
		}
	}()
	return f
}

func (f *watchFeed) take() ([]fsnotify.Event, []error, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events, errs, lost := f.events, f.errs, f.lost
	f.events, f.errs, f.lost = nil, nil, false
	return events, errs, lost
}

// WatchChanges delivers only affected chat folders, except at registration
// and after lost notifications. Install each watch before enumerating children.
type TreeRefresh struct {
	Pause  chan struct{}
	Resume chan struct{}
	Paths  []string
	ChatID string
	Done   chan struct{}
}

func (s *Store) WatchChanges(ctx context.Context, refresh <-chan TreeRefresh, changed func(bool, []Entry, []string)) error {
	if err := os.MkdirAll(s.root, 0700); err != nil {
		return err
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	t := watchedChatTree{root: s.root, watcher: w, readMetadata: ReadMetadata, readDir: os.ReadDir, children: map[string]map[string]bool{}, rows: map[string]Entry{}}
	return t.watch(ctx, refresh, changed)
}

func (t *watchedChatTree) watch(ctx context.Context, refresh <-chan TreeRefresh, changed func(bool, []Entry, []string)) error {
	w := t.watcher
	reset := func() error {
		for path := range t.children {
			_ = w.Remove(path)
		}
		clear(t.children)
		clear(t.rows)
		var rows []Entry
		if err := t.discover(t.root, &rows); err != nil {
			return err
		}
		changed(true, rows, nil)
		return nil
	}
	if err := reset(); err != nil {
		return err
	}
	pending := map[string]bool{} // true means directory identity may have changed
	overflow := false
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	schedule := func() { timer.Reset(250 * time.Millisecond) }
	feed := pumpWatcher(w)
	onEvent := func(event fsnotify.Event) {
		if overflow {
			return
		}
		path := event.Name
		if filepath.Base(path) == MetadataFile {
			path = filepath.Dir(path)
			if _, known := t.children[path]; !known {
				return
			}
			if _, queued := pending[path]; !queued {
				pending[path] = false
			}
		} else {
			if !event.Has(fsnotify.Remove) && !event.Has(fsnotify.Rename) && !event.Has(fsnotify.Create) {
				return
			}
			if _, known := t.children[path]; !known {
				if !event.Has(fsnotify.Create) {
					return
				}
				if _, insideChat := t.rows[filepath.Dir(path)]; insideChat {
					return
				}
				info, err := os.Lstat(path)
				if err != nil || !info.IsDir() {
					return
				}
			}
			pending[path] = true
		}
		if len(pending) > 4096 {
			clear(pending)
			overflow = true
		}
		schedule()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case request := <-refresh:
			var removed []string
			var updates []Entry
			paths := append([]string(nil), request.Paths...)
			if request.ChatID != "" {
				for path, entry := range t.rows {
					if entry.Metadata.ID == request.ChatID {
						paths = append(paths, path)
						break
					}
				}
			}
			if request.Pause != nil {
				known := make([]string, 0, len(paths))
				for _, path := range paths {
					if path != t.root && t.children[path] != nil {
						known = append(known, path)
						t.forget(path, &removed)
					}
				}
				paths = known
				close(request.Pause)
				select {
				case <-request.Resume:
				case <-ctx.Done():
					return nil
				}
			}
			seen := map[string]bool{}
			for _, path := range paths {
				if seen[path] {
					continue
				}
				seen[path] = true
				if _, known := t.children[path]; known {
					t.forget(path, &removed)
				}
				if info, err := os.Lstat(path); err == nil && info.IsDir() {
					if err := t.discover(path, &updates); err != nil {
						return err
					}
				}
			}
			changed(false, updates, removed)
			close(request.Done)
		case <-feed.closed:
			return nil
		case <-feed.ready:
			events, errs, lost := feed.take()
			if lost {
				clear(pending)
				overflow = true
				schedule()
			}
			for _, event := range events {
				onEvent(event)
			}
			for _, watchErr := range errs {
				if errors.Is(watchErr, fsnotify.ErrEventOverflow) {
					clear(pending)
					overflow = true
					schedule()
				} else {
					log.Printf("chat tree watcher: %v", watchErr)
				}
			}
		case <-timer.C:
			if overflow {
				overflow = false
				if err := reset(); err != nil {
					return err
				}
				continue
			}
			var updates []Entry
			var removed []string
			for path, dirChanged := range pending {
				covered := false
				for parent := filepath.Dir(path); parent != t.root && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
					if pending[parent] {
						covered = true
						break
					}
				}
				if covered {
					continue
				}

				if dirChanged {
					if _, known := t.children[path]; known {
						t.forget(path, &removed)
					}
					if info, err := os.Lstat(path); err == nil && info.IsDir() {
						if err = t.discover(path, &updates); err != nil {
							return err
						}
					}
					continue
				}
				if meta, err := t.readMetadata(path); err == nil {
					for child := range t.children[path] {
						t.forget(child, &removed)
					}
					entry := Entry{path, meta}
					t.rows[path] = entry
					updates = append(updates, entry)
				} else if os.IsNotExist(err) {
					if _, known := t.rows[path]; known {
						t.forget(path, &removed)
						if info, statErr := os.Lstat(path); statErr == nil && info.IsDir() {
							if err := t.discover(path, &updates); err != nil {
								return err
							}
						}
					}
				}
			}
			clear(pending)
			if len(updates) > 0 || len(removed) > 0 {
				changed(false, updates, removed)
			}
		}
	}
}
