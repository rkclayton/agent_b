package capturing

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"harness/internal/capture"
	"harness/internal/skills"
)

func TestCaptureReviewIndexKeepsChangesAfterRestart773(t *testing.T) {
	c := routerFixture(t)
	now := time.Now()
	record, _, _ := deliveredReviewFixture(t, c, now)
	if _, err := c.ReviewRoutes(t.Context(), "", RouteReviewFilter{}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.ChangeRoute(t.Context(), RouteChange{ID: record.ID, Action: "correct", Field: "vendor", Value: "Updated supplier"}, "this PC", now); err != nil {
		t.Fatal(err)
	}
	reopened := &Captures{host: c.host}
	page, err := reopened.ReviewRoutes(t.Context(), "", RouteReviewFilter{Search: "Updated supplier"}, now)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != record.ID || page.Items[0].Revision != 1 {
		t.Fatalf("updated result after reopening: %+v, %v", page, err)
	}
}

func TestCaptureReviewAtFiveThousand773(t *testing.T) {
	if os.Getenv("AGENTB_CAPTURE_REVIEW_SCALE") != "1" {
		t.Skip("run the seeded capture-store measurement explicitly")
	}
	c := routerFixture(t)
	d := c.deps()
	d.Kinds = func() []skills.Skill { return []skills.Skill{{CaptureKind: &skills.CaptureKind{Name: "Invoice"}}} }
	c.Use(func() Deps { return d })
	root := c.Root()
	now := time.Date(2026, 12, 30, 13, 0, 0, 0, time.UTC)
	var latest string
	seed := func(from, to int) {
		t.Helper()
		for number := from; number < to; number++ {
			id := fmt.Sprintf("%032x", number+1)
			folder := filepath.Join(root, id)
			if err := os.MkdirAll(folder, 0700); err != nil {
				t.Fatal(err)
			}
			record := capture.Record{V: 1, ID: id, CapturedAt: now.Add(time.Duration(number) * time.Second), Source: capture.Source{Device: "Alex’s phone", Engine: "fixture"},
				Images: []capture.Image{}, Pages: []capture.Page{{Text: "Synthetic receipt"}}}
			state := routerState{Stage: "inbox", Draft: &routeDraft{Kind: "Invoice", Main: "vendor", Fields: routedFields{Values: map[string]string{
				"vendor": fmt.Sprintf("Shop %05d", number), "total": "27.50", "currency": "USD",
			}}}}
			for name, value := range map[string]any{"capture.json": record, "router.json": state, "destination.json": capture.Destination{Pairing: "fixture", Automatic: true}} {
				body, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(folder, name), body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			latest = id
		}
	}
	check := func(size int) {
		t.Helper()
		started := time.Now()
		page, err := c.ReviewRoutes(t.Context(), "", RouteReviewFilter{}, now)
		opening := time.Since(started)
		if err != nil || page.Needs != size || len(page.Items) != 50 || page.Before == "" || page.Items[0].ID != latest {
			t.Fatalf("wrong first page: items=%d needs=%d error=%v", len(page.Items), page.Needs, err)
		}
		started = time.Now()
		reply, err := c.ReviewRoutes(t.Context(), "fixture", RouteReviewFilter{Search: "Shop 03999"}, now)
		search := time.Since(started)
		if err != nil || len(reply.Items) != 1 || reply.Items[0].Name != "Shop 03999" {
			t.Fatalf("search got %d items: %v", len(reply.Items), err)
		}
		started = time.Now()
		count, ready := c.ReviewBadgeSnapshot()
		badge := time.Since(started)
		if !ready || count != size {
			t.Fatalf("badge got %d, ready=%t", count, ready)
		}
		restarted := &Captures{host: c.host}
		started = time.Now()
		page, err = restarted.ReviewRoutes(t.Context(), "", RouteReviewFilter{}, now)
		restartOpen := time.Since(started)
		if err != nil || page.Needs != size || len(page.Items) != 50 || page.Items[0].ID != latest {
			t.Fatalf("restart: items=%d needs=%d error=%v", len(page.Items), page.Needs, err)
		}
		t.Logf("captures=%d cold-open=%v restart-open=%v search=%v cached-badge=%v", size, opening, restartOpen, search, badge)
	}
	seed(0, 5000)
	check(5000)
	seed(5000, maxIndexedCaptures)
	c.reviewMu.Lock()
	c.review = nil
	c.reviewMu.Unlock()
	check(maxIndexedCaptures)
}
