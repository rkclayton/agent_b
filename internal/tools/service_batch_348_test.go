package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
)

// fakeClock advances only when a read waits, so rate-limit pauses and
// deadlines are exact and instant.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (f *fakeClock) Now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
	return nil
}

type batchFixture struct {
	tool   *CallService
	clock  *fakeClock
	hits   sync.Map // path → count
	limits atomic.Int32
}

func (f *batchFixture) count(path string) int {
	value, _ := f.hits.LoadOrStore(path, new(atomic.Int32))
	return int(value.(*atomic.Int32).Load())
}

// newBatchFixture: "tickets" answers /tickets/{id}: ids 1–133 are records,
// 134–140 are 403, 141–145 never answer before a 429 storm ends, "empty"
// returns []; pages answers /pages/{id}?page=n with records until page 3.
// "other" is an unrelated service.
func newBatchFixture(t *testing.T, limited func(id int) bool) *batchFixture {
	t.Helper()
	f := &batchFixture{clock: &fakeClock{now: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter, _ := f.hits.LoadOrStore(r.URL.Path, new(atomic.Int32))
		counter.(*atomic.Int32).Add(1)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		w.Header().Set("Content-Type", "application/json")
		if len(parts) == 2 && parts[0] == "pages" {
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page >= 3 {
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			fmt.Fprintf(w, `{"items":[{"page":%d}]}`, page)
			return
		}
		if len(parts) == 2 && parts[1] == "empty" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		id, _ := strconv.Atoi(parts[len(parts)-1])
		switch {
		case limited != nil && limited(id):
			f.limits.Add(1)
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		case id > 133 && id <= 140:
			w.WriteHeader(http.StatusForbidden)
		default:
			fmt.Fprintf(w, `{"id":%d,"name":"record %d"}`, id, id)
		}
	})
	tickets := httptest.NewServer(handler)
	other := httptest.NewServer(handler)
	t.Cleanup(tickets.Close)
	t.Cleanup(other.Close)
	f.tool = NewCallService(map[string]config.Service{
		"tickets": {Kind: "http", BaseURL: tickets.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64},
		"other":   {Kind: "http", BaseURL: other.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64},
	})
	f.tool.SetClockForTest(f.clock.Now, f.clock.Sleep)
	return f
}

func receiptOf(t *testing.T, detail CallDetail) coverageReceipt {
	t.Helper()
	if detail.Err != nil {
		t.Fatal(detail.Err)
	}
	var receipt coverageReceipt
	if err := json.Unmarshal([]byte(detail.Content), &receipt); err != nil {
		t.Fatalf("%v: %s", err, detail.Content)
	}
	return receipt
}

func ids(from, to int, extra ...string) []any {
	out := []any{}
	for id := from; id <= to; id++ {
		out = append(out, strconv.Itoa(id))
	}
	for _, id := range extra {
		out = append(out, id)
	}
	return out
}

// Item 348 checks 1–4.
func TestBatchReadsReportCoverageFromResponses348(t *testing.T) {
	item := &session.Session{ID: "chat"}

	t.Run("145 expected with 133 successes is not complete", func(t *testing.T) {
		// 141–145 stay rate limited until retries run out
		f := newBatchFixture(t, func(id int) bool { return id > 140 })
		list := ids(1, 145, "7", "7", "12") // three repeats
		receipt := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": list}}))
		if receipt.Expected != 145 || receipt.Supplied != 148 || receipt.Duplicates != 3 || receipt.Complete != 133 || receipt.Failed != 7 || receipt.Unattempted != 5 {
			t.Fatalf("counts: %+v", receipt.Coverage)
		}
		if !strings.HasPrefix(receipt.Coverage, "PARTIAL: 133 of 145") || len(receipt.Remainder) != 5 || receipt.Resume == "" {
			t.Fatalf("receipt: %q remainder=%v", receipt.Coverage, receipt.Remainder)
		}
		if f.count("/tickets/7") != 1 {
			t.Fatalf("a repeated id was read %d times", f.count("/tickets/7"))
		}
		if f.count("/tickets/137") != 1 {
			t.Fatal("a 403 was retried as a rate limit")
		}
		if f.count("/tickets/141") != batchMaxAttempts {
			t.Fatalf("429 exhaustion: %d attempts", f.count("/tickets/141"))
		}
		for _, target := range receipt.Targets {
			if target.ID == "141" && (target.State != "unattempted" || !strings.Contains(target.Reason, "retries used up")) {
				t.Fatalf("exhausted target: %+v", target)
			}
		}
	})

	t.Run("429 recovery honors Retry-After across pending reads, and another service goes on", func(t *testing.T) {
		var limited atomic.Int32
		f := newBatchFixture(t, func(id int) bool { return id == 5 && limited.Add(1) == 1 })
		start := f.clock.Now()
		receipt := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": ids(1, 10), "concurrency": float64(2)}}))
		if receipt.Complete != 10 || receipt.Retries != 1 || receipt.Coverage != "complete: all 10 distinct targets read" {
			t.Fatalf("recovery: %+v", receipt)
		}
		if waited := f.clock.Now().Sub(start); waited < 2*time.Second {
			t.Fatalf("Retry-After was not honored: %s", waited)
		}
		// the tickets pause does not hold the unrelated service
		f.tool.setPause("tickets", f.clock.Now().Add(time.Hour))
		other := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "other", "reads": map[string]any{"path": "x/{id}", "ids": ids(1, 3)}}))
		if other.Complete != 3 {
			t.Fatalf("other service: %+v", other)
		}
		// a pause longer than the deadline leaves a resumable remainder at once
		held := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": ids(20, 22), "deadline_s": float64(30)}}))
		if held.Unattempted != 3 || held.Resume == "" || !strings.Contains(held.Targets[0].Reason, "past the deadline") {
			t.Fatalf("deadline: %+v", held)
		}
	})

	t.Run("an HTTP-date Retry-After", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
		if got := retryDelay(map[string]any{"Retry-After": now.Add(7 * time.Second).Format(http.TimeFormat)}, 0, now); got != 7*time.Second {
			t.Fatalf("date: %s", got)
		}
		if got := retryDelay(map[string]any{}, 3, now); got != 8*time.Second {
			t.Fatalf("backoff: %s", got)
		}
		if got := retryDelay(map[string]any{}, 10, now); got != batchMaxBackoff {
			t.Fatalf("bounded backoff: %s", got)
		}
	})

	t.Run("empty results count, pagination is followed and a cut-off one is partial", func(t *testing.T) {
		f := newBatchFixture(t, nil)
		receipt := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": []any{"empty"}}}))
		if receipt.Complete != 1 || !receipt.Targets[0].Empty || !strings.HasPrefix(receipt.Coverage, "complete") {
			t.Fatalf("empty: %+v", receipt)
		}
		paged := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "pages/{id}", "ids": []any{"a"}, "page": map[string]any{"param": "page", "start": float64(1)}}}))
		if paged.Complete != 1 || paged.Targets[0].Pages != 3 {
			t.Fatalf("pages: %+v", paged.Targets)
		}
		cut := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "pages/{id}", "ids": []any{"a"}, "page": map[string]any{"param": "page", "start": float64(1), "max": float64(1)}}}))
		if cut.Partial != 1 || cut.Targets[0].NextPage != 2 || !strings.HasPrefix(cut.Coverage, "PARTIAL") {
			t.Fatalf("incomplete pagination: %+v", cut.Targets)
		}
	})

	t.Run("cancellation keeps finished reads and resume does not redo them", func(t *testing.T) {
		f := newBatchFixture(t, nil)
		ctx, cancel := context.WithCancel(context.Background())
		var seen atomic.Int32
		f.tool.SetClockForTest(func() time.Time {
			if seen.Add(1) > 60 {
				cancel()
			}
			return f.clock.Now()
		}, f.clock.Sleep)
		first := receiptOf(t, f.tool.CallDetailed(ctx, item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": ids(1, 40), "concurrency": float64(1)}}))
		if first.Complete == 0 || first.Complete == 40 || first.Resume == "" {
			t.Fatalf("cancelled: complete=%d resume=%q", first.Complete, first.Resume)
		}
		f.tool.SetClockForTest(f.clock.Now, f.clock.Sleep)
		before := f.count("/tickets/1")
		second := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "resume": first.Resume}}))
		if second.Complete != 40 || f.count("/tickets/1") != before || len(second.Results) != 40 {
			t.Fatalf("resume: complete=%d reread=%d results=%d", second.Complete, f.count("/tickets/1")-before, len(second.Results))
		}
	})

	t.Run("ids from a retained result whose list was cut cover only that list", func(t *testing.T) {
		f := newBatchFixture(t, nil)
		f.tool.SetResultSource(func(_ *session.Session, id string) (string, bool) {
			return `{"status":200,"body":{"items":[{"id":1},{"id":2},{"id":2}]},"cursor":{"more":true}}`, id == "list-call"
		})
		receipt := receiptOf(t, f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids_from": map[string]any{"result_id": "list-call", "field": "body.items[].id"}}}))
		if receipt.Expected != 2 || receipt.Complete != 2 || receipt.ListComplete || !strings.Contains(receipt.Coverage, "only the supplied list") {
			t.Fatalf("enumeration: %+v", receipt.Coverage)
		}
		if detail := f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids_from": map[string]any{"result_id": "someone-elses", "field": "body.items[].id"}}}); detail.Err == nil {
			t.Fatal("a result outside this chat was used")
		}
	})

	t.Run("a helper grant and the permissions hold for every target", func(t *testing.T) {
		f := newBatchFixture(t, nil)
		helper := &session.Session{ID: "helper", ReadGrant: "other"}
		if detail := f.tool.CallDetailed(context.Background(), helper, map[string]any{"service": "tickets", "reads": map[string]any{"path": "tickets/{id}", "ids": ids(1, 2)}}); detail.Err == nil || f.count("/tickets/1") != 0 {
			t.Fatal("a batch went outside the helper's grant")
		}
		if detail := f.tool.CallDetailed(context.Background(), item, map[string]any{"service": "tickets", "method": "POST", "reads": map[string]any{"path": "tickets/{id}", "ids": ids(1, 2)}}); detail.Err == nil {
			t.Fatal("a batch write was accepted")
		}
	})
}

