package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"harness/internal/session"
)

// Item 348: one call_service call reads a set of keyed targets on one
// service. Every target goes through the ordinary single read (its
// permissions, helper grant and saved key), the reads share a bounded pool, a
// 429 pauses every pending read of that service, and the result is a coverage
// receipt built from the responses themselves.
const (
	batchMaxTargets      = 500
	batchMaxConcurrency  = 8
	batchDefaultWorkers  = 4
	batchMaxAttempts     = 5
	batchMaxBodyBytes    = 2 << 20
	batchDefaultDeadline = 60 * time.Second
	batchMaxDeadline     = 300 * time.Second
	batchMaxBackoff      = 30 * time.Second
	batchMaxPages        = 50
	// HelperResultBytes is the largest service result a helper keeps for aggregate and
	// ids_from: a full batch receipt and its envelope (item 35u)
	HelperResultBytes = batchMaxBodyBytes + 256<<10
	batchReceiptsKept = 4
)

type serviceBatchState struct {
	mu       sync.Mutex
	pauses   map[string]time.Time
	receipts []coverageReceipt
	serial   int
	source   func(*session.Session, string) (string, bool)
	helpers  func(*session.Session, string) (string, bool)
	sleep    func(context.Context, time.Duration) error
}

// SetResultSource lets a batch take its IDs from a retained result.
// SetHelperResultSource gives a helper's own service results by id (item 35u): a helper's
// session is not projected, so its results are kept by the runner for its life.
func (c *CallService) SetHelperResultSource(source func(*session.Session, string) (string, bool)) {
	c.batches.mu.Lock()
	c.batches.helpers = source
	c.batches.mu.Unlock()
}

// retained is a result by id: the helper's own first, then the chat's.
func (c *CallService) retained(item *session.Session, id string) (string, bool) {
	c.batches.mu.Lock()
	source, helpers := c.batches.source, c.batches.helpers
	c.batches.mu.Unlock()
	if helpers != nil && item != nil && item.ParentSessionID != "" {
		if content, ok := helpers(item, id); ok {
			return content, true
		}
	}
	if source == nil {
		return "", false
	}
	return source(item, id)
}

func (c *CallService) SetResultSource(source func(*session.Session, string) (string, bool)) {
	c.batches.mu.Lock()
	c.batches.source = source
	c.batches.mu.Unlock()
}

// SetClockForTest hands a case a controlled clock for pauses and deadlines.
func (c *CallService) SetClockForTest(now func() time.Time, sleep func(context.Context, time.Duration) error) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
	c.batches.mu.Lock()
	c.batches.sleep = sleep
	c.batches.mu.Unlock()
}

type readTarget struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Status     int    `json:"status,omitempty"`
	Pages      int    `json:"pages,omitempty"`
	EmptyPages int    `json:"empty_pages,omitempty"`
	Empty      bool   `json:"empty,omitempty"`
	Reason     string `json:"reason,omitempty"`
	NextPage   int    `json:"next_page,omitempty"`
	Retries    int    `json:"retries,omitempty"`
	Body       string `json:"body,omitempty"`
	bodies     []any
}

type coverageReceipt struct {
	Coverage     string         `json:"coverage"`
	Status       int            `json:"status"`
	Cursor       sourceCursor   `json:"cursor"`
	Receipt      string         `json:"receipt"`
	Service      string         `json:"service"`
	ListSource   string         `json:"list_source"`
	ListComplete bool           `json:"list_complete"`
	Supplied     int            `json:"supplied"`
	Expected     int            `json:"expected"`
	Duplicates   int            `json:"duplicates"`
	Complete     int            `json:"complete"`
	Partial      int            `json:"partial"`
	Failed       int            `json:"failed"`
	Unattempted  int            `json:"unattempted"`
	Retries      int            `json:"retries"`
	ElapsedMS    int64          `json:"elapsed_ms"`
	Remainder    []string       `json:"remainder,omitempty"`
	Resume       string         `json:"resume,omitempty"`
	Targets      []readTarget   `json:"targets"`
	Results      map[string]any `json:"results,omitempty"`
	Omitted      int            `json:"bodies_omitted,omitempty"`
	// Elsewhere counts targets read whole whose bodies stay in the receipt this one resumed
	// (item 368): carrying them would pass the size limit.
	Elsewhere int `json:"bodies_elsewhere,omitempty"`
	// request is what the receipt was a request for; a resume must ask for the same (item 368)
	request batchRequest
}

