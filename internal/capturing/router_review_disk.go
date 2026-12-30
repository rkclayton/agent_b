package capturing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"harness/internal/capture"
	"harness/internal/tools"
)

const reviewDiskName = "review-index.jsonl"
const maxReviewDisk = 64 << 20

type routeReviewDiskRow struct {
	Version int               `json:"v,omitempty"`
	ID      string            `json:"id,omitempty"`
	Entry   *routeReviewEntry `json:"entry,omitempty"`
}

func (index *routeReviewIndex) readDisk(root string) bool {
	file, err := os.Open(filepath.Join(root, reviewDiskName))
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > maxReviewDisk {
		return false
	}
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 8192), capture.MaxRecordBytes)
	var header routeReviewDiskRow
	if !lines.Scan() || json.Unmarshal(lines.Bytes(), &header) != nil || header.Version != 1 {
		return false
	}
	for lines.Scan() {
		var row routeReviewDiskRow
		if json.Unmarshal(lines.Bytes(), &row) != nil || !capture.ValidID(row.ID) || row.Entry != nil && row.Entry.Item.ID != row.ID {
			return false
		}
		index.put(row.ID, row.Entry)
		if index.overflow {
			return false
		}
	}
	return lines.Err() == nil
}

func reconcileReviewDisk(ctx context.Context, root string, now time.Time, index *routeReviewIndex) error {
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	seen := make(map[string]struct{}, len(index.entries))
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(128)
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) {
				continue
			}
			if len(seen) >= maxIndexedCaptures {
				index.entries, index.overflow = nil, true
				return nil
			}
			seen[id] = struct{}{}
			info, infoErr := entry.Info()
			if previous, ok := index.entries[id]; ok && infoErr == nil && previous.Stamp.Equal(info.ModTime()) {
				continue
			}
			if current, err := readReviewEntry(root, id, now); err == nil {
				index.put(id, &current)
			} else {
				index.put(id, nil)
			}
			index.dirty = true
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	for id := range index.entries {
		if _, ok := seen[id]; !ok {
			index.put(id, nil)
			index.dirty = true
		}
	}
	return ctx.Err()
}

func (index *routeReviewIndex) writeDisk(root string) error {
	file, err := os.CreateTemp(root, ".capture-review-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writer := bufio.NewWriter(file)
	encoder := json.NewEncoder(writer)
	if err = encoder.Encode(routeReviewDiskRow{Version: 1}); err == nil {
		for id, entry := range index.entries {
			if err = encoder.Encode(routeReviewDiskRow{ID: id, Entry: &entry}); err != nil {
				break
			}
		}
	}
	if err = errors.Join(err, writer.Flush(), file.Sync(), file.Close()); err != nil {
		return err
	}
	return tools.AtomicReplace(file.Name(), filepath.Join(root, reviewDiskName))
}

func (index *routeReviewIndex) appendDisk(root, id string, entry *routeReviewEntry) error {
	file, err := os.OpenFile(filepath.Join(root, reviewDiskName), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() >= maxReviewDisk {
		return errors.New("the capture review index needs refreshing")
	}
	if err := json.NewEncoder(file).Encode(routeReviewDiskRow{ID: id, Entry: entry}); err != nil {
		return err
	}
	return file.Sync()
}

func (c *Captures) compactReviewIndex(root string) {
	c.reviewMu.Lock()
	defer c.reviewMu.Unlock()
	if index := c.review; index != nil && index.root == root && index.pending == nil && index.dirty && !index.overflow {
		now := time.Now()
		if now.Sub(index.lastWrite) < time.Minute {
			return
		}
		index.lastWrite = now
		err := index.writeDisk(root)
		index.dirty = err != nil
		if err != nil && !os.IsNotExist(err) {
			log.Printf("capture review step=index_write class=unavailable duration_ms=%d", time.Since(now).Milliseconds())
		}
	}
}

func (c *Captures) ReviewBadgeSnapshot() (int, bool) {
	root := c.Root()
	if !c.reviewMu.TryLock() {
		return 0, false
	}
	defer c.reviewMu.Unlock()
	if c.review == nil || c.review.root != root || c.review.pending != nil || c.review.overflow {
		return 0, false
	}
	return c.review.needs, true
}
