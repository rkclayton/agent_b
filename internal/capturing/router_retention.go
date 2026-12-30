package capturing

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"harness/internal/capture"
)

const capturePhotoRetention = 30 * 24 * time.Hour

// ApproveRoute resumes a capture deliberately sent from review, using its
// recorded fields and the same checked delivery journal.
func (c *Captures) ApproveRoute(root, id string, now time.Time) error {
	return c.ApproveRouteFrom(root, id, "this PC", now)
}

func (c *Captures) ApproveRouteFrom(root, id, who string, now time.Time) error {
	if !capture.ValidID(id) {
		return errors.New("invalid capture id")
	}
	folder := filepath.Join(root, id)
	state, err := readRouteState(folder)
	if err != nil || state.Stage != "inbox" || state.Draft == nil || !state.ReviewChosen && len(state.Issues) != 1 {
		return errors.New("this capture is not waiting for approval")
	}
	class := "confirm_destination"
	if !state.ReviewChosen {
		class = state.Issues[0].Class
	}
	switch class {
	case "duplicate":
	case "confirm_destination", "service_refused":
		state.Approved = true
	default:
		return errors.New("this capture needs corrections before sending")
	}
	if _, err := os.Stat(filepath.Join(folder, "inbox")); err != nil {
		return err
	}
	if err := appendRouteHistory(root, id, "send_approved", who, state.Draft, nil, now); err != nil {
		return err
	}
	path := filepath.Join(folder, "destination.json")
	raw, err := os.ReadFile(path)
	var destination capture.Destination
	if err != nil || json.Unmarshal(raw, &destination) != nil || destination.Chat != "" {
		return errors.New("the saved capture destination is unavailable")
	}
	if !destination.Automatic {
		destination.Automatic = true
		if err := writeRouteJSON(path, destination); err != nil {
			return err
		}
	}
	state.Stage, state.Issues, state.Next, state.Failures = "ready", nil, time.Time{}, 0
	if err := os.Remove(filepath.Join(folder, "router-queued")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := writeRouteState(folder, state); err != nil {
		return err
	}
	return c.EnqueueCapture(root, id)
}

func (c *Captures) expireRoutedPhotos(ctx context.Context, root string, now time.Time) {
	dir, err := os.Open(root)
	if err != nil {
		return
	}
	defer dir.Close()
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			if entry.IsDir() && capture.ValidID(entry.Name()) {
				if err := expireRoutedPhoto(root, entry.Name(), now); err != nil {
					log.Print("capture router step=expiry class=unavailable")
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func expireRoutedPhoto(root, id string, now time.Time) error {
	folder := filepath.Join(root, id)
	state, err := readRouteState(folder)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || state.Delivered.IsZero() || state.Dropped || now.Before(state.Delivered.Add(capturePhotoRetention)) {
		return err
	}
	if _, err := os.Stat(filepath.Join(folder, "router-change.json")); !os.IsNotExist(err) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(folder, "capture.json"))
	if err != nil {
		return err
	}
	record, err := capture.Decode(raw)
	if err != nil || record.ID != id {
		return errors.New("the saved capture id does not match")
	}
	images := filepath.Join(folder, "images")
	if info, err := os.Lstat(images); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("the saved capture image folder is unavailable")
	}
	if err := appendRouteHistory(root, id, "photo_drop_started", "router", state.Draft, nil, now); err != nil {
		return err
	}
	for _, image := range record.Images {
		if err := os.Remove(filepath.Join(images, image.Name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := appendRouteHistory(root, id, "photo_dropped", "router", state.Draft, nil, now); err != nil {
		return err
	}
	state.Dropped = true
	return writeRouteState(folder, state)
}