// batchRequest is what a resume must repeat: the same service, path, query, paging and
// source of the list of targets.
type batchRequest struct {
	service, path, query, paging, listSource string
}

func (p batchPlan) request() batchRequest {
	query, _ := json.Marshal(p.query)
	if len(p.query) == 0 {
		query = nil
	}
	paging := ""
	if p.pageParam != "" {
		paging = fmt.Sprintf("param=%s cursor=%s start=%d max=%d", p.pageParam, p.cursorField, p.pageStart, p.maxPages)
	}
	return batchRequest{service: p.service, path: strings.TrimSpace(p.path), query: string(query), paging: paging, listSource: p.listSource}
}

// differs names what differs between a receipt's request and a resume's.
func (r batchRequest) differs(other batchRequest, listGiven bool) []string {
	out := []string{}
	for _, field := range []struct {
		name      string
		was, asks string
	}{{"service", r.service, other.service}, {"path", r.path, other.path}, {"query", r.query, other.query}, {"paging", r.paging, other.paging}} {
		if field.was != field.asks {
			out = append(out, field.name)
		}
	}
	if listGiven && r.listSource != other.listSource {
		out = append(out, "list of targets")
	}
	return out
}

type batchPlan struct {
	service, path, pageParam, listSource string
	// cursorField is where in a page's body the next page's cursor is (item 35u); a page
	// without one is the last, and the first page is asked for without the parameter
	cursorField                  string
	ids                          []string
	supplied, duplicates         int
	listComplete                 bool
	query                        map[string]any
	pageStart, maxPages, workers int
	deadline                     time.Duration
	resume                       *coverageReceipt
}

func (c *CallService) batchClock() (func() time.Time, func(context.Context, time.Duration) error) {
	c.mu.Lock()
	now := c.now
	c.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	c.batches.mu.Lock()
	sleep := c.batches.sleep
	c.batches.mu.Unlock()
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	return now, sleep
}

