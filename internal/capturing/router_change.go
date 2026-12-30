package capturing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/capture"
	"harness/internal/skills"
)

type RouteChange struct {
	ID       string `json:"id"`
	Action   string `json:"action"`
	Kind     string `json:"kind,omitempty"`
	Field    string `json:"field,omitempty"`
	Value    string `json:"value,omitempty"`
	Revision uint64 `json:"revision"`
}

type routeSnapshot struct {
	Draft    *routeDraft    `json:"draft"`
	Delivery *routeDelivery `json:"delivery"`
}

type routeMutation struct {
	ID               string         `json:"operation"`
	Change           RouteChange    `json:"change"`
	Who              string         `json:"who"`
	At               time.Time      `json:"at"`
	Before           routerState    `json:"before"`
	After            routerState    `json:"after"`
	Old              *routeDelivery `json:"old,omitempty"`
	New              *routeDelivery `json:"new,omitempty"`
	Phase            string         `json:"phase"`
	Failure          string         `json:"failure,omitempty"`
	Offset           *int64         `json:"history_offset,omitempty"`
	CorrectionOffset *int64         `json:"correction_offset,omitempty"`
	CorrectionCount  int64          `json:"correction_count,omitempty"`
	NewSent          bool           `json:"new_sent,omitempty"`
	OldDone          bool           `json:"old_done,omitempty"`
}

func (c *Captures) ChangeRoute(ctx context.Context, requested RouteChange, who string, now time.Time) error {
	if !capture.ValidID(requested.ID) {
		return errors.New("invalid capture id")
	}
	d := c.deps()
	root := filepath.Join(d.Profile, "captures")
	folder := filepath.Join(root, requested.ID)
	d.Lock.Lock()
	_, claimed := c.Jobs.Claim(folder)
	d.Lock.Unlock()
	if !claimed {
		return errors.New("this capture is changing in another window")
	}
	defer c.Jobs.Release(folder)
	before, err := readRouteState(folder)
	if os.IsNotExist(err) {
		if _, markerErr := os.Stat(filepath.Join(folder, "inbox")); markerErr == nil {
			before, err = routerState{Stage: "inbox"}, nil
		}
	}
	if err != nil || before.Draft == nil && before.Stage != "inbox" {
		return errors.New("this capture has no saved delivery")
	}
	if before.Revision != requested.Revision {
		return errors.New("this capture changed in another window")
	}
	if before.Dropped || !before.Delivered.IsZero() && !now.Before(before.Delivered.Add(capturePhotoRetention)) {
		return errors.New("the original is past its 30-day retention period")
	}
	if _, err := os.Lstat(filepath.Join(folder, "router-change.json")); !os.IsNotExist(err) {
		return errors.New("this capture has a delivery change waiting to finish")
	}
	if before.Draft == nil {
		before.Draft = &routeDraft{}
	}
	change := &routeMutation{ID: capture.NewID(), Change: requested, Who: who, At: now.UTC(), Before: before, After: before, Phase: "apply"}
	change.After.Revision++
	record, err := routeReviewRecord(folder, requested.ID)
	if err != nil {
		return err
	}
	if err := c.prepareRouteChange(ctx, root, folder, record, d, change); err != nil {
		return err
	}
	c.routeMu.Lock()
	defer c.routeMu.Unlock()
	if c.Root() != root || ctx.Err() != nil {
		return errors.New("the active capture profile changed")
	}
	changes, err := routeFolderChanges(change.Old, change.New)
	if err != nil {
		return err
	}
	for _, edit := range changes {
		if err := c.checkRouteFolderChange(edit, requested.ID); err != nil {
			return err
		}
	}
	if err := appendMutationHistory(root, change, "change_started"); err != nil {
		return err
	}
	if err := saveRouteMutation(folder, change); err != nil {
		return err
	}
	err = c.finishRouteMutation(ctx, root, folder, change, d)
	if _, pending := os.Stat(filepath.Join(folder, "router-change.json")); pending == nil {
		if err := c.queueRouteMutation(root, requested.ID); err != nil {
			return errors.Join(err, errors.New("the delivery change will resume on restart"))
		}
	}
	return err
}

