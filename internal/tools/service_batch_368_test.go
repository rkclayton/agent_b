package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

// Item 368: a batch read's receipt is truthful.

const (
	mib368     = 1 << 20
	bigID368   = "9007199254740993"
	bigNext368 = "9007199254740995"
)

type receiptFixture368 struct {
	tool     *CallService
	mu       sync.Mutex
	seen     []string
	late     atomic.Int32
	retained map[string]string
}

// newReceiptFixture368: "store" answers /big/{id} with one row padded to the size named
// for the id (a and b ¾ MiB, c 1 MiB; "late" is 1 MiB and fails its first read),
// /tickets/{id} with one row, and /num/{id} with an id and a cursor above 2^53.
func newReceiptFixture368(t *testing.T) *receiptFixture368 {
	t.Helper()
	f := &receiptFixture368{retained: map[string]string{}}
	sizes := map[string]int{"a": 3 * mib368 / 4, "b": 3 * mib368 / 4, "c": mib368, "late": mib368, "s": 1024, "huge": 5 * mib368 / 2}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.URL.RequestURI())
		f.mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch parts[0] {
		case "big":
			if parts[1] == "late" && f.late.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprintf(w, `{"items":[{"id":%q,"kind":"k","n":1,"pad":%q}]}`, parts[1], strings.Repeat("x", sizes[parts[1]]-64))
		case "num":
			if r.URL.Query().Get("cursor") == "" {
				fmt.Fprintf(w, `{"items":[{"id":%s}],"next":%s}`, bigID368, bigNext368)
				return
			}
			_, _ = w.Write([]byte(`{"items":[],"next":null}`))
		default:
			fmt.Fprintf(w, `{"items":[{"id":%q,"kind":"k"}]}`, parts[1])
		}
	}))
	t.Cleanup(server.Close)
	f.tool = NewCallService(map[string]config.Service{
		"store": {Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 4096},
		"other": {Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64},
	})
	f.tool.SetResultSource(func(_ *session.Session, id string) (string, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		content, ok := f.retained[id]
		return content, ok
	})
	return f
}

// call runs one call_service call and keeps its content as a retained result named id.
func (f *receiptFixture368) call(t *testing.T, id string, args map[string]any) CallDetail {
	t.Helper()
	detail := f.tool.CallDetailed(context.Background(), &session.Session{ID: "chat"}, args)
	if detail.Err == nil {
		f.mu.Lock()
		f.retained[id] = detail.Content
		f.mu.Unlock()
	}
	return detail
}

func (f *receiptFixture368) requests(reset bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := strings.Join(f.seen, " ")
	if reset {
		f.seen = nil
	}
	return seen
}

func (f *receiptFixture368) source(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.retained[id]
}