func (c *CallService) planBatch(item *session.Session, args map[string]any) (batchPlan, error) {
	plan := batchPlan{listComplete: true, pageStart: 1, maxPages: 1, workers: batchDefaultWorkers, deadline: batchDefaultDeadline}
	plan.service, _ = args["service"].(string)
	plan.service = strings.TrimSpace(plan.service)
	if plan.service == "" {
		return plan, errors.New("reads needs service")
	}
	if method, _ := args["method"].(string); method != "" && !strings.EqualFold(method, "GET") {
		return plan, errors.New("reads are GET requests; send method GET or leave it out")
	}
	reads, ok := args["reads"].(map[string]any)
	if !ok {
		return plan, errors.New(`reads must be an object such as {"path":"items/{id}","ids":["1","2"]}`)
	}
	plan.path, _ = reads["path"].(string)
	plan.query, _ = reads["query"].(map[string]any)
	keyed := strings.Contains(plan.path, "{id}") || queryNamesID(plan.query)
	if strings.TrimSpace(plan.path) == "" {
		return plan, errors.New(`reads.path is required, for example "tickets/{id}", or "devices" with page to read one list to its end`)
	}
	raw := []string{}
	listGiven := false
	if list, ok := reads["ids"].([]any); ok {
		for _, value := range list {
			raw = append(raw, idText(value))
		}
		plan.listSource = "supplied"
	}
	if from, ok := reads["ids_from"].(map[string]any); ok {
		resultID, _ := from["result_id"].(string)
		field, _ := from["field"].(string)
		ids, complete, err := c.idsFromResult(item, resultID, field)
		if err != nil {
			return plan, err
		}
		raw, plan.listComplete = append(raw, ids...), complete
		plan.listSource = fmt.Sprintf("result %s field %s", resultID, field)
	}
	if resume, _ := reads["resume"].(string); resume != "" {
		previous, ok := c.receipt(resume)
		if !ok {
			return plan, fmt.Errorf("receipt %s is not one this app kept; read the list again", resume)
		}
		plan.resume = &previous
		listGiven = len(raw) > 0
		if len(raw) == 0 {
			for _, target := range previous.Targets {
				raw = append(raw, target.ID)
			}
			plan.listSource, plan.listComplete = previous.ListSource, previous.ListComplete
		}
	}
	if !keyed && plan.resume == nil {
		// item 35u: one list read to its end, page after page, is one target
		if len(raw) > 0 {
			return plan, errors.New(`ids need {id} in reads.path or in a reads.query value, such as "tickets/{id}"`)
		}
		raw, plan.listSource = []string{plan.path}, "path"
	}
	if len(raw) == 0 {
		return plan, errors.New("reads needs ids, ids_from or resume")
	}
	seen := map[string]bool{}
	plan.supplied = len(raw)
	for _, id := range raw {
		if id == "" {
			continue
		}
		if seen[id] {
			plan.duplicates++
			continue
		}
		seen[id] = true
		plan.ids = append(plan.ids, id)
	}
	if len(plan.ids) > batchMaxTargets {
		return plan, fmt.Errorf("reads takes at most %d distinct targets in one call; this list has %d, so send it in parts", batchMaxTargets, len(plan.ids))
	}
	if page, ok := reads["page"].(map[string]any); ok {
		plan.pageParam, _ = page["param"].(string)
		plan.cursorField, _ = page["cursor"].(string)
		plan.cursorField = strings.TrimSpace(plan.cursorField)
		if plan.cursorField != "" && plan.pageParam == "" {
			return plan, errors.New("reads.page.cursor needs param: the query parameter the cursor is sent in")
		}
		if start, ok := page["start"].(float64); ok && start >= 0 {
			plan.pageStart = int(start)
		}
		plan.maxPages = batchMaxPages
		if most, ok := page["max"].(float64); ok && most >= 1 {
			plan.maxPages = min(int(most), batchMaxPages)
		}
	}
	if workers, ok := reads["concurrency"].(float64); ok && workers >= 1 {
		plan.workers = min(int(workers), batchMaxConcurrency)
	}
	if seconds, ok := reads["deadline_s"].(float64); ok && seconds > 0 {
		plan.deadline = min(time.Duration(seconds*float64(time.Second)), batchMaxDeadline)
	}
	if plan.resume != nil {
		if differs := plan.resume.request.differs(plan.request(), listGiven); len(differs) > 0 {
			return plan, fmt.Errorf("invalid argument: reads.resume %s was for another request: its %s differ; start a new batch without resume", plan.resume.Receipt, strings.Join(differs, ", "))
		}
	}
	return plan, nil
}

// queryNamesID is whether a query value takes the target's id, such as a day's
// window {"from":"{id}T00:00:00Z","to":"{id}T23:59:59Z"} (item 35u).
func queryNamesID(query map[string]any) bool {
	for _, value := range query {
		if text, ok := value.(string); ok && strings.Contains(text, "{id}") {
			return true
		}
	}
	return false
}

func idText(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case nil:
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// idsFromResult walks a retained result's JSON by a dotted field with []
// for arrays, such as body.items[].id. A result whose body was cut, or a
// service result that says more remains, is an incomplete list.
func (c *CallService) idsFromResult(item *session.Session, resultID, field string) ([]string, bool, error) {
	if resultID == "" || field == "" {
		return nil, false, errors.New("ids_from needs result_id and field")
	}
	content, ok := c.retained(item, resultID)
	if !ok {
		return nil, false, fmt.Errorf("result %s is not a retained result of this chat", resultID)
	}
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, false, fmt.Errorf("result %s is not JSON, so ids cannot be taken from it", resultID)
	}
	complete := true
	if object, ok := decoded.(map[string]any); ok {
		if cursor, ok := object["cursor"].(map[string]any); ok && cursor["more"] == true {
			complete = false
		}
	}
	values := walkField(decoded, strings.Split(field, "."))
	ids := make([]string, 0, len(values))
	for _, value := range values {
		ids = append(ids, idText(value))
	}
	if len(ids) == 0 {
		return nil, false, fmt.Errorf("field %s found no ids in result %s", field, resultID)
	}
	return ids, complete, nil
}

