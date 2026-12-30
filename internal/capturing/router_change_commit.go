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
	"harness/internal/events"
)

const CaptureReviewEvent = "capture.review.changed"

type CaptureReviewNotice struct {
	ID       string `json:"id"`
	Pairing  string `json:"-"`
	Revision uint64 `json:"revision"`
}

func (c *Captures) queueRouteMutation(root, id string) error {
	marker := filepath.Join(root, id, "router-queued")
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		return err
	}
	return c.EnqueueCapture(root, id)
}

func (c *Captures) recoverRouteMutation(ctx context.Context, root, folder string, d Deps) error {
	c.routeMu.Lock()
	defer c.routeMu.Unlock()
	var mutation routeMutation
	raw, err := os.ReadFile(filepath.Join(folder, "router-change.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || json.Unmarshal(raw, &mutation) != nil || !capture.ValidID(mutation.ID) || mutation.Change.ID != filepath.Base(folder) ||
		mutation.Before.Draft == nil || mutation.After.Draft == nil {
		return errors.New("the saved capture change is unreadable")
	}
	if err := c.finishRouteMutation(ctx, root, folder, &mutation, d); err != nil {
		log.Print("capture review step=recovery class=pending")
		return err
	}
	return nil
}

func (c *Captures) finishRouteMutation(ctx context.Context, root, folder string, mutation *routeMutation, d Deps) error {
	id := mutation.Change.ID
	record, err := routeReviewRecord(folder, id)
	if err != nil {
		return err
	}
	if mutation.Phase == "apply" {
		if err := c.applyMutationDestinations(ctx, folder, record, mutation, d); err != nil {
			var waiting *routeMutationWaiting
			if errors.As(err, &waiting) {
				return err
			}
			mutation.Failure, mutation.Phase = err.Error(), "rollback"
			if err := saveRouteMutation(folder, mutation); err != nil {
				return err
			}
		} else {
			mutation.Phase = "finalize"
			if err := saveRouteMutation(folder, mutation); err != nil {
				return err
			}
		}
	}
	if mutation.Phase == "rollback" {
		if err := c.rollbackMutation(ctx, folder, record, mutation, d); err != nil {
			return err
		}
		if err := appendMutationHistory(root, mutation, "change_refused"); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(folder, "router-change.json")); err != nil && !os.IsNotExist(err) {
			return err
		}
		return errors.New(mutation.Failure)
	}
	if mutation.Phase != "finalize" {
		return errors.New("the capture change phase is unavailable")
	}
	if mutation.Old != nil && mutation.Change.Action != "correct" {
		if err := saveRouteSnapshot(folder, routeSnapshot{Draft: mutation.Before.Draft, Delivery: mutation.Old}); err != nil {
			return err
		}
	}
	if mutation.New != nil {
		if err := saveRouteDelivery(filepath.Join(folder, "router-delivery.json"), mutation.New); err != nil {
			return err
		}
	}
	if mutation.After.Stage == "taken_back" || mutation.After.Stage == "inbox" {
		if err := WriteMetadata(filepath.Join(folder, "inbox"), nil); err != nil {
			return err
		}
		if err := Index(root, record); err != nil {
			return err
		}
	} else {
		if err := os.Remove(filepath.Join(folder, "inbox")); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := RemoveIndex(root, id); err != nil {
			return err
		}
	}
	if err := finishMutationHistory(root, folder, mutation); err != nil {
		return err
	}
	if err := recordRouteCorrection(root, folder, mutation); err != nil {
		return err
	}
	if err := writeRouteState(folder, mutation.After); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(folder, "router-change.json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	c.EmitReview(root, id, mutation.After.Revision)
	log.Printf("capture review outcome=completed action=%s", mutation.Change.Action)
	return nil
}

type routeMutationWaiting struct{ reason string }

func (err *routeMutationWaiting) Error() string { return err.reason }

func (c *Captures) applyMutationDestinations(ctx context.Context, folder string, record capture.Record, mutation *routeMutation, d Deps) error {
	if err := sendMutationReplacement(ctx, folder, record, mutation, d.RouteService); err != nil {
		return err
	}
	changes, err := routeFolderChanges(mutation.Old, mutation.New)
	if err != nil {
		return err
	}
	for _, change := range changes {
		if err := c.applyRouteFolderChange(folder, change, record.ID, false); err != nil {
			return err
		}
	}
	return retireMutationSource(ctx, folder, record, mutation, d.RouteService)
}

func (c *Captures) rollbackMutation(ctx context.Context, folder string, record capture.Record, mutation *routeMutation, d Deps) error {
	if err := takeBackMutationReplacement(ctx, folder, record, mutation, d.RouteService); err != nil {
		return err
	}
	changes, err := routeFolderChanges(mutation.New, mutation.Old)
	if err != nil {
		return err
	}
	for _, change := range changes {
		if err := c.applyRouteFolderChange(folder, change, record.ID, true); err != nil {
			return err
		}
	}
	return nil
}

func appendMutationHistory(root string, mutation *routeMutation, step string) error {
	entry := newRouteHistory(mutation.Change.ID, step, mutation.Who, mutation.After.Draft, mutation.After.Issues, mutation.At)
	entry.Operation, entry.From, entry.To = mutation.ID, mutation.Before.Draft.Kind, mutation.After.Draft.Kind
	if step == "change_refused" {
		entry.Issues = []routeIssue{{"change_refused", mutation.Failure}}
	}
	if mutation.Change.Action == "correct" {
		entry.Field = mutation.Change.Field
		entry.Before, entry.After = mutation.Before.Draft.Fields.Values[entry.Field], mutation.After.Draft.Fields.Values[entry.Field]
	}
	if mutation.New != nil && mutation.New.API != nil {
		entry.API = mutation.New.API.Reply
	}
	entry.Reply = mutation.Change.Action
	return writeRouteHistory(root, entry)
}

func finishMutationHistory(root, folder string, mutation *routeMutation) error {
	info, err := os.Stat(filepath.Join(root, "history.jsonl"))
	if err != nil {
		return err
	}
	step := map[string]string{"move": "moved", "correct": "corrected", "take_back": "taken_back", "put_back": "put_back"}[mutation.Change.Action]
	if mutation.Change.Action == "move" && mutation.Before.Stage == "inbox" {
		step = "kind_chosen"
	}
	if mutation.Offset == nil {
		offset := info.Size()
		mutation.Offset = &offset
		if err := saveRouteMutation(folder, mutation); err != nil {
			return err
		}
	}
	written, err := routeHistoryContains(root, *mutation.Offset, mutation.ID, step)
	if err != nil || written {
		return err
	}
	return appendMutationHistory(root, mutation, step)
}

func (c *Captures) EmitReview(root, id string, revision uint64) {
	c.updateReviewIndex(root, id, time.Now())
	var destination capture.Destination
	raw, err := os.ReadFile(filepath.Join(root, id, "destination.json"))
	if err == nil {
		_ = json.Unmarshal(raw, &destination)
	}
	if bus := c.deps().Bus; bus != nil {
		bus.PublishTransient(events.New(CaptureReviewEvent, "", "", CaptureReviewNotice{ID: id, Pairing: destination.Pairing, Revision: revision}))
	}
}