func (f *receiptFixture368) count(t *testing.T, resultID string) aggregateResult {
	t.Helper()
	detail := f.call(t, "count-"+resultID, map[string]any{"aggregate": map[string]any{"result_id": resultID, "rows": "results.*.items[]", "group_by": []any{"id"}}})
	if detail.Err != nil {
		t.Fatal(detail.Err)
	}
	var out aggregateResult
	if err := json.Unmarshal([]byte(detail.Content), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readsArgs368(service, path string, ids ...any) map[string]any {
	return map[string]any{"service": service, "reads": map[string]any{"path": path, "ids": ids}}
}

func targetOf368(receipt coverageReceipt, id string) readTarget {
	for _, target := range receipt.Targets {
		if target.ID == id {
			return target
		}
	}
	return readTarget{}
}

// The reviewer's two cases: one retained row with bodies_omitted 1 counts one row and
// says partial; the same receipt with nothing omitted stays complete.
func TestAReceiptWithAnOmittedBodyCountsItsRowsAsPartial368(t *testing.T) {
	tool := NewCallService(nil)
	sources := map[string]string{
		"dropped": `{"coverage":"complete: all 2 distinct targets read","status":200,"cursor":{"more":false},"results":{"1":{"items":[{"id":"1"}]}},"bodies_omitted":1}`,
		"whole":   `{"coverage":"complete: all 1 distinct targets read","status":200,"cursor":{"more":false},"results":{"1":{"items":[{"id":"1"}]}}}`,
	}
	tool.SetResultSource(func(_ *session.Session, id string) (string, bool) { content, ok := sources[id]; return content, ok })
	for id, wantComplete := range map[string]bool{"dropped": false, "whole": true} {
		detail := tool.CallDetailed(context.Background(), &session.Session{ID: "chat"}, map[string]any{"aggregate": map[string]any{"result_id": id, "rows": "results.*.items[]"}})
		var out aggregateResult
		if detail.Err != nil || json.Unmarshal([]byte(detail.Content), &out) != nil {
			t.Fatalf("%s: %v %s", id, detail.Err, detail.Content)
		}
		if out.Total != 1 || out.SourceComplete != wantComplete || strings.HasPrefix(out.Summary, "PARTIAL SOURCE") == wantComplete {
			t.Fatalf("%s: total=%d complete=%v summary=%q", id, out.Total, out.SourceComplete, out.Summary)
		}
	}
}

// Acceptance 2 and 3: every target read, one body past the limit is not kept; the receipt
// says PARTIAL with the count and the limit and names it; aggregate counts the kept rows
// and says partial; a resume reads the dropped one, and the two receipts together count
// every row once.
func TestABatchPastTheSizeLimitIsPartialAndItsResumeReadsTheRest368(t *testing.T) {
	f := newReceiptFixture368(t)
	first := receiptOf(t, f.call(t, "first", readsArgs368("store", "big/{id}", "a", "b", "c")))
	if !strings.HasPrefix(first.Coverage, "PARTIAL") || !strings.Contains(first.Coverage, "1 read but not kept") || !strings.Contains(first.Coverage, "2097152-byte") {
		t.Fatalf("coverage: %q", first.Coverage)
	}
	if first.Omitted != 1 || first.Complete != 2 || first.Resume == "" || strings.Join(first.Remainder, ",") != "c" || !strings.HasPrefix(targetOf368(first, "c").Body, "not kept") {
		t.Fatalf("receipt: omitted=%d complete=%d resume=%q remainder=%v c=%+v", first.Omitted, first.Complete, first.Resume, first.Remainder, targetOf368(first, "c"))
	}
	counted := f.count(t, "first")
	if counted.SourceComplete || counted.Total != 2 || !strings.HasPrefix(counted.Summary, "PARTIAL SOURCE") {
		t.Fatalf("count: %+v", counted)
	}
	second := receiptOf(t, f.call(t, "second", map[string]any{"service": "store", "reads": map[string]any{"path": "big/{id}", "resume": first.Resume}}))
	if _, ok := second.Results["c"]; !ok || targetOf368(second, "c").State != "complete" {
		t.Fatalf("the resume did not read c: %+v", second.Targets)
	}
	rest := f.count(t, "second")
	if counted.Total+rest.Total != 3 || rest.SourceComplete || !strings.Contains(second.Coverage, first.Receipt) {
		t.Fatalf("together: %d + %d, coverage %q", counted.Total, rest.Total, second.Coverage)
	}
}

// Acceptance 4: each reader of a receipt's completeness says partial for one with a body
// not kept: aggregate (above), ids_from, a chart, and the step's own coverage.
func TestEveryReaderOfAReceiptSaysPartial368(t *testing.T) {
	f := newReceiptFixture368(t)
	detail := f.call(t, "first", readsArgs368("store", "big/{id}", "a", "b", "c"))
	t.Run("step coverage", func(t *testing.T) {
		coverage, _ := detail.Metadata["coverage"].(map[string]any)
		if coverage["state"] != "partial" || coverage["not_kept"] != 1 {
			t.Fatalf("metadata: %+v", coverage)
		}
	})
	t.Run("ids_from", func(t *testing.T) {
		ids := receiptOf(t, f.call(t, "ids", map[string]any{"service": "store", "reads": map[string]any{"path": "tickets/{id}", "ids_from": map[string]any{"result_id": "first", "field": "results.a.items[].id"}}}))
		if ids.ListComplete || !strings.HasPrefix(ids.Coverage, "PARTIAL") {
			t.Fatalf("ids from a partial receipt: %q", ids.Coverage)
		}
	})
	t.Run("chart", func(t *testing.T) {
		// a chart source is at most 256 KiB, so this receipt keeps one small body and drops one past the limit
		if small := f.call(t, "small", readsArgs368("store", "big/{id}", "s", "huge")); small.Err != nil || !strings.HasPrefix(receiptOf(t, small).Coverage, "PARTIAL") {
			t.Fatalf("small receipt: %v %s", small.Err, receiptOf(t, small).Coverage)
		}
		chart := NewVisualization(func(_ *session.Session, id string) (string, bool) { return f.source(id), id == "small" })
		drawn := chart.CallDetailed(context.Background(), &session.Session{ID: "chat"}, map[string]any{"html": `<ab-table rows="small" path="results.s.items"></ab-table>`})
		view, _ := drawn.Metadata["visualization"].(map[string]any)
		if drawn.Err != nil || view == nil || !strings.Contains(view["html"].(string), "partial: the result holds only some of the rows") {
			t.Fatalf("chart: %v %+v", drawn.Err, view)
		}
	})
}

// Acceptance 6: a resume is for the same request only.
func TestAResumeOfAnotherRequestIsRefused368(t *testing.T) {
	f := newReceiptFixture368(t)
	page := map[string]any{"param": "cursor", "cursor": "next"}
	first := receiptOf(t, f.call(t, "first", map[string]any{"service": "store", "reads": map[string]any{"path": "big/{id}", "ids": []any{"a", "b", "c"}, "query": map[string]any{"state": "open"}, "page": page}}))
	cases := []struct {
		name, service, path, differs string
		query, page                  map[string]any
	}{
		{"a changed path", "store", "tickets/{id}", "path", map[string]any{"state": "open"}, page},
		{"a changed query value", "store", "big/{id}", "query", map[string]any{"state": "closed"}, page},
		{"changed paging", "store", "big/{id}", "paging", map[string]any{"state": "open"}, map[string]any{"param": "page"}},
		{"a changed service", "other", "big/{id}", "service", map[string]any{"state": "open"}, page},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			detail := f.call(t, "x", map[string]any{"service": c.service, "reads": map[string]any{"path": c.path, "query": c.query, "page": c.page, "resume": first.Receipt}})
			if detail.Err == nil || !strings.HasPrefix(detail.Err.Error(), "invalid argument: ") || !strings.Contains(detail.Err.Error(), c.differs) || !strings.Contains(detail.Err.Error(), "new batch") {
				t.Fatalf("%v", detail.Err)
			}
		})
	}
	t.Run("the same request", func(t *testing.T) {
		same := receiptOf(t, f.call(t, "same", map[string]any{"service": "store", "reads": map[string]any{"path": "big/{id}", "query": map[string]any{"state": "open"}, "page": page, "resume": first.Receipt}}))
		if same.Expected != 3 || targetOf368(same, "c").State != "complete" {
			t.Fatalf("same request: %q %+v", same.Coverage, same.Targets)
		}
	})
}

