package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"harness/internal/session"
)

// Item 348 check 5: totals and group counts come from the retained rows by a
// deterministic count, so prose, tables and charts quote the same figures.
// It reads only this chat's retained results; nothing is sent anywhere.

type aggregateGroup struct {
	Key   map[string]string `json:"key"`
	Count int               `json:"count"`
}

type aggregateResult struct {
	Summary        string           `json:"summary"`
	Status         int              `json:"status"`
	Cursor         sourceCursor     `json:"cursor"`
	SourceComplete bool             `json:"source_complete"`
	Total          int              `json:"total"`
	Groups         []aggregateGroup `json:"groups,omitempty"`
	OpenAtQuery    *int             `json:"open_at_query,omitempty"`
	OpenedInWindow *int             `json:"opened_in_window,omitempty"`
	Repeated       []aggregateGroup `json:"repeated,omitempty"`
	RepeatedNote   string           `json:"repeated_note,omitempty"`
	Names          map[string]any   `json:"names,omitempty"`
}

const repeatedNote = "rows sharing these values are listed as a fact; shared values or simultaneous times alone do not show a duplicate condition, an outage or a failed recovery"

func (c *CallService) aggregate(item *session.Session, args map[string]any) (detail CallDetail) {
	spec, ok := args["aggregate"].(map[string]any)
	if !ok {
		detail.Err = errors.New(`aggregate must be an object such as {"result_id":"…","rows":"body.items[]","group_by":["severity"]}`)
		return detail
	}
	resultID, _ := spec["result_id"].(string)
	rowsPath, _ := spec["rows"].(string)
	rows, complete, err := c.retainedRows(item, resultID, rowsPath)
	if err != nil {
		detail.Err = err
		return detail
	}
	out := aggregateResult{SourceComplete: complete, Total: len(rows)}
	groupBy := stringList(spec["group_by"])
	out.Groups = countBy(rows, groupBy)
	if repeated := stringList(spec["repeated"]); len(repeated) > 0 {
		for _, group := range countBy(rows, repeated) {
			if group.Count > 1 {
				out.Repeated = append(out.Repeated, group)
			}
		}
		if len(out.Repeated) > 0 {
			out.RepeatedNote = repeatedNote
		}
	}
	if window, ok := spec["window"].(map[string]any); ok {
		field, _ := window["field"].(string)
		from, errFrom := time.Parse(time.RFC3339, fmt.Sprint(window["from"]))
		to, errTo := time.Parse(time.RFC3339, fmt.Sprint(window["to"]))
		if field == "" || errFrom != nil || errTo != nil {
			detail.Err = errors.New("window needs field, and from and to as RFC 3339 times")
			return detail
		}
		open, opened := len(rows), 0
		for _, row := range rows {
			if when, err := time.Parse(time.RFC3339, fieldText(row, field)); err == nil && !when.Before(from) && when.Before(to) {
				opened++
			}
		}
		out.OpenAtQuery, out.OpenedInWindow = &open, &opened
	}
	if names, ok := spec["names"].(map[string]any); ok {
		out.Names, err = c.resolveNames(item, rows, names)
		if err != nil {
			detail.Err = err
			return detail
		}
	}
	out.Summary = aggregateSummary(out, groupBy)
	out.Status, out.Cursor.More = 200, !complete
	encoded, err := json.Marshal(out)
	if err != nil {
		detail.Err = err
		return detail
	}
	detail.Content = string(encoded)
	detail.Metadata = map[string]any{"status": 200, "aggregate": map[string]any{"total": out.Total, "groups": len(out.Groups), "source_complete": complete}}
	return detail
}

func aggregateSummary(out aggregateResult, groupBy []string) string {
	parts := []string{fmt.Sprintf("%d rows", out.Total)}
	for _, group := range out.Groups {
		values := make([]string, 0, len(groupBy))
		for _, field := range groupBy {
			values = append(values, group.Key[field])
		}
		parts = append(parts, fmt.Sprintf("%s %d", strings.Join(values, " / "), group.Count))
	}
	if out.OpenedInWindow != nil {
		parts = append(parts, fmt.Sprintf("%d open at query, %d opened in the window", *out.OpenAtQuery, *out.OpenedInWindow))
	}
	line := strings.Join(parts, "; ")
	if !out.SourceComplete {
		line = "PARTIAL SOURCE: these counts cover only the rows that were read; " + line
	}
	return line
}

// retainedRows takes the rows of a retained result (a service result, or a
// batch receipt whose results are keyed by id, with * for every key). A cut
// result, or a receipt that is not complete, is not a complete source.
func (c *CallService) retainedRows(item *session.Session, resultID, path string) ([]map[string]any, bool, error) {
	if resultID == "" || path == "" {
		return nil, false, errors.New("aggregate needs result_id and rows")
	}
	content, ok := c.retained(item, resultID)
	if !ok {
		return nil, false, fmt.Errorf("result %s is not a retained result of this chat", resultID)
	}
	var decoded any
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, false, fmt.Errorf("result %s is not JSON", resultID)
	}
	rows := []map[string]any{}
	for _, value := range walkRows(decoded, strings.Split(path, ".")) {
		if row, ok := value.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	object, _ := decoded.(map[string]any)
	return rows, retainedSourceComplete(object), nil
}