// Item 35u: reads follows a cursor named in the page's body, reads one list to its end
// when the path has no {id}, and puts {id} into a query value; a granted helper may count.
func TestReadsFollowACursorAndAWindowInTheQuery35u(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	takeRequests := func() []string {
		mu.Lock()
		defer mu.Unlock()
		requests := seen
		seen = nil
		return requests
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.RequestURI())
		mu.Unlock()
		cursor := r.URL.Query().Get("cursor")
		switch {
		case r.URL.Path == "/devices" && cursor == "":
			_, _ = w.Write([]byte(`{"items":[{"id":1},{"id":2}],"meta":{"next":"c2"}}`))
		case r.URL.Path == "/devices" && cursor == "c2":
			_, _ = w.Write([]byte(`{"items":[{"id":3}],"meta":{"next":""}}`))
		case r.URL.Path == "/alerts":
			_, _ = w.Write([]byte(`{"items":[{"day":"` + r.URL.Query().Get("from") + `"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	tool := NewCallService(map[string]config.Service{"fleet": {Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64}})
	detail := tool.CallDetailed(context.Background(), nil, map[string]any{"service": "fleet", "reads": map[string]any{"path": "devices", "page": map[string]any{"param": "cursor", "cursor": "meta.next"}}})
	if detail.Err != nil || !strings.Contains(detail.Content, `"complete":1`) || !strings.Contains(detail.Content, `"id":3`) {
		t.Fatalf("cursor read: %v %s", detail.Err, detail.Content)
	}
	if requests := takeRequests(); strings.Join(requests, " ") != "/devices /devices?cursor=c2" {
		t.Fatalf("requests=%v", requests)
	}
	detail = tool.CallDetailed(context.Background(), nil, map[string]any{"service": "fleet", "reads": map[string]any{"path": "alerts", "ids": []any{"2026-12-01", "2026-12-02"}, "query": map[string]any{"from": "{id}T00:00:00Z"}}})
	requests := takeRequests()
	slices.Sort(requests)
	want := []string{"/alerts?from=2026-12-01T00%3A00%3A00Z", "/alerts?from=2026-12-02T00%3A00%3A00Z"}
	if detail.Err != nil || !strings.Contains(detail.Content, `2026-12-02T00:00:00Z`) || !slices.Equal(requests, want) {
		t.Fatalf("window read: %v %v %s", detail.Err, requests, detail.Content)
	}
	if detail = tool.CallDetailed(context.Background(), nil, map[string]any{"service": "fleet", "reads": map[string]any{"path": "alerts", "ids": []any{"1"}}}); detail.Err == nil || !strings.Contains(detail.Err.Error(), "{id}") {
		t.Fatalf("ids without {id}: %v", detail.Err)
	}
	if detail = tool.CallDetailed(context.Background(), nil, map[string]any{"service": "fleet", "reads": map[string]any{"path": "devices", "page": map[string]any{"cursor": "meta.next"}}}); detail.Err == nil || !strings.Contains(detail.Err.Error(), "param") {
		t.Fatalf("cursor without param: %v", detail.Err)
	}
	// a granted helper may count a retained result, and still reach no other service
	helper := &session.Session{ID: "chat-delegate-e-1", ParentSessionID: "chat", ReadGrant: "fleet"}
	if err := tool.checkReadGrant("fleet", map[string]any{"aggregate": map[string]any{"result_id": "x", "rows": "body.items[]"}}); err != nil {
		t.Fatalf("aggregate refused: %v", err)
	}
	if err := tool.checkReadGrant("fleet", map[string]any{"service": "other", "aggregate": map[string]any{}}); err == nil {
		t.Fatal("an aggregate naming another service passed the grant")
	}
	tool.SetHelperResultSource(func(item *session.Session, id string) (string, bool) {
		return `{"status":200,"body":{"items":[{"s":"a"},{"s":"a"},{"s":"b"}]}}`, item == helper && id == "r1"
	})
	detail = tool.CallDetailed(context.Background(), helper, map[string]any{"aggregate": map[string]any{"result_id": "r1", "rows": "body.items[]", "group_by": []any{"s"}}})
	if detail.Err != nil || !strings.Contains(detail.Content, `"summary":"3 rows; a 2; b 1"`) {
		t.Fatalf("helper count: %v %s", detail.Err, detail.Content)
	}
	_, schema := ReadGrantSchema("fleet")
	properties := schema["properties"].(map[string]any)
	if properties["reads"] == nil || properties["aggregate"] == nil {
		t.Fatal("the granted schema has no reads or aggregate")
	}
}