// Acceptance 7: numbers stay as the service sent them.
func TestNumbersInAReplyStayExact368(t *testing.T) {
	f := newReceiptFixture368(t)
	detail := f.call(t, "nums", map[string]any{"service": "store", "reads": map[string]any{"path": "num/{id}", "ids": []any{"one"}, "page": map[string]any{"param": "cursor", "cursor": "next"}}})
	if detail.Err != nil || !strings.Contains(detail.Content, bigID368) || strings.Contains(detail.Content, "9007199254740992") {
		t.Fatalf("kept body: %v %s", detail.Err, detail.Content)
	}
	if seen := f.requests(false); !strings.Contains(seen, "cursor="+bigNext368) {
		t.Fatalf("next cursor: %v", seen)
	}
	single := f.call(t, "single", map[string]any{"service": "store", "reads": map[string]any{"path": "num/{id}", "ids": []any{"one"}}})
	if single.Err != nil {
		t.Fatal(single.Err)
	}
	f.requests(true)
	if ids := f.call(t, "ids", map[string]any{"service": "store", "reads": map[string]any{"path": "tickets/{id}", "ids_from": map[string]any{"result_id": "single", "field": "results.one.items[].id"}}}); ids.Err != nil || f.requests(false) != "/tickets/"+bigID368 {
		t.Fatalf("ids_from: %v %v", ids.Err, f.requests(false))
	}
	counted := f.count(t, "single")
	if len(counted.Groups) != 1 || counted.Groups[0].Key["id"] != bigID368 {
		t.Fatalf("group key: %+v", counted.Groups)
	}
}

