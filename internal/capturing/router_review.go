package capturing

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/capture"
)

const CaptureReviewCapability = "capture.review/1"

type RouteReviewFilter struct {
	Search string `json:"search,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status,omitempty"`
	Day    string `json:"day,omitempty"`
	Before string `json:"before,omitempty"`
}

type RouteReviewItem struct {
	ID          string       `json:"id"`
	Revision    uint64       `json:"revision"`
	Name        string       `json:"name"`
	At          time.Time    `json:"at"`
	Kind        string       `json:"kind,omitempty"`
	Status      string       `json:"status"`
	Destination string       `json:"destination,omitempty"`
	Reasons     []routeIssue `json:"reasons,omitempty"`
	CanSend     bool         `json:"can_send"`
	CanMove     bool         `json:"can_move"`
	CanCorrect  bool         `json:"can_correct"`
	CanTakeBack bool         `json:"can_take_back"`
	CanPutBack  bool         `json:"can_put_back"`
	Why         string       `json:"why,omitempty"`
}

type RouteReviewPage struct {
	Items  []RouteReviewItem `json:"items"`
	Before string            `json:"before,omitempty"`
	Needs  int               `json:"needs_review"`
	On     bool              `json:"kinds_on"`
}

type RouteReviewDetail struct {
	Item    RouteReviewItem `json:"capture"`
	Fields  *routedFields   `json:"fields,omitempty"`
	History []routeHistory  `json:"history"`
}

func (c *Captures) ReviewRoutes(ctx context.Context, pairing string, filter RouteReviewFilter, now time.Time) (RouteReviewPage, error) {
	page := RouteReviewPage{Items: []RouteReviewItem{}, On: c.AutoRouteEnabled()}
	root := c.Root()
	dir, err := os.Open(root)
	if os.IsNotExist(err) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	defer dir.Close()
	const pageSize = 50
	query := strings.ToLower(strings.TrimSpace(filter.Search))
	more := false
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) {
				continue
			}
			item, state, err := routeReviewItem(root, id, pairing, now)
			if err != nil {
				continue
			}
			needsReview := item.Status == "inbox" || item.Status == "taken_back"
			if needsReview {
				page.Needs++
			}
			if filter.Before != "" && reviewCursor(item) >= filter.Before || filter.Kind != "" && !strings.EqualFold(item.Kind, filter.Kind) ||
				filter.Status != "" && item.Status != filter.Status && !(filter.Status == "inbox" && needsReview) || filter.Day != "" && item.At.Local().Format("2006-01-02") != filter.Day ||
				query != "" && !routeMatchesReview(item, state.Draft, query) {
				continue
			}
			page.Items = append(page.Items, item)
			slices.SortFunc(page.Items, func(a, b RouteReviewItem) int { return strings.Compare(reviewCursor(b), reviewCursor(a)) })
			if len(page.Items) > pageSize {
				page.Items = page.Items[:pageSize]
				more = true
			}
		}
		if err != nil {
			break
		}
	}
	if more {
		page.Before = reviewCursor(page.Items[len(page.Items)-1])
	}
	return page, ctx.Err()
}

func reviewCursor(item RouteReviewItem) string {
	return item.At.UTC().Format("20060102T150405.000000000Z") + "/" + item.ID
}

func routeMatchesReview(item RouteReviewItem, draft *routeDraft, query string) bool {
	if strings.Contains(strings.ToLower(item.Name+" "+item.Kind+" "+item.Destination), query) {
		return true
	}
	if draft != nil {
		for _, value := range draft.Fields.Values {
			if strings.Contains(strings.ToLower(value), query) {
				return true
			}
		}
	}
	return false
}