func walkField(value any, parts []string) []any {
	if len(parts) == 0 {
		return []any{value}
	}
	part, each := parts[0], strings.HasSuffix(parts[0], "[]")
	part = strings.TrimSuffix(part, "[]")
	next := value
	if part != "" {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		next = object[part]
	}
	if !each {
		return walkField(next, parts[1:])
	}
	list, _ := next.([]any)
	out := []any{}
	for _, element := range list {
		out = append(out, walkField(element, parts[1:])...)
	}
	return out
}

func (c *CallService) receipt(id string) (coverageReceipt, bool) {
	c.batches.mu.Lock()
	defer c.batches.mu.Unlock()
	for _, receipt := range c.batches.receipts {
		if receipt.Receipt == id {
			return receipt, true
		}
	}
	return coverageReceipt{}, false
}

func (c *CallService) keepReceipt(receipt coverageReceipt) {
	c.batches.mu.Lock()
	defer c.batches.mu.Unlock()
	c.batches.receipts = append(c.batches.receipts, receipt)
	if len(c.batches.receipts) > batchReceiptsKept {
		c.batches.receipts = c.batches.receipts[len(c.batches.receipts)-batchReceiptsKept:]
	}
}

// pause is the shared rate-limit pause of one service.
func (c *CallService) pause(service string) time.Time {
	c.batches.mu.Lock()
	defer c.batches.mu.Unlock()
	return c.batches.pauses[service]
}

func (c *CallService) setPause(service string, until time.Time) {
	c.batches.mu.Lock()
	defer c.batches.mu.Unlock()
	if c.batches.pauses == nil {
		c.batches.pauses = map[string]time.Time{}
	}
	if until.After(c.batches.pauses[service]) {
		c.batches.pauses[service] = until
	}
}

