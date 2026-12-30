package capturing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"harness/internal/capture"
	"harness/internal/events"
)

type routeRemoval struct {
	Entry   routeHistory `json:"entry"`
	Pairing string       `json:"pairing"`
	Rev     uint64       `json:"rev"`
	Offset  *int64       `json:"offset,omitempty"`
}

func (c *Captures) startRouteRemoval(root, folder, id, who string, now time.Time) error {
	state, err := readRouteState(folder)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var destination capture.Destination
	if raw, err := os.ReadFile(filepath.Join(folder, "destination.json")); err == nil {
		_ = json.Unmarshal(raw, &destination)
	}
	dir := filepath.Join(root, "router-removals")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, id)
	if raw, err := os.ReadFile(path); err == nil {
		var previous routeRemoval
		if err := json.Unmarshal(raw, &previous); err != nil {
			return errors.New("the saved removal is unreadable")
		}
		return c.finishRouteRemoval(root, path, &previous)
	} else if !os.IsNotExist(err) {
		return err
	}
	entry := newRouteHistory(id, "remove_started", who, state.Draft, nil, now)
	entry.Operation = capture.NewID()
	pending := routeRemoval{Entry: entry, Pairing: destination.Pairing, Rev: state.Revision + 1}
	if err := writeRouteHistory(root, entry); err != nil {
		return err
	}
	if err := writeRouteJSON(path, pending); err != nil {
		return err
	}
	return c.finishRouteRemoval(root, path, &pending)
}

func (c *Captures) finishRouteRemoval(root, path string, pending *routeRemoval) error {
	id := pending.Entry.ID
	if !capture.ValidID(id) || id != filepath.Base(path) {
		return errors.New("the saved removal id does not match")
	}
	if _, err := os.Stat(filepath.Join(root, id)); err == nil {
		if err := RemoveIndex(root, id); err != nil {
			return err
		}
		if err := Finish(root, id); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	info, err := os.Stat(filepath.Join(root, "history.jsonl"))
	if err != nil {
		return err
	}
	entry := pending.Entry
	entry.Step = "removed_from_inbox"
	if pending.Offset == nil {
		offset := info.Size()
		pending.Offset = &offset
		if err := writeRouteJSON(path, pending); err != nil {
			return err
		}
	}
	written, err := routeHistoryContains(root, *pending.Offset, entry.Operation, entry.Step)
	if err != nil {
		return err
	}
	if !written {
		if err := writeRouteHistory(root, entry); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	c.updateReviewIndex(root, id, time.Now())
	if bus := c.deps().Bus; bus != nil {
		bus.PublishTransient(events.New(CaptureReviewEvent, "", "", CaptureReviewNotice{ID: id, Pairing: pending.Pairing, Revision: pending.Rev}))
	}
	return nil
}

func routeHistoryContains(root string, offset int64, operation, step string) (bool, error) {
	file, err := os.Open(filepath.Join(root, "history.jsonl"))
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || offset < 0 || offset > info.Size() {
		return false, errors.New("the capture history changed")
	}
	dec := json.NewDecoder(io.NewSectionReader(file, offset, info.Size()-offset))
	for {
		var entry routeHistory
		if err := dec.Decode(&entry); err == io.EOF {
			return false, nil
		} else if err != nil {
			return false, err
		}
		if entry.Operation == operation && entry.Step == step {
			return true, nil
		}
	}
}

func (c *Captures) recoverRouteRemovals(ctx context.Context, root string) {
	dir := filepath.Join(root, "router-removals")
	entries, err := os.Open(dir)
	if err != nil {
		return
	}
	defer entries.Close()
	for ctx.Err() == nil {
		batch, readErr := entries.ReadDir(64)
		for _, entry := range batch {
			if !entry.Type().IsRegular() || !capture.ValidID(entry.Name()) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			var pending routeRemoval
			if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &pending) != nil {
				log.Print("capture review step=removal_recovery class=unreadable")
				continue
			}
			d := c.deps()
			d.Lock.Lock()
			err := c.finishRouteRemoval(root, path, &pending)
			d.Lock.Unlock()
			if err != nil {
				log.Print("capture review step=removal_recovery class=pending")
			}
		}
		if readErr != nil {
			return
		}
	}
}
