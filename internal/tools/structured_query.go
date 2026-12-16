package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"harness/internal/session"
)

const structuredPreviewBytes = 4096

type structuredQuery struct {
	Mode     string              `json:"mode"`
	ResultID string              `json:"result_id"`
	Rows     string              `json:"rows,omitempty"`
	Select   []string            `json:"select,omitempty"`
	Filter   []structuredFilter  `json:"filter,omitempty"`
	GroupBy  []string            `json:"group_by,omitempty"`
	Day      string              `json:"day,omitempty"`
	Timezone string              `json:"timezone,omitempty"`
	Sort     []structuredSort    `json:"sort,omitempty"`
	Measures []structuredMeasure `json:"measures,omitempty"`
	Offset   int                 `json:"offset,omitempty"`
	Limit    int                 `json:"limit,omitempty"`
}

type structuredFilter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

type structuredSort struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

type structuredCoverage struct {
	SourceComplete bool `json:"source_complete"`
	SourceRows     int  `json:"source_rows"`
	Included       int  `json:"included"`
	Excluded       int  `json:"excluded"`
	MissingFilter  int  `json:"missing_filter"`
	MissingDay     int  `json:"missing_day"`
	Expected       int  `json:"expected_targets,omitempty"`
	Complete       int  `json:"complete_targets,omitempty"`
	Partial        int  `json:"partial_targets,omitempty"`
	Failed         int  `json:"failed_targets,omitempty"`
	Unattempted    int  `json:"unattempted_targets,omitempty"`
	BodiesOmitted  int  `json:"bodies_omitted,omitempty"`
}

type structuredCursor struct {
	Offset int  `json:"offset"`
	Next   int  `json:"next_offset,omitempty"`
	More   bool `json:"more"`
}

type structuredColumn struct {
	Field string   `json:"field"`
	Types []string `json:"types"`
}

type structuredResult struct {
	Status   int                `json:"status"`
	Source   string             `json:"source_id"`
	Kind     string             `json:"kind"`
	Paths    []string           `json:"paths,omitempty"`
	Rows     string             `json:"rows_path,omitempty"`
	Count    int                `json:"row_count"`
	Schema   []structuredColumn `json:"schema,omitempty"`
	Coverage structuredCoverage `json:"coverage"`
	Cursor   sourceCursor       `json:"cursor"`
	Plan     *structuredQuery   `json:"calculation,omitempty"`
	Body     []map[string]any   `json:"body"`
}