// retryDelay reads Retry-After as seconds or an HTTP date; without a usable
// one it backs off 1, 2, 4… seconds up to thirty.
func retryDelay(headers map[string]any, attempt int, now time.Time) time.Duration {
	for name, value := range headers {
		if !strings.EqualFold(name, "Retry-After") {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if list, ok := value.([]any); ok && len(list) > 0 {
			text = strings.TrimSpace(fmt.Sprint(list[0]))
		}
		if seconds, err := strconv.Atoi(text); err == nil && seconds >= 0 {
			return time.Duration(seconds) * time.Second
		}
		if when, err := http.ParseTime(text); err == nil {
			return max(0, when.Sub(now))
		}
	}
	return min(time.Duration(math.Pow(2, float64(attempt)))*time.Second, batchMaxBackoff)
}

func (c *CallService) batchReads(ctx context.Context, item *session.Session, args map[string]any) (detail CallDetail) {
	plan, err := c.planBatch(item, args)
	if err != nil {
		detail.Err = err
		return detail
	}
	now, sleep := c.batchClock()
	started := now()
	deadline := started.Add(plan.deadline)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := map[string]readTarget{}
	if plan.resume != nil {
		for _, target := range plan.resume.Targets {
			// a body that was not kept is read again (item 368)
			if target.State == "complete" && !strings.HasPrefix(target.Body, "not kept") {
				done[target.ID] = target
			}
		}
	}
	targets := make([]readTarget, len(plan.ids))
	work := make(chan int)
	var group sync.WaitGroup
	var retries sync.Map
	for range plan.workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range work {
				targets[index] = c.readTarget(ctx, item, plan, plan.ids[index], now, sleep, deadline, &retries)
			}
		}()
	}
	for index, id := range plan.ids {
		if previous, ok := done[id]; ok {
			previous.Reason = "read before, kept from " + plan.resume.Receipt
			targets[index] = previous
			continue
		}
		// a slot handed to a worker is the worker's alone (item 368)
		if ctx.Err() != nil {
			targets[index] = readTarget{ID: id, State: "unattempted", Reason: "cancelled before it was read"}
			continue
		}
		select {
		case work <- index:
		case <-ctx.Done():
			targets[index] = readTarget{ID: id, State: "unattempted", Reason: "cancelled before it was read"}
		}
	}
	close(work)
	group.Wait()

	c.batches.mu.Lock()
	c.batches.serial++
	receipt := coverageReceipt{Receipt: fmt.Sprintf("receipt-%d", c.batches.serial)}
	c.batches.mu.Unlock()
	receipt.Service, receipt.ListSource, receipt.ListComplete = plan.service, plan.listSource, plan.listComplete
	receipt.request = plan.request()
	receipt.Supplied, receipt.Expected, receipt.Duplicates = plan.supplied, len(plan.ids), plan.duplicates
	receipt.ElapsedMS = now().Sub(started).Milliseconds()
	receipt.Results = map[string]any{}
	// One size limit for the receipt (item 368): the bodies read now are kept first, in
	// order; a body that does not fit is not kept, is named, and a resume reads it again.
	// Bodies carried from the resumed receipt are kept only if all of them fit; otherwise
	// they stay in that receipt, which this one names, so the two count every row once.
	bytes := 0
	keep := func(id string, body any) bool {
		encoded, _ := json.Marshal(body)
		if bytes+len(encoded) > batchMaxBodyBytes {
			return false
		}
		bytes += len(encoded)
		receipt.Results[id] = body
		return true
	}
	for index := range targets {
		target := &targets[index]
		if target.State == "" {
			target.ID, target.State, target.Reason = plan.ids[index], "unattempted", "cancelled before it was read"
		}
		if _, carried := done[target.ID]; carried || len(target.bodies) == 0 {
			continue
		}
		var body any = target.bodies[0]
		if len(target.bodies) > 1 {
			body = target.bodies
		}
		if !keep(target.ID, body) {
			target.Body = fmt.Sprintf("not kept: past this batch's %d-byte limit; resume reads it again", batchMaxBodyBytes)
		}
	}
	if plan.resume != nil {
		carried := 0
		for id := range done {
			if body, ok := plan.resume.Results[id]; ok {
				encoded, _ := json.Marshal(body)
				carried += len(encoded)
			}
		}
		whole := bytes+carried <= batchMaxBodyBytes
		for index := range targets {
			target := &targets[index]
			if _, ok := done[target.ID]; !ok {
				continue
			}
			body, ok := plan.resume.Results[target.ID]
			switch {
			case !ok:
				// empty, or already kept in an earlier receipt: its note travels with it
			case whole:
				keep(target.ID, body)
			default:
				target.Body = "kept in " + plan.resume.Receipt + "; count that receipt for it"
			}
		}
	}
	for index := range targets {
		target := &targets[index]
		receipt.Retries += target.Retries
		switch {
		case target.State == "complete" && strings.HasPrefix(target.Body, "not kept"):
			receipt.Omitted++
		case target.State == "complete" && strings.HasPrefix(target.Body, "kept in "):
			receipt.Elsewhere++
		case target.State == "complete":
			receipt.Complete++
		case target.State == "partial":
			receipt.Partial++
			if strings.HasPrefix(target.Body, "not kept") {
				receipt.Omitted++
			}
		case target.State == "failed":
			receipt.Failed++
		default:
			receipt.Unattempted++
		}
		if target.State == "partial" || target.State == "unattempted" || strings.HasPrefix(target.Body, "not kept") {
			receipt.Remainder = append(receipt.Remainder, target.ID)
		}
	}
	receipt.Targets = targets
	if len(receipt.Remainder) > 0 {
		receipt.Resume = receipt.Receipt
	}
	receipt.Coverage = coverageLine(receipt)
	// as a retained source, its coverage travels with it into charts (item 349)
	receipt.Status, receipt.Cursor.More = http.StatusOK, receipt.Complete != receipt.Expected || !receipt.ListComplete
	c.keepReceipt(receipt)
	encoded, err := json.Marshal(receipt)
	if err != nil {
		detail.Err = err
		return detail
	}
	detail.Content = string(encoded)
	detail.Untrusted = true
	state := "complete"
	if receipt.Complete != receipt.Expected || !receipt.ListComplete {
		state = "partial"
	}
	// status 200 lets the run keep the receipt as a result_id for aggregate and charts
	detail.Metadata = map[string]any{"service": plan.service, "method": "GET", "path": plan.path, "status": http.StatusOK, "coverage": map[string]any{
		"state": state, "expected": receipt.Expected, "complete": receipt.Complete, "partial": receipt.Partial, "failed": receipt.Failed,
		"unattempted": receipt.Unattempted, "not_kept": receipt.Omitted, "kept_elsewhere": receipt.Elsewhere, "duplicates": receipt.Duplicates, "list_complete": receipt.ListComplete, "receipt": receipt.Receipt, "retries": receipt.Retries,
	}}
	return detail
}