func routeReviewItem(root, id, pairing string, now time.Time) (RouteReviewItem, routerState, error) {
	var item RouteReviewItem
	if !capture.ValidID(id) {
		return item, routerState{}, errors.New("invalid capture id")
	}
	folder := filepath.Join(root, id)
	if !reviewPairingOwns(folder, pairing) {
		return item, routerState{}, os.ErrNotExist
	}
	state, err := readRouteState(folder)
	if os.IsNotExist(err) {
		if _, err := os.Stat(filepath.Join(folder, "inbox")); err != nil {
			return item, state, err
		}
		state.Stage = "inbox"
	} else if err != nil {
		return item, state, err
	}
	record, err := routeReviewRecord(folder, id)
	if err != nil {
		return item, state, err
	}
	name := "Capture"
	if state.Draft != nil && state.Draft.Fields.Values[state.Draft.Main] != "" {
		name = ResultLine(state.Draft.Fields.Values[state.Draft.Main])
	}
	item = RouteReviewItem{ID: id, Revision: state.Revision, Name: name, At: record.CapturedAt, Status: state.Stage, Reasons: state.Issues}
	if job, err := ReadJob(folder); err == nil && state.Stage != "delivered" && state.Stage != "inbox" && state.Stage != "taken_back" {
		if job.View.Status == "queued" {
			item.Status = "waiting"
			item.Reasons = []routeIssue{{"waiting", job.View.Result}}
		}
	}
	if state.Draft != nil {
		item.Kind, item.Destination = state.Draft.Kind, state.Draft.Destination.Name
	}
	if state.Dropped || !state.Delivered.IsZero() && !now.Before(state.Delivered.Add(capturePhotoRetention)) {
		item.Why = "The original is past its 30-day retention period."
		return item, state, nil
	}
	if _, err := os.Stat(filepath.Join(folder, "router-change.json")); err == nil {
		item.Status, item.Why = "waiting", "A destination change is waiting to finish."
		return item, state, nil
	}
	if state.Draft == nil {
		return item, state, nil
	}
	destination := state.Draft.Destination
	item.CanSend = state.Stage == "inbox" && len(state.Issues) == 1 && (state.Issues[0].Class == "duplicate" || state.Issues[0].Class == "confirm_destination" || state.Issues[0].Class == "service_refused")
	item.CanPutBack = state.Stage == "taken_back"
	if state.Stage == "delivered" {
		if destination.Kind == "api" {
			plan, err := readSavedDelivery(folder)
			if err != nil || plan.API == nil || plan.API.Reply == nil || plan.API.Reply.ID == "" {
				item.Why = "The destination did not return a record id."
				return item, state, nil
			}
		}
		item.CanCorrect = destination.Kind != "api" || destination.Change != nil
		item.CanTakeBack = destination.Kind != "api" || destination.TakeBack != nil
		item.CanMove = item.CanTakeBack
		if !item.CanTakeBack {
			item.Why = "This destination can’t be taken back from here."
		} else if !item.CanCorrect {
			item.Why = "This destination can’t be changed from here."
		}
	}
	return item, state, nil
}

func reviewPairingOwns(folder, pairing string) bool {
	if pairing == "" {
		return true
	}
	var destination capture.Destination
	raw, err := os.ReadFile(filepath.Join(folder, "destination.json"))
	return err == nil && json.Unmarshal(raw, &destination) == nil && destination.Pairing == pairing && destination.Chat == ""
}

func (c *Captures) ReviewRoute(id, pairing string, now time.Time) (RouteReviewDetail, error) {
	root := c.Root()
	item, state, err := routeReviewItem(root, id, pairing, now)
	if err != nil {
		return RouteReviewDetail{}, err
	}
	detail := RouteReviewDetail{Item: item, History: []routeHistory{}}
	if state.Draft != nil {
		detail.Fields = &state.Draft.Fields
	}
	file, err := os.Open(filepath.Join(root, "history.jsonl"))
	if os.IsNotExist(err) {
		return detail, nil
	}
	if err != nil {
		return RouteReviewDetail{}, err
	}
	defer file.Close()
	const historyLimit = 50
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 4096), capture.MaxRecordBytes)
	for lines.Scan() {
		var entry routeHistory
		if json.Unmarshal(lines.Bytes(), &entry) == nil && entry.ID == id {
			entry.Fields = nil
			detail.History = append(detail.History, entry)
			if len(detail.History) > historyLimit {
				copy(detail.History, detail.History[1:])
				detail.History = detail.History[:historyLimit]
			}
		}
	}
	return detail, lines.Err()
}

func (c *Captures) ReviewPhoto(id, pairing string, now time.Time) (string, error) {
	root := c.Root()
	if _, state, err := routeReviewItem(root, id, pairing, now); err != nil || state.Dropped ||
		!state.Delivered.IsZero() && !now.Before(state.Delivered.Add(capturePhotoRetention)) {
		return "", errors.New("the original picture is unavailable")
	}
	folder := filepath.Join(root, id)
	record, err := routeReviewRecord(folder, id)
	if err != nil || len(record.Images) == 0 {
		return "", errors.New("the original picture is unavailable")
	}
	return captureThumbnail(filepath.Join(folder, "images", record.Images[0].Name))
}

func (c *Captures) ReviewOwns(id, pairing string) bool {
	return capture.ValidID(id) && reviewPairingOwns(filepath.Join(c.Root(), id), pairing)
}

func (c *Captures) RemoveRouteInbox(root, id, who string, now time.Time) error {
	folder := filepath.Join(root, id)
	if !capture.ValidID(id) {
		return errors.New("invalid capture id")
	}
	if c.Jobs.Contains(folder) {
		return errors.New("the capture is being changed")
	}
	if _, err := os.Stat(filepath.Join(folder, "inbox")); err != nil {
		return errors.New("the capture is not in the inbox")
	}
	if _, err := os.Stat(filepath.Join(folder, "router-change.json")); !os.IsNotExist(err) {
		return errors.New("the destination change must finish before the photo can be removed")
	}
	return c.startRouteRemoval(root, folder, id, who, now)
}