func retainedSourceComplete(object map[string]any) bool {
	if cursor, ok := object["cursor"].(map[string]any); ok {
		if cursor["more"] == true || cursor["offset"] != nil && cursor["offset"] != json.Number("1") {
			return false
		}
	}
	if coverage, ok := object["coverage"].(string); ok && !strings.HasPrefix(coverage, "complete") {
		return false
	}
	// A receipt that omitted bodies does not provide complete data even if
	// every remote target was read.
	for _, field := range []string{"bodies_omitted", "bodies_elsewhere"} {
		if number, ok := object[field].(json.Number); ok && number.String() != "0" {
			return false
		}
	}
	return true
}

// walkRows is walkField with * over an object's values in key order.
func walkRows(value any, parts []string) []any {
	if len(parts) == 0 {
		return []any{value}
	}
	if parts[0] == "*" {
		object, _ := value.(map[string]any)
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := []any{}
		for _, key := range keys {
			// a target read in several pages holds a list of page bodies (item 35u)
			if pages, ok := object[key].([]any); ok && len(parts) > 1 && !strings.HasPrefix(parts[1], "[]") {
				for _, page := range pages {
					out = append(out, walkRows(page, parts[1:])...)
				}
				continue
			}
			out = append(out, walkRows(object[key], parts[1:])...)
		}
		return out
	}
	part, each := strings.TrimSuffix(parts[0], "[]"), strings.HasSuffix(parts[0], "[]")
	next := value
	if part != "" {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		next = object[part]
	}
	if !each {
		return walkRows(next, parts[1:])
	}
	list, _ := next.([]any)
	out := []any{}
	for _, element := range list {
		out = append(out, walkRows(element, parts[1:])...)
	}
	return out
}

func stringList(value any) []string {
	list, _ := value.([]any)
	out := []string{}
	for _, item := range list {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			out = append(out, strings.TrimSpace(text))
		}
	}
	return out
}

func fieldText(row map[string]any, field string) string {
	values := walkRows(row, strings.Split(field, "."))
	if len(values) == 0 || values[0] == nil {
		return ""
	}
	return idText(values[0])
}

// countBy counts rows by the fields' values; largest first, then by value.
func countBy(rows []map[string]any, fields []string) []aggregateGroup {
	if len(fields) == 0 {
		return nil
	}
	counts, keys := map[string]int{}, map[string]map[string]string{}
	for _, row := range rows {
		values := make([]string, len(fields))
		key := map[string]string{}
		for index, field := range fields {
			values[index] = fieldText(row, field)
			key[field] = values[index]
		}
		joined := strings.Join(values, "\x00")
		counts[joined]++
		keys[joined] = key
	}
	groups := make([]aggregateGroup, 0, len(counts))
	order := make([]string, 0, len(counts))
	for joined := range counts {
		order = append(order, joined)
	}
	sort.Slice(order, func(i, j int) bool {
		if counts[order[i]] != counts[order[j]] {
			return counts[order[i]] > counts[order[j]]
		}
		return order[i] < order[j]
	})
	for _, joined := range order {
		groups = append(groups, aggregateGroup{Key: keys[joined], Count: counts[joined]})
	}
	return groups
}

// resolveNames gives each distinct id in the rows a name: the row's own name
// field first, then a lookup result (such as a batch read of those ids). Ids
// stay for drilldown; the ones no source named are listed as unresolved.
func (c *CallService) resolveNames(item *session.Session, rows []map[string]any, spec map[string]any) (map[string]any, error) {
	idField, _ := spec["id"].(string)
	nameField, _ := spec["name"].(string)
	if idField == "" {
		return nil, errors.New("names needs id, the field holding the id to name")
	}
	names := map[string]string{}
	lookupComplete := true
	if lookup, ok := spec["lookup"].(map[string]any); ok {
		resultID, _ := lookup["result_id"].(string)
		rowsPath, _ := lookup["rows"].(string)
		key, _ := lookup["id"].(string)
		value, _ := lookup["name"].(string)
		found, complete, err := c.retainedRows(item, resultID, rowsPath)
		if err != nil {
			return nil, err
		}
		lookupComplete = complete
		for _, row := range found {
			if id, name := fieldText(row, key), fieldText(row, value); id != "" && name != "" {
				names[id] = name
			}
		}
	}
	resolved, unresolved, seen := map[string]string{}, []string{}, map[string]bool{}
	for _, row := range rows {
		id := fieldText(row, idField)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if nameField != "" {
			if name := fieldText(row, nameField); name != "" {
				resolved[id] = name
				continue
			}
		}
		if name, ok := names[id]; ok {
			resolved[id] = name
			continue
		}
		unresolved = append(unresolved, id)
	}
	sort.Strings(unresolved)
	out := map[string]any{"resolved": resolved, "unresolved": unresolved, "lookup_complete": lookupComplete}
	if len(unresolved) > 0 {
		out["note"] = fmt.Sprintf("%d ids have no name from the rows or the lookup; show them by id", len(unresolved))
	}
	return out, nil
}

// A group is a flat row, {"severity":"Critical","count":18}, so a chart or a
// table reads its fields directly.
func (g aggregateGroup) MarshalJSON() ([]byte, error) {
	row := map[string]any{"count": g.Count}
	for field, value := range g.Key {
		row[field] = value
	}
	return json.Marshal(row)
}

func (g *aggregateGroup) UnmarshalJSON(raw []byte) error {
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	g.Key = map[string]string{}
	for field, value := range row {
		if field == "count" {
			number, _ := value.(float64)
			g.Count = int(number)
			continue
		}
		g.Key[field] = fmt.Sprint(value)
	}
	return nil
}