// coverageLine is the first thing the model reads: never "complete" unless
// every distinct target was fully read and the list itself was whole.
func coverageLine(r coverageReceipt) string {
	if r.Complete == r.Expected && r.ListComplete {
		return fmt.Sprintf("complete: all %d distinct targets read", r.Expected)
	}
	parts := []string{fmt.Sprintf("PARTIAL: %d of %d distinct targets fully read", r.Complete, r.Expected)}
	for _, count := range []struct {
		n    int
		word string
	}{{r.Partial, "partly read"}, {r.Failed, "failed"}, {r.Unattempted, "not read"},
		{r.Omitted, fmt.Sprintf("read but not kept (past this batch's %d-byte limit)", batchMaxBodyBytes)}} {
		if count.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count.n, count.word))
		}
	}
	if r.Elsewhere > 0 {
		// item 368: a resume that could not carry every body names where the rest are
		elsewhere := []string{}
		for _, target := range r.Targets {
			if name, ok := strings.CutPrefix(target.Body, "kept in "); ok {
				name, _, _ = strings.Cut(name, ";")
				if !slices.Contains(elsewhere, name) {
					elsewhere = append(elsewhere, name)
				}
			}
		}
		parts = append(parts, fmt.Sprintf("%d read whole with their bodies in %s; count that receipt for them", r.Elsewhere, strings.Join(elsewhere, ", ")))
	}
	if !r.ListComplete {
		parts = append(parts, "the list of targets was itself incomplete, so this covers only the supplied list, not the whole collection")
	}
	if r.Resume != "" {
		parts = append(parts, "resume with reads.resume "+r.Resume)
	}
	return strings.Join(parts, "; ")
}