func (c *CallService) structuredQuery(ctx context.Context, item *session.Session, spec map[string]any) (detail CallDetail) {
	detail.Untrusted = true
	fail := func(err error) CallDetail {
		detail.Err = err
		return detail
	}
	query, err := decodeStructuredQuery(spec)
	if err != nil {
		return fail(declareCause(err, FailureInvalidArgs))
	}
	raw, available := c.retained(item, query.ResultID)
	if !available {
		return fail(failuref(FailureInvalidArgs, "result %q is unavailable in this chat; use its retained result ID or read the source again", query.ResultID))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	source, err := decodeStructuredSource(raw)
	if err != nil {
		return fail(failuref(FailureInvalidArgs, "result %q is not a structured JSON result", query.ResultID))
	}
	paths := structuredPaths(source)
	result := structuredResult{Status: http.StatusOK, Source: query.ResultID, Kind: "source_backed", Paths: paths}
	result.Coverage = structuredSourceCoverage(source)
	query.Rows, err = resolveStructuredRows(query.Rows, paths)
	if err != nil {
		return fail(declareCause(err, FailureInvalidArgs))
	}
	if query.Rows != "" {
		values := walkRows(source, strings.Split(query.Rows, "."))
		if len(values) > visualizationScanRows {
			return fail(failuref(FailureInvalidArgs, "rows path %q exceeds %d records; use a narrower retained result", query.Rows, visualizationScanRows))
		}
		if len(values) == 0 && !hasStructuredPath(paths, query.Rows) {
			return fail(failuref(FailureInvalidArgs, "rows path %q does not select records; available arrays: %v", query.Rows, paths))
		}
		for _, value := range values {
			row, ok := value.(map[string]any)
			if !ok {
				return fail(failuref(FailureInvalidArgs, "rows path %q includes non-object values; select an array of records", query.Rows))
			}
			result.Body = append(result.Body, row)
		}
		result.Rows = query.Rows
	}
	result.Coverage.SourceRows = len(result.Body)
	result.Coverage.Included = len(result.Body)
	result.Cursor.More = !result.Coverage.SourceComplete
	if query.Mode == "compute" {
		if query.Rows == "" {
			return fail(failuref(FailureInvalidArgs, "choose rows before computing; available arrays: %v", paths))
		}
		result.Plan = &query
		result.Body, err = query.compute(ctx, result.Body, &result.Coverage)
		if err != nil {
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			return fail(declareCause(err, FailureInvalidArgs))
		}
		result.Rows = "body[]"
		result.Paths = []string{result.Rows}
	}
	result.Count = len(result.Body)
	result.Schema = structuredSchema(result.Body)
	if query.Mode == "inspect" {
		detail.Content, detail.Err = result.preview(query.Offset, query.Limit, "", "")
		return detail
	}
	if result.Body == nil {
		result.Body = []map[string]any{}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return fail(err)
	}
	if len(encoded) > VisualizationSourceBytes {
		return fail(failuref(FailureInvalidArgs, "derived result exceeds the retained byte limit; select fewer rows or fields"))
	}
	detail.Content = string(encoded)
	detail.Metadata = map[string]any{StructuredCompactMetadata: true}
	return detail
}

func decodeStructuredSource(raw string) (map[string]any, error) {
	if len(raw) > RetainedSourceLimit("call_service")+4096 {
		return nil, fmt.Errorf("source exceeds the retained byte limit")
	}
	var source map[string]any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&source) != nil || decoder.Decode(new(any)) != io.EOF || source == nil {
		return nil, fmt.Errorf("source is not structured JSON")
	}
	return source, nil
}

func structuredSourceCoverage(source map[string]any) structuredCoverage {
	count := func(field string) int {
		value, _ := source[field].(json.Number)
		n, _ := strconv.Atoi(value.String())
		return max(0, n)
	}
	return structuredCoverage{
		SourceComplete: retainedSourceComplete(source), Expected: count("expected"),
		Complete: count("complete"), Partial: count("partial"), Failed: count("failed"),
		Unattempted: count("unattempted"), BodiesOmitted: count("bodies_omitted") + count("bodies_elsewhere"),
	}
}

