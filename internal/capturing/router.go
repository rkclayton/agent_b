package capturing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"harness/internal/capture"
	"harness/internal/skills"
	"harness/internal/tools"
)

type routeDraft struct {
	Kind        string                    `json:"kind"`
	Skill       string                    `json:"skill"`
	Hash        string                    `json:"hash"`
	Model       string                    `json:"model"`
	Destination skills.CaptureDestination `json:"destination"`
	Schema      []skills.CaptureField     `json:"schema"`
	Main        string                    `json:"main"`
	Summary     string                    `json:"summary,omitempty"`
	Duplicate   string                    `json:"duplicate_key,omitempty"`
	Fields      routedFields              `json:"fields"`
}

type routerState struct {
	Stage        string       `json:"stage"`
	Draft        *routeDraft  `json:"draft,omitempty"`
	Issues       []routeIssue `json:"issues,omitempty"`
	Next         time.Time    `json:"next,omitempty"`
	Failures     int          `json:"failures,omitempty"`
	Delivered    time.Time    `json:"delivered,omitempty"`
	Dropped      bool         `json:"dropped,omitempty"`
	Approved     bool         `json:"approved,omitempty"`
	Revision     uint64       `json:"revision,omitempty"`
	ReviewChosen bool         `json:"review_chosen,omitempty"`
}

type routeHistory struct {
	At          time.Time     `json:"at"`
	ID          string        `json:"capture_id"`
	Step        string        `json:"step"`
	Who         string        `json:"who"`
	Kind        string        `json:"kind,omitempty"`
	Skill       string        `json:"skill,omitempty"`
	Hash        string        `json:"skill_hash,omitempty"`
	Model       string        `json:"model,omitempty"`
	Destination string        `json:"destination,omitempty"`
	Reply       string        `json:"reply,omitempty"`
	API         *apiReceipt   `json:"api_receipt,omitempty"`
	Operation   string        `json:"operation,omitempty"`
	From        string        `json:"from,omitempty"`
	To          string        `json:"to,omitempty"`
	Field       string        `json:"field,omitempty"`
	Before      string        `json:"before,omitempty"`
	After       string        `json:"after,omitempty"`
	Checks      []string      `json:"checks_passed,omitempty"`
	Issues      []routeIssue  `json:"checks_failed,omitempty"`
	Fields      *routedFields `json:"fields,omitempty"`
}

func routeStatePath(folder string) string { return filepath.Join(folder, "router.json") }

func readRouteState(folder string) (routerState, error) {
	var result routerState
	raw, err := os.ReadFile(routeStatePath(folder))
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	return result, err
}

func writeRouteState(folder string, state routerState) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return WriteMetadata(routeStatePath(folder), encoded)
}

func appendRouteHistory(root, id, step, who string, draft *routeDraft, issues []routeIssue, now time.Time) error {
	return writeRouteHistory(root, newRouteHistory(id, step, who, draft, issues, now))
}

func newRouteHistory(id, step, who string, draft *routeDraft, issues []routeIssue, now time.Time) routeHistory {
	entry := routeHistory{At: now.UTC(), ID: id, Step: step, Who: who, Issues: issues}
	if step == "delivered" {
		entry.Reply = "written and flushed"
	}
	if draft != nil {
		entry.Kind, entry.Skill, entry.Hash, entry.Model = draft.Kind, draft.Skill, draft.Hash, draft.Model
		entry.Destination = draft.Destination.Name
		entry.Fields = &draft.Fields
		if len(issues) == 0 {
			entry.Checks = []string{"schema", "printed_values", "totals"}
		}
	}
	return entry
}