func (c *Captures) prepareRouteChange(ctx context.Context, root, folder string, record capture.Record, d Deps, m *routeMutation) error {
	before, requested := m.Before, m.Change
	if before.Stage == "inbox" {
		switch requested.Action {
		case "move":
			draft, issues, err := c.readMovedCapture(ctx, folder, record, d, requested.Kind)
			if err == nil {
				m.After.Draft, m.After.Issues, m.After.ReviewChosen = draft, issues, true
			}
			return err
		case "correct":
			draft, err := correctedRouteDraft(before.Draft, requested.Field, requested.Value)
			if err == nil {
				m.After.Draft = draft
				m.After.Issues = slices.DeleteFunc(slices.Clone(m.After.Issues), func(issue routeIssue) bool { return strings.Contains(issue.Detail, requested.Field) })
				m.After.ReviewChosen = true
			}
			return err
		}
		return errors.New("this capture is still in the inbox")
	}
	var after routeSnapshot
	if requested.Action == "put_back" {
		if before.Stage != "taken_back" {
			return errors.New("this capture has not been taken back")
		}
		if err := readRouteSnapshot(folder, before.Draft.Kind, &after); err != nil {
			return err
		}
		m.New, m.After.Draft, m.After.Stage = after.Delivery, after.Draft, "delivered"
		return c.validateChangeAPI(d, m)
	}
	if before.Stage != "delivered" {
		return errors.New("this capture has not been delivered")
	}
	old, err := readSavedDelivery(folder)
	if err != nil {
		return err
	}
	m.Old = old
	switch requested.Action {
	case "take_back":
		m.After.Stage = "taken_back"
	case "correct":
		updated, err := correctedRouteDraft(before.Draft, requested.Field, requested.Value)
		if err != nil {
			return err
		}
		after.Draft = updated
	case "move":
		if !skills.ValidCaptureFlowName(requested.Kind) || strings.EqualFold(requested.Kind, before.Draft.Kind) {
			return errors.New("choose a different capture kind")
		}
		if err := readRouteSnapshot(folder, requested.Kind, &after); os.IsNotExist(err) {
			after.Draft, m.After.Issues, err = c.readMovedCapture(ctx, folder, record, d, requested.Kind)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	default:
		return errors.New("unknown capture change")
	}
	if after.Draft != nil {
		if after.Delivery == nil && after.Draft.Destination.Kind != "api" {
			target, err := c.routeTarget(after.Draft, d)
			if err != nil {
				return err
			}
			after.Delivery, err = buildFolderRoute(root, record, after.Draft, target)
			if err != nil {
				return err
			}
			if requested.Action == "correct" && sameRouteFileTitle(record, before.Draft, after.Draft) {
				after.Delivery.Files = old.Files
			}
		}
		m.New, m.After.Draft = after.Delivery, after.Draft
	}
	return c.validateChangeAPI(d, m)
}

func readSavedDelivery(folder string) (*routeDelivery, error) {
	var plan routeDelivery
	raw, err := os.ReadFile(filepath.Join(folder, "router-delivery.json"))
	if err != nil || json.Unmarshal(raw, &plan) != nil || plan.Folder == "" && plan.API == nil {
		return nil, errors.New("the saved destination receipt is unavailable")
	}
	return &plan, nil
}

func routeReviewRecord(folder, id string) (capture.Record, error) {
	raw, err := os.ReadFile(filepath.Join(folder, "capture.json"))
	if err != nil {
		return capture.Record{}, err
	}
	record, err := capture.Decode(raw)
	if err != nil || record.ID != id {
		return capture.Record{}, errors.New("the saved capture does not match")
	}
	return record, nil
}

func routeSnapshotPath(folder, kind string) string {
	key := sha256.Sum256([]byte(strings.ToLower(kind)))
	return filepath.Join(folder, "router-kinds", fmt.Sprintf("%x.json", key))
}

func readRouteSnapshot(folder, kind string, snapshot *routeSnapshot) error {
	raw, err := os.ReadFile(routeSnapshotPath(folder, kind))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, snapshot); err != nil || snapshot.Draft == nil ||
		!strings.EqualFold(snapshot.Draft.Kind, kind) || snapshot.Delivery == nil {
		return errors.New("the previous kind could not be restored")
	}
	return nil
}

