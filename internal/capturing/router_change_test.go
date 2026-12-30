package capturing

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/skills"
)

func deliveredReviewFixture(t *testing.T, c *Captures, now time.Time) (capture.Record, *routeDraft, *routeDelivery) {
	t.Helper()
	root, id := c.Root(), capture.NewID()
	record, _ := routerPhoto(t, root, id)
	draft := routerDraft(t, c, id, "")
	if wait := c.routeOne(t.Context(), root, id, now); wait != 0 {
		t.Fatalf("the initial delivery did not finish: %v", wait)
	}
	plan, err := readSavedDelivery(filepath.Join(root, id))
	if err != nil {
		t.Fatal(err)
	}
	return record, &draft, plan
}

func TestCaptureChangesPreserveHistory771(t *testing.T) {
	c := routerFixture(t)
	now := time.Now()
	var modelCalls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		reply := `{"kind":"Receipt","multiple":false,"fields":{"vendor":"Cedar Supply"}}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}}})
	}))
	defer model.Close()
	d := c.deps()
	connection := config.Connection{ID: "test", BaseURL: model.URL, Model: "test"}
	d.Scheduler = agent.NewScheduler(&agent.Runner{}, nil, d.Bus, func() config.Config { return config.Config{Connections: []config.Connection{connection}} })
	d.RouteModel = func() *config.Connection { return &connection }
	d.Kinds = func() []skills.Skill {
		return []skills.Skill{{Name: "test-receipt", Enabled: true, Valid: true, CaptureKind: &skills.CaptureKind{
			Name: "Receipt", Main: "vendor", Instruction: "Read the store.", Fields: []skills.CaptureField{{Name: "vendor", Type: "text", Source: "printed"}},
			Destination: skills.CaptureDestination{Kind: "folder", Name: "Receipt"},
		}}}
	}
	c.Use(func() Deps { return d })
	record, draft, original := deliveredReviewFixture(t, c, now)
	root, folder := c.Root(), filepath.Join(c.Root(), record.ID)
	base, err := os.ReadFile(filepath.Join(root, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	const corrected = "Corrected supplier"
	if err := c.ChangeRoute(t.Context(), RouteChange{ID: record.ID, Action: "correct", Field: "vendor", Value: corrected}, "this PC", now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(original.Folder, original.Files[0].Name)); !os.IsNotExist(err) {
		t.Fatal("the file named after the old field still exists")
	}
	change := RouteChange{ID: record.ID, Action: "move", Revision: 1, Kind: "Receipt"}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- c.ChangeRoute(t.Context(), change, "test phone", now) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("one concurrent change must win: %v / %v", first, second)
	}
	state, err := readRouteState(folder)
	if err != nil || state.Draft.Kind != "Receipt" || modelCalls.Load() != 1 {
		t.Fatalf("first move: %+v model=%d error=%v", state, modelCalls.Load(), err)
	}
	if err := c.ChangeRoute(t.Context(), RouteChange{ID: record.ID, Action: "move", Kind: draft.Kind, Revision: 2}, "this PC", now); err != nil {
		t.Fatal(err)
	}
	state, err = readRouteState(folder)
	if err != nil || state.Draft.Fields.Values["vendor"] != corrected || modelCalls.Load() != 1 {
		t.Fatalf("restored kind: %+v model=%d error=%v", state, modelCalls.Load(), err)
	}
	assertReviewRow(t, original.Folder, "Proof.csv", record.ID, true)
	assertReviewRow(t, filepath.Join(d.OperatorRoot, "Captures", "Receipt"), "Receipt.csv", record.ID, false)
	history, err := os.ReadFile(filepath.Join(root, "history.jsonl"))
	if err != nil || !bytes.HasPrefix(history, base) || bytes.Count(history, []byte(`"step":"moved"`)) != 2 || !bytes.Contains(history, []byte(`"after":"Corrected supplier"`)) {
		t.Fatalf("the history did not preserve its original bytes and changes: %v", err)
	}
	corrections, err := os.ReadFile(filepath.Join(root, "corrections", "proof.jsonl"))
	if err != nil || !bytes.Contains(corrections, []byte(`"count":1`)) || !bytes.Contains(corrections, []byte(`"field":"vendor"`)) {
		t.Fatalf("the per-skill correction was not recorded: %v", err)
	}
}

func TestCaptureChangeCompletesAfterInterruption771(t *testing.T) {
	c := routerFixture(t)
	now := time.Now()
	record, previous, old := deliveredReviewFixture(t, c, now)
	root, folder := c.Root(), filepath.Join(c.Root(), record.ID)
	state, err := readRouteState(folder)
	if err != nil {
		t.Fatal(err)
	}
	next := *previous
	next.Kind, next.Destination.Name = "Receipt", "Receipt"
	target, err := c.routeTarget(&next, c.deps())
	if err != nil {
		t.Fatal(err)
	}
	newPlan, err := buildFolderRoute(root, record, &next, target)
	if err != nil {
		t.Fatal(err)
	}
	mutation := &routeMutation{ID: capture.NewID(), Change: RouteChange{ID: record.ID, Action: "move", Kind: next.Kind}, Who: "fixture",
		At: now, Before: state, After: state, Old: old, New: newPlan, Phase: "apply"}
	mutation.After.Revision, mutation.After.Draft = 1, &next
	if err := appendMutationHistory(root, mutation, "change_started"); err != nil {
		t.Fatal(err)
	}
	if err := saveRouteMutation(folder, mutation); err != nil {
		t.Fatal(err)
	}
	if err := copyRouteImage(folder, newPlan.Files[0], newPlan.Folder); err != nil {
		t.Fatal(err)
	}
	restarted := &Captures{host: c.host}
	defer restarted.Close()
	if wait := restarted.routeOne(t.Context(), root, record.ID, now); wait != 0 {
		t.Fatalf("the restarted process did not finish the move: %v", wait)
	}
	if _, err := os.Stat(filepath.Join(old.Folder, old.Files[0].Name)); !os.IsNotExist(err) {
		t.Fatal("the superseded original destination copy survived the completed move")
	}
	assertReviewRow(t, old.Folder, "Proof.csv", record.ID, false)
	assertReviewRow(t, newPlan.Folder, "Receipt.csv", record.ID, true)
}

func TestCaptureTakeBackAndRestoreDay771(t *testing.T) {
	c := routerFixture(t)
	now := time.Now()
	var changed string
	for i := range 12 {
		record, _, plan := deliveredReviewFixture(t, c, now)
		if i == 5 {
			changed = record.ID
			if err := os.WriteFile(filepath.Join(plan.Folder, plan.Files[0].Name), []byte("edited by the person"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	filter := RouteReviewFilter{Day: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Local().Format("2006-01-02"), Status: "delivered"}
	page, err := c.ReviewRoutes(t.Context(), "", filter, now)
	if err != nil || len(page.Items) != 12 {
		t.Fatalf("the selected day did not return twelve captures: %d %v", len(page.Items), err)
	}
	for _, item := range page.Items {
		err := c.ChangeRoute(t.Context(), RouteChange{ID: item.ID, Action: "take_back", Revision: item.Revision}, "this PC", now)
		if item.ID == changed {
			if err == nil || !strings.Contains(err.Error(), "moved, renamed or changed") {
				t.Fatalf("the edited file was not left in place: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	filter.Status = "taken_back"
	page, err = c.ReviewRoutes(t.Context(), "", filter, now)
	if err != nil || len(page.Items) != 11 {
		t.Fatalf("expected eleven returnable captures: %d %v", len(page.Items), err)
	}
	for _, item := range page.Items {
		if err := c.ChangeRoute(t.Context(), RouteChange{ID: item.ID, Action: "put_back", Revision: item.Revision}, "this PC", now); err != nil {
			t.Fatal(err)
		}
		folder := filepath.Join(c.Root(), item.ID)
		plan, err := readSavedDelivery(folder)
		if err != nil {
			t.Fatal(err)
		}
		assertReviewRow(t, plan.Folder, "Proof.csv", item.ID, true)
		if err := verifyRoutePage(plan.Folder, plan.Files[0], false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCaptureCannotTakeBackAnIrreversibleAPI771(t *testing.T) {
	var requests atomic.Int32
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"id":"stock-1"}`))
	}))
	defer shop.Close()
	no := false
	c, record, _, _ := apiCaptureFixture(t, shop.URL, &no, "")
	now := time.Now()
	if wait := c.routeOne(t.Context(), c.Root(), record.ID, now); wait != 0 {
		t.Fatal(wait)
	}
	err := c.ChangeRoute(t.Context(), RouteChange{ID: record.ID, Action: "take_back"}, "this PC", now)
	if err == nil || !strings.Contains(err.Error(), "can’t be taken back") || requests.Load() != 1 {
		t.Fatalf("the irreversible destination was not protected: %v (%d calls)", err, requests.Load())
	}
}

func assertReviewRow(t *testing.T, folder, file, id string, expected bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(folder, file))
	if err != nil {
		t.Fatal(err)
	}
	count := bytes.Count(raw, []byte(id))
	if expected && count != 1 || !expected && count != 0 {
		t.Fatalf("capture appears %d times in %s", count, file)
	}
}