func (c *CallService) readTarget(ctx context.Context, item *session.Session, plan batchPlan, id string, now func() time.Time, sleep func(context.Context, time.Duration) error, deadline time.Time, retries *sync.Map) readTarget {
	target := readTarget{ID: id}
	path := strings.ReplaceAll(plan.path, "{id}", url.PathEscape(id))
	page, cursor := plan.pageStart, ""
	for pages := 0; ; pages++ {
		if plan.pageParam != "" && pages >= plan.maxPages {
			target.State, target.Reason, target.NextPage = "partial", "more pages remain", page
			return target
		}
		query := map[string]any{}
		for key, value := range plan.query {
			if text, ok := value.(string); ok {
				value = strings.ReplaceAll(text, "{id}", id)
			}
			query[key] = value
		}
		switch {
		case plan.cursorField != "" && cursor != "":
			query[plan.pageParam] = cursor
		case plan.cursorField != "":
		case plan.pageParam != "":
			query[plan.pageParam] = float64(page)
		}
		request := map[string]any{"service": plan.service, "method": "GET", "path": path}
		if len(query) > 0 {
			request["query"] = query
		}
		var status int
		var body any
		var more bool
		for attempt := 0; ; attempt++ {
			if ctx.Err() != nil {
				return stopped(target, "cancelled before it finished")
			}
			if wait := c.pause(plan.service).Sub(now()); wait > 0 {
				if now().Add(wait).After(deadline) {
					return stopped(target, "rate limited past the deadline")
				}
				if err := sleep(ctx, wait); err != nil {
					return stopped(target, "cancelled while waiting out a rate limit")
				}
			}
			if now().After(deadline) {
				return stopped(target, "the deadline passed")
			}
			detail := c.CallDetailed(ctx, item, request)
			if detail.Err != nil {
				if ctx.Err() != nil {
					return stopped(target, "cancelled before it finished")
				}
				target.State, target.Reason = "failed", detail.Err.Error()
				return target
			}
			var response struct {
				Status  int            `json:"status"`
				Headers map[string]any `json:"headers"`
				Body    any            `json:"body"`
				Cursor  struct {
					More bool `json:"more"`
				} `json:"cursor"`
			}
			// item 368: numbers stay as the service sent them, ids and cursors above 2^53 included
			decoder := json.NewDecoder(strings.NewReader(detail.Content))
			decoder.UseNumber()
			if err := decoder.Decode(&response); err != nil {
				target.State, target.Reason = "failed", "the response could not be read"
				return target
			}
			status, body, more = response.Status, response.Body, response.Cursor.More
			if status != http.StatusTooManyRequests {
				break
			}
			target.Retries++
			if attempt+1 >= batchMaxAttempts {
				target.Status = status
				return stopped(target, "rate limited; retries used up")
			}
			c.setPause(plan.service, now().Add(retryDelay(response.Headers, attempt, now())))
		}
		target.Status = status
		if status >= 400 {
			// a denial or a missing target is permanent, never retried as a rate limit
			target.State, target.Reason = "failed", fmt.Sprintf("HTTP %d", status)
			return target
		}
		if more {
			target.State, target.Reason = "partial", "the response was cut; it cannot prove a complete read"
			target.bodies = append(target.bodies, body)
			return target
		}
		if text, ok := body.(string); ok && plan.pageParam != "" && !json.Valid([]byte(text)) {
			target.State, target.Reason = "partial", "a page could not be read as data"
			return target
		}
		target.Pages++
		empty := emptyBody(body)
		if empty {
			target.EmptyPages++
		}
		target.Empty = target.EmptyPages == target.Pages
		if !empty || len(target.bodies) == 0 {
			target.bodies = append(target.bodies, body)
		}
		if plan.cursorField != "" {
			next := ""
			values := walkField(body, strings.Split(plan.cursorField, "."))
			if len(values) > 1 {
				target.State, target.Reason = "partial", "page returned multiple cursors"
				return target
			}
			if len(values) == 1 {
				next = idText(values[0])
			}
			if next == "" {
				target.State = "complete"
				return target
			}
			if empty && next == cursor {
				target.State, target.Reason = "partial", "empty page repeated its cursor"
				return target
			}
			cursor = next
			continue
		}
		if plan.pageParam == "" || empty {
			target.State = "complete"
			return target
		}
		page++
	}
}

func stopped(target readTarget, reason string) readTarget {
	if target.Pages > 0 {
		target.State = "partial"
	} else {
		target.State = "unattempted"
	}
	target.Reason = reason
	return target
}

// emptyBody: an empty list, an empty object, or an object whose lists are
// all empty — a valid answer that holds no records.
func emptyBody(body any) bool {
	switch typed := body.(type) {
	case nil:
		return true
	case []any:
		return len(typed) == 0
	case string:
		return strings.TrimSpace(typed) == ""
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		lists := 0
		for _, key := range keys {
			if list, ok := typed[key].([]any); ok {
				lists++
				if len(list) > 0 {
					return false
				}
			}
		}
		return lists > 0 || len(typed) == 0
	}
	return false
}

// sourceCursor marks a receipt or a count as partial wherever it is read again.
type sourceCursor struct {
	More bool `json:"more"`
}