func decodeStructuredQuery(spec map[string]any) (structuredQuery, error) {
	raw, err := json.Marshal(spec)
	var query structuredQuery
	if err != nil || len(raw) > 12<<10 {
		return query, fmt.Errorf("structured query exceeds its argument limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&query); err != nil {
		return query, fmt.Errorf("invalid structured query: %w", err)
	}
	if query.ResultID == "" || len(query.ResultID) > 160 || (query.Mode != "inspect" && query.Mode != "compute") {
		return query, fmt.Errorf("aggregate needs a retained result_id and mode inspect or compute")
	}
	if len(query.Select) > 8 || len(query.Filter) > 8 || len(query.Measures) > 8 || len(query.GroupBy) > 4 || len(query.Sort) > 4 {
		return query, fmt.Errorf("use at most 8 selections, filters or measures, and 4 group or sort keys")
	}
	if query.Offset < 0 || query.Limit < 0 || query.Limit > 25 {
		return query, fmt.Errorf("inspect needs a one-based offset and a limit of at most 25 rows")
	}
	if query.Mode == "inspect" && (len(query.Select)+len(query.Filter)+len(query.Measures)+len(query.GroupBy)+len(query.Sort) > 0 || query.Day != "" || query.Timezone != "") {
		return query, fmt.Errorf("inspect accepts rows, offset and limit; use compute for expressions")
	}
	if query.Mode == "compute" && (query.Offset != 0 || query.Limit != 0) {
		return query, fmt.Errorf("compute covers every included row; use inspect to page through the derived result")
	}
	return query, nil
}

func resolveStructuredRows(path string, paths []string) (string, error) {
	if len(path) > 160 {
		return "", fmt.Errorf("rows path exceeds 160 bytes")
	}
	if path != "" || len(paths) != 1 {
		return path, nil
	}
	return paths[0], nil
}

func hasStructuredPath(paths []string, target string) bool {
	for _, path := range paths {
		if path == target {
			return true
		}
	}
	return false
}

func structuredPaths(source map[string]any) []string {
	var paths []string
	var visit func(any, string, int)
	visit = func(value any, path string, depth int) {
		if depth == 6 || len(paths) >= 8 || len(path) > 140 {
			return
		}
		switch value := value.(type) {
		case []any:
			path += "[]"
			firstIsRecord := len(value) == 0
			if len(value) != 0 {
				_, firstIsRecord = value[0].(map[string]any)
			}
			if firstIsRecord && !hasStructuredPath(paths, path) {
				paths = append(paths, path)
			}
			for _, row := range value[:min(4, len(value))] {
				visit(row, path, depth+1)
			}
		case map[string]any:
			keys := structuredKeys(value)
			for _, key := range keys[:min(16, len(keys))] {
				visit(value[key], path+"."+key, depth+1)
			}
		}
	}
	if body, found := source["body"]; found {
		visit(body, "body", 0)
	}
	if batches, ok := source["results"].(map[string]any); ok {
		keys := structuredKeys(batches)
		for _, key := range keys[:min(4, len(keys))] {
			switch pages := batches[key].(type) {
			case []any:
				// A paginated target holds an array of page bodies. The wildcard
				// follows those pages using the existing aggregate path rules.
				for _, page := range pages[:min(4, len(pages))] {
					visit(page, "results.*", 0)
				}
			default:
				visit(pages, "results.*", 0)
			}
		}
	}
	return paths
}

func structuredKeys[V any](object map[string]V) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func structuredSchema(rows []map[string]any) []structuredColumn {
	fields := map[string]map[string]bool{}
	for _, row := range rows {
		for _, key := range structuredKeys(row) {
			if len(key) > 80 || (len(fields) == 12 && fields[key] == nil) {
				continue
			}
			if fields[key] == nil {
				fields[key] = map[string]bool{}
			}
			fields[key][structuredType(row[key])] = true
		}
	}
	var schema []structuredColumn
	for _, field := range structuredKeys(fields) {
		schema = append(schema, structuredColumn{field, structuredKeys(fields[field])})
	}
	return schema
}

func structuredType(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number, int:
		return "number"
	case []any:
		return "array"
	default:
		return "object"
	}
}

// StructuredCompactMetadata asks the runner to keep the complete result in
// the chat's existing retained store before delivering a bounded preview.
const StructuredCompactMetadata = "_structured_compact"

func StructuredResultPreview(raw, id, recordID string) (string, error) {
	var result structuredResult
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return "", err
	}
	return result.preview(1, 3, id, recordID)
}

func StructuredSourcePreview(raw, id string, includeSmallFetch bool) (string, error) {
	source, err := decodeStructuredSource(raw)
	if err != nil {
		return "", err
	}
	paths := structuredPaths(source)
	result := structuredResult{Source: id, Kind: "source_backed", Paths: paths}
	result.Coverage = structuredSourceCoverage(source)
	switch {
	case hasStructuredPath(paths, "body[]"):
		result.Rows = "body[]"
	case len(paths) == 1:
		result.Rows = paths[0]
	case len(paths) == 2 && hasStructuredPath(paths, "body.data[]") && hasStructuredPath(paths, "body.links[]"):
		if page, ok := source["body"].(map[string]any); ok && paginatedRecords(page) != nil {
			result.Rows = "body.data[]"
		}
	}
	if result.Rows != "" {
		for _, value := range walkRows(source, strings.Split(result.Rows, ".")) {
			row, ok := value.(map[string]any)
			if !ok {
				// Keep the original JSON available. A mixed array cannot supply
				// a record count or schema without skipping its other values.
				result.Rows, result.Body = "", nil
				break
			}
			result.Body = append(result.Body, row)
		}
		result.Count = len(result.Body)
		result.Coverage.SourceRows = result.Count
		result.Coverage.Included = result.Count
		result.Schema = structuredSchema(result.Body)
	}
	limit := 0
	if includeSmallFetch && result.Count <= 5 {
		limit = result.Count
	}
	return result.preview(1, limit, id, "")
}