// Acceptance 8: carried bodies count toward the one limit.
func TestTheSizeLimitHoldsAcrossAResume368(t *testing.T) {
	f := newReceiptFixture368(t)
	first := receiptOf(t, f.call(t, "first", readsArgs368("store", "big/{id}", "a", "b", "late")))
	if first.Failed != 1 || first.Complete != 2 {
		t.Fatalf("first: %q", first.Coverage)
	}
	second := receiptOf(t, f.call(t, "second", map[string]any{"service": "store", "reads": map[string]any{"path": "big/{id}", "resume": first.Receipt}}))
	kept, _ := json.Marshal(second.Results)
	if len(kept) > batchMaxBodyBytes+4096 || !strings.HasPrefix(second.Coverage, "PARTIAL") {
		t.Fatalf("kept %d bytes across a resume; coverage %q", len(kept), second.Coverage)
	}
	if _, ok := second.Results["late"]; !ok {
		t.Fatalf("the new read was not kept: %q", second.Coverage)
	}
	for _, id := range []string{"a", "b"} {
		if _, ok := second.Results[id]; !ok && !strings.Contains(targetOf368(second, id).Body, first.Receipt) {
			t.Fatalf("%s is neither kept nor named: %+v", id, targetOf368(second, id))
		}
	}
}

// Acceptance 9: a cancel during dispatch leaves each slot to its one writer. Hosted CI
// runs it under -race, 200 times.
func TestACancelDuringDispatchHasOneWriterPerTarget368(t *testing.T) {
	var reached sync.Map
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/t/")
		reached.Store(id, true)
		if id == "5" {
			cancel()
		}
		fmt.Fprintf(w, `{"id":%q}`, id)
	}))
	defer server.Close()
	tool := NewCallService(map[string]config.Service{"svc": {Kind: "http", BaseURL: server.URL, Auth: "none", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 64}})
	list := ids(1, 40)
	receipt := receiptOf(t, tool.CallDetailed(ctx, &session.Session{ID: "chat"}, map[string]any{"service": "svc", "reads": map[string]any{"path": "t/{id}", "ids": list, "concurrency": float64(4)}}))
	for _, target := range receipt.Targets {
		_, wasReached := reached.Load(target.ID)
		if target.State == "complete" && !wasReached {
			t.Fatalf("%s complete without a read", target.ID)
		}
		if wasReached && target.Reason == "cancelled before it was read" {
			t.Fatalf("%s was handed to a worker and read, but the dispatcher wrote over its result", target.ID)
		}
		if target.State == "" {
			t.Fatalf("%s has no state", target.ID)
		}
	}
}