func writeRouteHistory(root string, entry routeHistory) error {
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	history, err := os.OpenFile(filepath.Join(root, "history.jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	_, err = history.Write(append(raw, '\n'))
	return errors.Join(err, history.Sync(), history.Close())
}

// The delivery plan records where confirmation may first appear. After an
// interrupted commit, inspect only the history written after that point.
func finishRouteHistory(root, folder, id string, plan *routeDelivery, draft *routeDraft, now time.Time) error {
	file, err := os.OpenFile(filepath.Join(root, "history.jsonl"), os.O_RDONLY|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if plan.HistoryOffset == nil {
		offset := stat.Size()
		plan.HistoryOffset = &offset
		plan.DeliveredAt = now.UTC()
		if err := saveRouteDelivery(filepath.Join(folder, "router-delivery.json"), plan); err != nil {
			return err
		}
	} else if offset := *plan.HistoryOffset; offset < 0 || offset > stat.Size() {
		return errors.New("capture delivery history changed")
	} else if offset < stat.Size() {
		dec := json.NewDecoder(io.NewSectionReader(file, offset, stat.Size()-offset))
		for {
			var entry routeHistory
			err := dec.Decode(&entry)
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if entry.ID == id && entry.Step == "delivered" {
				return nil
			}
		}
	}
	entry := newRouteHistory(id, "delivered", "router", draft, nil, plan.DeliveredAt)
	if plan.API != nil {
		entry.API = plan.API.Reply
		entry.Reply = "service confirmed"
	}
	return writeRouteHistory(root, entry)
}

func (c *Captures) routeOne(ctx context.Context, root, id string, now time.Time) time.Duration {
	started := time.Now()
	folder := filepath.Join(root, id)
	d := c.deps()
	if filepath.Join(d.Profile, "captures") != root {
		return time.Second
	}
	d.Lock.Lock()
	_, claimed := c.Jobs.Claim(folder)
	d.Lock.Unlock()
	if !claimed {
		return time.Second
	}
	defer c.Jobs.Release(folder)
	if _, err := os.Stat(filepath.Join(folder, "router-change.json")); err == nil {
		if err := c.recoverRouteMutation(ctx, root, folder, d); err != nil {
			return time.Minute
		}
		return 0
	}
	pending, err := readRouteState(folder)
	if err != nil && !os.IsNotExist(err) {
		log.Print("capture router step=state class=unreadable")
		return time.Minute
	}
	if pending.Stage == "delivered" || pending.Stage == "inbox" || pending.Stage == "taken_back" {
		return 0
	}
	if now.Before(pending.Next) {
		return pending.Next.Sub(now)
	}
	data, err := os.ReadFile(filepath.Join(folder, "capture.json"))
	if os.IsNotExist(err) {
		return 0 // the operator removed it from the inbox
	}
	if err != nil {
		return time.Minute
	}
	record, err := capture.Decode(data)
	if err != nil || record.ID != id {
		log.Print("capture router step=record class=invalid")
		return time.Minute
	}
	var dest capture.Destination
	data, err = os.ReadFile(filepath.Join(folder, "destination.json"))
	if err != nil || json.Unmarshal(data, &dest) != nil || !dest.Automatic {
		return 0
	}
	if len(record.Images) == 0 {
		return 0
	}
	view := Job{View: JobView{ID: id}, Pairing: dest.Pairing, Automatic: true}
	if pending.Stage == "" {
		if err := appendRouteHistory(root, id, "received", record.Source.Device, nil, nil, now); err != nil {
			return time.Minute
		}
		pending.Stage = "received"
		if err := writeRouteState(folder, pending); err != nil {
			return time.Minute
		}
	}
	wait := func(issue routeIssue) time.Duration {
		pending.Failures++
		backoff := time.Second << min(pending.Failures, 6)
		pending.Next = now.Add(backoff)
		_ = appendRouteHistory(root, id, "waiting", "router", pending.Draft, []routeIssue{issue}, now)
		if writeRouteState(folder, pending) != nil {
			log.Print("capture router step=retry class=store_unavailable")
		}
		view.View.Status, view.View.Result = "queued", routerWaitReason(issue)
		if WriteJob(folder, view) == nil {
			c.Emit(view)
			if pending.Failures == 1 {
				c.EmitReview(root, id, pending.Revision)
			}
		}
		log.Printf("capture router outcome=waiting class=%s elapsed_ms=%d", issue.Class, time.Since(started).Milliseconds())
		return backoff
	}
	inbox := func(issues []routeIssue) time.Duration {
		pending.Stage, pending.Issues = "inbox", issues
		if err := appendRouteHistory(root, id, "inbox", "router", pending.Draft, issues, now); err != nil {
			return time.Minute
		}
		view.View.Status, view.View.Result = "done", "Kept in the inbox: "+issues[0].Detail
		d.Lock.Lock()
		err := WriteJob(folder, view)
		if err == nil {
			err = writeRouteState(folder, pending)
		}
		d.Lock.Unlock()
		if err != nil {
			return time.Minute
		}
		c.Emit(view)
		c.EmitReview(root, id, pending.Revision)
		log.Printf("capture router outcome=inbox class=%s elapsed_ms=%d", issues[0].Class, time.Since(started).Milliseconds())
		return 0
	}
	if pending.Draft == nil {
		d.Lock.Lock()
		if c.Root() != root {
			d.Lock.Unlock()
			return time.Second
		}
		options := c.cachedRouteKinds(d)
		if d.RouteModel == nil || d.Scheduler == nil {
			d.Lock.Unlock()
			return wait(routeIssue{"no_model", "the capture model is unavailable"})
		}
		connection := d.RouteModel()
		d.Lock.Unlock()
		if len(options) == 0 {
			return inbox([]routeIssue{{"no_kind", "No capture kinds are turned on."}})
		}
		if connection == nil {
			return wait(routeIssue{"no_model", "the capture model is unavailable"})
		}
		if !captureVision(connection) && !slices.ContainsFunc(options, func(skill skills.Skill) bool { return !skill.CaptureKind.NeedsImage }) {
			return inbox([]routeIssue{{"vision_required", "The capture model does not read pictures."}})
		}
		release, ok := d.Scheduler.TryCaptureSlot(connection.ID)
		if !ok {
			return wait(routeIssue{"model_busy", "waiting for the model"})
		}
		started := time.Now()
		answer, issue, modelErr := readCaptureModel(ctx, connection, folder, record, options)
		release()
		log.Printf("capture router step=model elapsed_ms=%d", time.Since(started).Milliseconds())
		if ctx.Err() != nil || c.Root() != root {
			return time.Second
		}
		if modelErr != nil {
			return wait(routeIssue{"model_unavailable", "the capture model did not answer"})
		}
		if issue != nil {
			return inbox([]routeIssue{*issue})
		}
		if answer.Multiple {
			return inbox([]routeIssue{{"multiple_documents", "The photo shows more than one document."}})
		}
		index := slices.IndexFunc(options, func(skill skills.Skill) bool { return skill.CaptureKind.Name == answer.Kind })
		if index < 0 {
			return inbox([]routeIssue{{"no_kind", "No enabled capture kind matched this document."}})
		}
		skill := options[index]
		kind := skill.CaptureKind
		if kind.NeedsImage && !captureVision(connection) {
			return inbox([]routeIssue{{"vision_required", "The capture model does not read pictures."}})
		}
		fields, problems := validateRouteFields(kind, record, answer.Fields, localCaptureRegion())
		draft := &routeDraft{
			Kind: kind.Name, Skill: skill.Name, Hash: kind.Hash, Model: connection.Model,
			Destination: kind.Destination, Schema: kind.Fields, Main: kind.Main, Fields: fields,
			Duplicate: routeDuplicateKey(skill.Name, kind.SameWhen, fields),
		}
		if len(kind.Sums) > 0 {
			draft.Summary = kind.Sums[len(kind.Sums)-1].Result
		}
		pending.Draft = draft
		if len(problems) != 0 {
			return inbox(problems)
		}
		if err := appendRouteHistory(root, id, "kind_chosen", "router", draft, nil, now); err != nil {
			return time.Minute
		}
		if earlier, ok := routeDuplicate(root, draft.Duplicate); ok && earlier.ID != id {
			return inbox([]routeIssue{{"duplicate", fmt.Sprintf("Looks like the %s sent on %s.", strings.ToLower(draft.Kind), earlier.At.Format("2006-01-02"))}})
		}
		pending.Stage = "ready"
		if err := writeRouteState(folder, pending); err != nil {
			return time.Minute
		}
	}
	if ctx.Err() != nil || c.Root() != root {
		return time.Second
	}
	c.routeMu.Lock()
	defer c.routeMu.Unlock()
	destination := pending.Draft.Destination
	var plan *routeDelivery
	if destination.Kind == "api" {
		var issue *routeIssue
		var retry bool
		plan, issue, retry = routeAPI(ctx, root, folder, record, pending, d.RouteService, now)
		if issue != nil {
			if retry {
				return wait(*issue)
			}
			return inbox([]routeIssue{*issue})
		}
	} else {
		if destination.HoldsForApproval() && !pending.Approved {
			return inbox([]routeIssue{{"confirm_destination", "Review this capture and send it when ready."}})
		}
		plan, err = c.openRouteDelivery(root, folder, record, pending.Draft, d, now)
		if err != nil {
			return wait(routeIssue{"destination_unavailable", "the " + destination.Name + " folder is unavailable"})
		}
		for _, page := range plan.Files {
			if err := copyRouteImage(folder, page, plan.Folder); err != nil {
				return wait(destinationRouteIssue(plan.Label, "page", err))
			}
		}
		for i := range plan.Tables {
			if err := appendRouteTable(plan.Folder, &plan.Tables[i], id, func() error {
				return saveRouteDelivery(filepath.Join(folder, "router-delivery.json"), plan)
			}); err != nil {
				return wait(destinationRouteIssue(plan.Label, "CSV", err))
			}
		}
	}
	if err := rememberRouteDuplicate(root, pending.Draft.Duplicate, id, now); err != nil {
		return wait(routeIssue{"history_write", "the capture history could not be saved"})
	}
	if err := finishRouteHistory(root, folder, id, plan, pending.Draft, now); err != nil {
		return wait(routeIssue{"history_write", "the capture history could not be saved"})
	}
	pending.Stage, pending.Delivered = "delivered", plan.DeliveredAt
	parts := []string{pending.Draft.Kind}
	for _, field := range []string{pending.Draft.Main, pending.Draft.Summary} {
		if value := pending.Draft.Fields.Values[field]; value != "" {
			parts = append(parts, value)
		}
	}
	view.View.Status = "done"
	view.View.Result = ResultLine(strings.Join(parts, ", ") + ", sent to " + plan.Label)
	if destination.Kind == "api" && destination.Change == nil {
		view.View.Result = ResultLine(view.View.Result + ". It can’t be changed from here.")
	}
	if WriteJob(folder, view) != nil || writeRouteState(folder, pending) != nil {
		return time.Minute
	}
	if err := os.Remove(filepath.Join(folder, "inbox")); err != nil && !os.IsNotExist(err) {
		log.Print("capture router step=inbox_cleanup class=unavailable")
	}
	if err := RemoveIndex(root, id); err != nil {
		log.Print("capture router step=index_cleanup class=unavailable")
	}
	c.Emit(view)
	c.EmitReview(root, id, pending.Revision)
	log.Printf("capture router outcome=delivered pages=%d elapsed_ms=%d", len(record.Images), time.Since(started).Milliseconds())
	return 0
}

func (c *Captures) openRouteDelivery(root, folder string, record capture.Record, draft *routeDraft, d Deps, now time.Time) (*routeDelivery, error) {
	target, err := c.routeTarget(draft, d)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(folder, "router-delivery.json")
	encoded, err := os.ReadFile(path)
	if err == nil {
		var plan routeDelivery
		if err := json.Unmarshal(encoded, &plan); err != nil || plan.Folder != target {
			return nil, errors.New("the destination changed during delivery")
		}
		for _, page := range plan.Files {
			if !capture.ValidName(page.Name) || !slices.Contains(record.Images, page.Image) {
				return nil, errors.New("the saved page delivery is invalid")
			}
		}
		for _, table := range plan.Tables {
			if !capture.ValidName(table.Name) || !strings.HasSuffix(table.Name, ".csv") {
				return nil, errors.New("the saved table delivery is invalid")
			}
		}
		return &plan, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	plan, err := buildFolderRoute(root, record, draft, target)
	if err != nil {
		return nil, err
	}
	if err := appendRouteHistory(root, record.ID, "delivery_started", "router", draft, nil, now); err != nil {
		return nil, err
	}
	if err := saveRouteDelivery(path, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (c *Captures) routeTarget(draft *routeDraft, d Deps) (string, error) {
	target := draft.Destination.Folder
	if target == "" {
		if !filepath.IsAbs(d.OperatorRoot) {
			return "", errors.New("your files folder is unavailable")
		}
		target = filepath.Join(d.OperatorRoot, "Captures", routeNamePart(draft.Kind))
		resolved, err := tools.Resolve(d.OperatorRoot, target)
		if err != nil {
			return "", err
		}
		target = resolved
		if err := os.MkdirAll(target, 0700); err != nil {
			return "", err
		}
		target, _ = filepath.EvalSymlinks(target)
		operator, _ := filepath.EvalSymlinks(d.OperatorRoot)
		relative, err := filepath.Rel(operator, target)
		if err != nil || !filepath.IsLocal(relative) || target == "" {
			return "", errors.New("default capture destination left your files folder")
		}
	} else {
		var refusal string
		target, refusal = c.routeFolder(target)
		if refusal != "" {
			return "", errors.New(refusal)
		}
	}
	return target, nil
}

func buildFolderRoute(root string, record capture.Record, draft *routeDraft, target string) (*routeDelivery, error) {
	kind := &skills.CaptureKind{Name: draft.Kind, Fields: draft.Schema, Main: draft.Main, Destination: draft.Destination}
	return prepareRouteDelivery(root, record, kind, draft.Fields, target)
}

type routeDuplicateReceipt struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

func routeDuplicateKey(skill string, keys []string, fields routedFields) string {
	if len(keys) == 0 {
		return ""
	}
	values := []string{skill}
	for _, key := range keys {
		if value := fields.Values[key]; value != "" {
			values = append(values, strings.ToLower(strings.Join(strings.Fields(value), " ")))
		} else {
			return ""
		}
	}
	encoded, _ := json.Marshal(values)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func routeDuplicate(root, key string) (routeDuplicateReceipt, bool) {
	var result routeDuplicateReceipt
	if key == "" {
		return result, false
	}
	data, err := os.ReadFile(filepath.Join(root, "router-seen", key))
	if err != nil || json.Unmarshal(data, &result) != nil {
		return routeDuplicateReceipt{}, false
	}
	return result, true
}

func rememberRouteDuplicate(root, key, id string, now time.Time) error {
	if key == "" {
		return nil
	}
	dir := filepath.Join(root, "router-seen")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(routeDuplicateReceipt{ID: id, At: now.UTC()})
	if err != nil {
		return err
	}
	return WriteMetadata(filepath.Join(dir, key), data)
}