// A Laravel page's links are pagination controls, separate from data records.
func paginatedRecords(page map[string]any) []any {
	rows, _ := page["data"].([]any)
	if _, ok := page["links"].([]any); ok && page["current_page"] != nil && page["last_page"] != nil {
		return rows
	}
	return nil
}

func (result structuredResult) preview(offset, limit int, id, recordID string) (string, error) {
	offset = max(1, offset)
	if offset > len(result.Body)+1 {
		return "", failuref(FailureInvalidArgs, "offset is past the last row; choose a row between 1 and %d", len(result.Body)+1)
	}
	start := offset - 1
	end := start + min(limit, len(result.Body)-start)
	for {
		cursor := structuredCursor{Offset: offset, More: end < len(result.Body)}
		if cursor.More {
			cursor.Next = end + 1
		}
		head := map[string]any{
			"source_id": result.Source, "kind": result.Kind, "paths": result.Paths,
			"rows_path": result.Rows, "row_count": result.Count, "schema": result.Schema,
			"coverage": result.Coverage, "cursor": cursor, "rows": result.Body[start:end],
		}
		if result.Rows == "" {
			head["row_count"] = nil
			if len(result.Paths) > 1 {
				head["note"] = "Choose a path from paths using call_service aggregate.rows with this result_id."
			}
		}
		if id != "" {
			head["result_id"] = id
		}
		if recordID != "" {
			head["record_id"] = recordID
		}
		encoded, err := json.Marshal(head)
		if err != nil {
			return "", err
		}
		if len(encoded) <= structuredPreviewBytes {
			if result.Plan != nil {
				head["calculation"] = result.Plan
				if expanded, err := json.Marshal(head); err == nil && len(expanded) <= structuredPreviewBytes {
					encoded = expanded
				} else {
					delete(head, "calculation")
				}
			}
			if limit > 0 && end == start && cursor.More {
				head["row_elided"] = true
				cursor.Next++
				cursor.More = cursor.Next <= len(result.Body)
				if !cursor.More {
					cursor.Next = 0
				}
				head["cursor"] = cursor
				encoded, err = json.Marshal(head)
				if len(encoded) > structuredPreviewBytes {
					delete(head, "calculation")
					encoded, err = json.Marshal(head)
				}
			}
			return string(encoded), err
		}
		if end == start {
			return "", failuref(FailureInvalidArgs, "source schema exceeds the preview limit; choose a smaller set of fields")
		}
		end--
	}
}

func (q structuredQuery) dayZone() (*time.Location, error) {
	if q.Day == "" {
		if q.Timezone != "" {
			return nil, fmt.Errorf("timezone requires a day field")
		}
		return time.UTC, nil
	}
	if q.Timezone == "" {
		return nil, fmt.Errorf("day grouping requires an explicit IANA timezone such as UTC")
	}
	return loadVisualizationZone(q.Timezone)
}

func structuredDecimal(value any) (text string, ok bool) {
	number, ok := value.(json.Number)
	if !ok || len(number) > 80 {
		return "", false
	}
	text = string(number)
	if _, exponent, found := strings.Cut(strings.ToLower(text), "e"); found {
		power, err := strconv.Atoi(exponent)
		if err != nil || power < -64 || power > 64 {
			return "", false
		}
	}
	return text, true
}
