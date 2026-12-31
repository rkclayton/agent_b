package capturing

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/capture"
)

const maxIndexedCaptures = 8192
const maxIndexedCaptureText = 32 << 20

type routeReviewEntry struct {
	Item    RouteReviewItem `json:"item"`
	Pairing string          `json:"pairing,omitempty"`
	Search  string          `json:"search,omitempty"`
	Cursor  string          `json:"cursor"`
	Stamp   time.Time       `json:"stamp"`
}

type routeReviewIndex struct {
	root         string
	entries      map[string]routeReviewEntry
	pending      map[string]*routeReviewEntry
	loaded       chan struct{}
	bytes        int
	pendingBytes int
	needs        int
	overflow     bool
	dirty        bool
	lastWrite    time.Time
}

func (c *Captures) openReviewIndex(ctx context.Context, root string, now time.Time) (*routeReviewIndex, error) {
	c.reviewMu.Lock()
	index := c.review
	if index != nil && index.root == root {
		c.reviewMu.Unlock()
		select {
		case <-index.loaded:
			return index, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	index = &routeReviewIndex{root: root, loaded: make(chan struct{}), pending: map[string]*routeReviewEntry{}}
	c.review = index
	c.reviewMu.Unlock()
	entries := &routeReviewIndex{entries: map[string]routeReviewEntry{}}
	fromDisk := entries.readDisk(root)
	var err error
	if fromDisk {
		err = reconcileReviewDisk(ctx, root, now, entries)
	} else {
		entries = &routeReviewIndex{entries: map[string]routeReviewEntry{}}
		err = walkReviewEntries(ctx, root, now, func(entry routeReviewEntry) bool {
			entries.put(entry.Item.ID, &entry)
			return !entries.overflow
		})
	}
	c.reviewMu.Lock()
	defer c.reviewMu.Unlock()
	index.entries, index.bytes, index.needs = entries.entries, entries.bytes, entries.needs
	index.overflow = index.overflow || entries.overflow
	receivedChanges := len(index.pending) != 0
	for id, entry := range index.pending {
		index.put(id, entry)
	}
	index.pending = nil
	if err != nil {
		index.overflow = true
		index.entries = nil
		if c.review == index {
			c.review = nil
		}
	} else if !index.overflow && (!fromDisk || entries.dirty || receivedChanges) {
		index.lastWrite = time.Now()
		index.dirty = index.writeDisk(root) != nil
	}
	close(index.loaded)
	return index, err
}

func (index *routeReviewIndex) put(id string, entry *routeReviewEntry) {
	if index.overflow {
		index.entries = nil
		return
	}
	if old, ok := index.entries[id]; ok {
		index.bytes -= len(old.Search)
		if old.needs() {
			index.needs--
		}
	}
	if entry == nil {
		delete(index.entries, id)
		return
	}
	index.entries[id] = *entry
	index.bytes += len(entry.Search)
	if entry.needs() {
		index.needs++
	}
	if len(index.entries) > maxIndexedCaptures || index.bytes > maxIndexedCaptureText {
		index.entries = nil
		index.overflow = true
	}
}

func (entry routeReviewEntry) needs() bool {
	return entry.Item.Status == "inbox" || entry.Item.Status == "taken_back"
}

func (c *Captures) updateReviewIndex(root, id string, now time.Time) {
	c.reviewMu.Lock()
	defer c.reviewMu.Unlock()
	index := c.review
	if index == nil || index.root != root || index.overflow {
		return
	}
	entry, err := readReviewEntry(root, id, now)
	var update *routeReviewEntry
	if err == nil {
		update = &entry
	}
	if index.pending != nil {
		if previous := index.pending[id]; previous != nil {
			index.pendingBytes -= len(previous.Search)
		}
		index.pending[id] = update
		if update != nil {
			index.pendingBytes += len(update.Search)
		}
		if len(index.pending) > maxIndexedCaptures || index.pendingBytes > maxIndexedCaptureText {
			index.pending, index.overflow = nil, true
		}
		return
	}
	index.put(id, update)
	if !index.overflow && !index.dirty {
		index.dirty = index.appendDisk(root, id, update) != nil
	}
}

func walkReviewEntries(ctx context.Context, root string, now time.Time, visit func(routeReviewEntry) bool) error {
	dir, err := os.Open(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) {
				continue
			}
			if row, err := readReviewEntry(root, id, now); err == nil && !visit(row) {
				return nil
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func readReviewEntry(root, id string, now time.Time) (routeReviewEntry, error) {
	var destination capture.Destination
	if raw, err := os.ReadFile(filepath.Join(root, id, "destination.json")); err == nil {
		_ = json.Unmarshal(raw, &destination)
	}
	item, state, err := routeReviewItem(root, id, "", now, nil)
	if err != nil {
		return routeReviewEntry{}, err
	}
	if destination.Chat != "" {
		destination.Pairing = ""
	}
	var search strings.Builder
	search.WriteString(item.Name + "\x00" + item.Kind + "\x00" + item.Destination)
	if draft := state.Draft; draft != nil {
		for _, value := range draft.Fields.Values {
			search.WriteByte(0)
			search.WriteString(value)
		}
	}
	info, err := os.Stat(filepath.Join(root, id))
	if err != nil {
		return routeReviewEntry{}, err
	}
	return routeReviewEntry{Item: item, Pairing: destination.Pairing, Search: strings.ToLower(search.String()), Cursor: reviewCursor(item), Stamp: info.ModTime()}, nil
}
