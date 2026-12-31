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
	"harness/internal/skills"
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

// RouteReviewFile describes the original for the desktop preview. It is omitted
// from the stored review index and the phone's capture.review/1 responses.
type RouteReviewFile struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
}

type RouteReviewPage struct {
	Items  []RouteReviewItem `json:"items"`
	Before string            `json:"before,omitempty"`
	Needs  int               `json:"needs_review"`
	On     bool              `json:"kinds_on"`
}

type RouteReviewDetail struct {
	Item     RouteReviewItem       `json:"capture"`
	Fields   *routedFields         `json:"fields,omitempty"`
	Schema   []skills.CaptureField `json:"schema,omitempty"`
	History  []routeHistory        `json:"history"`
	Original *RouteReviewFile      `json:"-"`
}

type RouteReviewKind struct {
	Name        string `json:"name"`
	Destination string `json:"destination"`
}

func (c *Captures) ReviewKinds() []RouteReviewKind {
	kinds := []RouteReviewKind{}
	for _, skill := range c.cachedRouteKinds(c.deps()) {
		kinds = append(kinds, RouteReviewKind{Name: skill.CaptureKind.Name, Destination: skill.CaptureKind.Destination.Name})
	}
	return kinds
}

func (c *Captures) ReviewRoutes(ctx context.Context, pairing string, filter RouteReviewFilter, now time.Time) (RouteReviewPage, error) {
	page := RouteReviewPage{Items: []RouteReviewItem{}, On: c.AutoRouteEnabled()}
	root := c.Root()
	index, err := c.openReviewIndex(ctx, root, now)
	if err != nil {
		return page, err
	}
	const pageSize = 50
	query := strings.ToLower(strings.TrimSpace(filter.Search))
	more := false
	items := make([]routeReviewEntry, 0, pageSize+1)
	visit := func(entry routeReviewEntry) bool {
		if pairing != "" && pairing != entry.Pairing {
			return true
		}
		item := entry.Item
		needsReview := entry.needs()
		if needsReview {
			page.Needs++
		}
		if filter.Before != "" && entry.Cursor >= filter.Before || filter.Kind != "" && !strings.EqualFold(item.Kind, filter.Kind) ||
			(filter.Status != "" && item.Status != filter.Status && !(filter.Status == "inbox" && needsReview)) ||
			filter.Day != "" && item.At.Local().Format("2006-01-02") != filter.Day || (query != "" && !strings.Contains(entry.Search, query)) {
			return true
		}
		at, _ := slices.BinarySearchFunc(items, entry.Cursor, func(left routeReviewEntry, right string) int { return strings.Compare(right, left.Cursor) })
		if at < pageSize {
			items = slices.Insert(items, at, entry)
		}
		if len(items) > pageSize {
			items = items[:pageSize]
			more = true
		} else if at >= pageSize {
			more = true
		}
		return true
	}
	c.reviewMu.Lock()
	overflow := index.overflow
	if !overflow {
		for _, entry := range index.entries {
			visit(entry)
		}
	}
	c.reviewMu.Unlock()
	if overflow {
		if err := walkReviewEntries(ctx, root, now, visit); err != nil {
			return page, err
		}
	}
	for _, entry := range items {
		page.Items = append(page.Items, entry.Item)
	}
	if more {
		page.Before = items[len(items)-1].Cursor
	}
	return page, ctx.Err()
}

func reviewCursor(item RouteReviewItem) string {
	return item.At.UTC().Format("20060102T150405.000000000Z") + "/" + item.ID
}

func routeReviewItem(root, id, pairing string, now time.Time, original *RouteReviewFile) (RouteReviewItem, routerState, error) {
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
		var destination capture.Destination
		if raw, err := os.ReadFile(filepath.Join(folder, "destination.json")); err == nil &&
			json.Unmarshal(raw, &destination) == nil && destination.Automatic {
			state.Stage = "received"
		}
	} else if err != nil {
		return item, state, err
	}
	record, err := routeReviewRecord(folder, id)
	if err != nil {
		return item, state, err
	}
	if state.Stage == "received" && len(record.Images) == 0 {
		state.Stage = "inbox"
	}
	name := "Capture"
	if state.Draft != nil && state.Draft.Fields.Values[state.Draft.Main] != "" {
		name = ResultLine(state.Draft.Fields.Values[state.Draft.Main])
	}
	item = RouteReviewItem{ID: id, Revision: state.Revision, Name: name, At: record.CapturedAt, Status: state.Stage, Reasons: state.Issues}
	if original != nil && len(record.Images) != 0 {
		first := record.Images[0]
		*original = RouteReviewFile{Name: first.Name, MediaType: first.MediaType}
	}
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
	if state.Stage == "inbox" {
		item.CanMove = true
	}
	if state.Draft == nil {
		return item, state, nil
	}
	destination := state.Draft.Destination
	item.CanSend = state.Stage == "inbox" && (state.ReviewChosen || len(state.Issues) == 1 && (state.Issues[0].Class == "duplicate" || state.Issues[0].Class == "confirm_destination" || state.Issues[0].Class == "service_refused"))
	item.CanCorrect = state.Stage == "inbox" && len(state.Draft.Schema) != 0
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
	var original RouteReviewFile
	item, state, err := routeReviewItem(root, id, pairing, now, &original)
	if err != nil {
		return RouteReviewDetail{}, err
	}
	detail := RouteReviewDetail{Item: item, History: []routeHistory{}}
	if original.MediaType != "" {
		detail.Original = &original
	}
	if state.Draft != nil {
		detail.Fields = &state.Draft.Fields
		detail.Schema = state.Draft.Schema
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

func (c *Captures) ReviewPhoto(id, pairing string, now time.Time, small bool) (string, error) {
	root := c.Root()
	if _, state, err := routeReviewItem(root, id, pairing, now, nil); err != nil || state.Dropped ||
		!state.Delivered.IsZero() && !now.Before(state.Delivered.Add(capturePhotoRetention)) {
		return "", errors.New("the original picture is unavailable")
	}
	folder := filepath.Join(root, id)
	record, err := routeReviewRecord(folder, id)
	if err != nil || len(record.Images) == 0 {
		return "", errors.New("the original picture is unavailable")
	}
	if small {
		return captureThumbnailEdge(filepath.Join(folder, "images", record.Images[0].Name), 128)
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