func saveRouteSnapshot(folder string, snapshot routeSnapshot) error {
	path := routeSnapshotPath(folder, snapshot.Draft.Kind)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeRouteJSON(path, snapshot)
}

func saveRouteMutation(folder string, mutation *routeMutation) error {
	return writeRouteJSON(filepath.Join(folder, "router-change.json"), mutation)
}

func writeRouteJSON(path string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return WriteMetadata(path, encoded)
}

func correctedRouteDraft(source *routeDraft, name, value string) (*routeDraft, error) {
	index := slices.IndexFunc(source.Schema, func(field skills.CaptureField) bool { return field.Name == name && !field.Repeated })
	if index < 0 {
		return nil, errors.New("choose a field on this capture")
	}
	field := source.Schema[index]
	field.Source = "seen"
	raw, _ := json.Marshal(value)
	normalized, issue := routeValue(field, raw, "", localCaptureRegion())
	if issue != nil {
		return nil, errors.New(issue.Detail)
	}
	updated := *source
	updated.Fields.Values = maps.Clone(source.Fields.Values)
	if normalized == "" {
		delete(updated.Fields.Values, name)
	} else {
		updated.Fields.Values[name] = normalized
	}
	return &updated, nil
}

func sameRouteFileTitle(record capture.Record, before, after *routeDraft) bool {
	return routeFileTitle(record, before.Schema, before.Main, before.Fields) == routeFileTitle(record, after.Schema, after.Main, after.Fields)
}

func (c *Captures) readMovedCapture(ctx context.Context, folder string, record capture.Record, d Deps, kind string) (*routeDraft, []routeIssue, error) {
	options := c.cachedRouteKinds(d)
	index := slices.IndexFunc(options, func(skill skills.Skill) bool { return strings.EqualFold(skill.CaptureKind.Name, kind) })
	if index < 0 {
		return nil, nil, errors.New("turn on the chosen capture kind first")
	}
	skill := options[index]
	if d.RouteModel == nil || d.Scheduler == nil {
		return nil, nil, errors.New("the capture model is unavailable")
	}
	connection := d.RouteModel()
	if connection == nil || skill.CaptureKind.NeedsImage && !captureVision(connection) {
		return nil, nil, errors.New("the capture model cannot read this kind")
	}
	release, ok := d.Scheduler.TryCaptureSlot(connection.ID)
	if !ok {
		return nil, nil, errors.New("the capture model is busy")
	}
	defer release()
	answer, problem, err := readCaptureKinds(ctx, connection, folder, record, []skills.Skill{skill}, true)
	if err != nil || problem != nil || answer.Kind != skill.CaptureKind.Name || answer.Multiple {
		return nil, nil, errors.New("the model could not read the chosen kind")
	}
	schema := skill.CaptureKind
	fields, issues := validateRouteFields(schema, record, answer.Fields, localCaptureRegion())
	draft := &routeDraft{Kind: schema.Name, Skill: skill.Name, Hash: schema.Hash, Model: connection.Model, Destination: schema.Destination,
		Schema: schema.Fields, Main: schema.Main, Fields: fields, Duplicate: routeDuplicateKey(skill.Name, schema.SameWhen, fields)}
	if len(schema.Sums) > 0 {
		draft.Summary = schema.Sums[len(schema.Sums)-1].Result
	}
	return draft, issues, nil
}
