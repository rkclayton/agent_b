package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/session"
)

const VisualizationSourceBytes = 256 << 10
const visualizationRows = 64

type Visualization struct {
	source func(*session.Session, string) (string, bool)
}

func NewVisualization(source func(*session.Session, string) (string, bool)) *Visualization {
	return &Visualization{source: source}
}

func (*Visualization) Name() string { return "visualization" }
func (*Visualization) Description() string {
	return "Answer in prose by default. Optionally select one useful visualization using authorized JSON result IDs from read_file, fetch_url or call_service in this chat, or illustrative sample_rows when asked for invented data. Use before_after when pairing two record snapshots by a stable key would make changes easier to understand. Use prose for a simple change. Grouped is for categories with contributing records. Use bar or table for already aggregated categories. Summarize covered inputs before choosing display rows. Honor text-only requests."
}

func (v *Visualization) Schema() map[string]any {
	field := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	index := map[string]any{"type": "integer", "minimum": 0}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"view"}, "properties": map[string]any{
		"result_id":          field("One authorized JSON result from this chat"),
		"result_ids":         map[string]any{"type": "array", "items": field("Authorized result ID, in source order"), "minItems": 1, "maxItems": 16},
		"sample_rows":        map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "minItems": 1, "maxItems": visualizationRows, "description": "Invented examples only. Displayed as Sample data."},
		"view":               map[string]any{"type": "string", "enum": []string{"table", "bar", "line", "timeline", "comparison", "grouped", "summary", "before_after"}},
		"title":              field("Optional descriptive title; omit redundant labels"),
		"column_labels":      map[string]any{"type": "object", "additionalProperties": field("Readable field label")},
		"item_noun":          field("Optional plural noun for grouped item counts"),
		"rows_path":          field("Dotted path to the row array in the body. Omit for an array body."),
		"fields":             map[string]any{"type": "array", "items": field("Field in each row"), "maxItems": 8},
		"label":              field("Category or date field for a chart, group field for grouped, period field for comparison."),
		"value":              field("Numeric measure field for a chart or comparison."),
		"value2":             field("Optional second numeric field for a paired bar, with the same units."),
		"event":              field("Event description field for a timeline; label is its timestamp field."),
		"aggregate":          map[string]any{"type": "string", "enum": []string{"sum", "count"}, "description": "Aggregate all covered records before limiting the view. Use label to group when applicable."},
		"skipped_inputs":     index,
		"unit":               field("Path to a source unit, in the row or body."),
		"population":         field("Path to a source population identifier, in the row or body."),
		"baseline_result_id": field("Optional second result from this chat. Defaults to the primary result."),
		"baseline_rows_path": field("Optional array path in the baseline body."),
		"key":                field("Stable unique string or numeric field path in both snapshots for before_after."),
		"before_label":       field("Label for the baseline snapshot in before_after. Defaults to Before."),
		"after_label":        field("Label for the primary snapshot in before_after. Defaults to After."),
		"detail_path":        field("Optional array of contributing rows from the primary body."),
		"detail_fields":      map[string]any{"type": "array", "items": field("Field in each contributing row"), "maxItems": 8},
		"baseline_row":       index, "current_row": index,
		"as_of":       field("Body path to the time the source says the data is current as of."),
		"reported":    field("Body path to the reported observation count."),
		"expected":    field("Body path to the expected observation count."),
		"source_link": field("Body path to a source-provided link."),
	}}
}

type visualizationCell struct {
	Text   string `json:"text"`
	Number bool   `json:"number,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

type visualizationData struct {
	DetailFields  []string               `json:"detail_fields,omitempty"`
	DetailRows    [][]*visualizationCell `json:"detail_rows,omitempty"`
	View          string                 `json:"view"`
	Fields        []string               `json:"fields"`
	Rows          [][]*visualizationCell `json:"rows"`
	Unit          string                 `json:"unit,omitempty"`
	Delta         string                 `json:"delta,omitempty"`
	Partial       bool                   `json:"partial,omitempty"`
	Loaded        int                    `json:"loaded"`
	AsOf          string                 `json:"as_of,omitempty"`
	Reported      *int                   `json:"reported,omitempty"`
	Expected      *int                   `json:"expected,omitempty"`
	SourceLink    string                 `json:"source_link,omitempty"`
	SourceLabels  []string               `json:"source_labels,omitempty"`
	Title         string                 `json:"title,omitempty"`
	Sample        bool                   `json:"sample,omitempty"`
	CoveredInputs int                    `json:"covered_inputs,omitempty"`
	Skipped       int                    `json:"skipped,omitempty"`
	Observed      int                    `json:"observed,omitempty"`
	Missing       int                    `json:"missing,omitempty"`
	ItemNoun      string                 `json:"item_noun,omitempty"`
	Total         string                 `json:"total,omitempty"`
	GroupCounts   map[string]int         `json:"group_counts,omitempty"`
}

type visualizationSource struct {
	Body        any    `json:"body"`
	Status      int    `json:"status"`
	SourceLink  string `json:"source_link"`
	SourceLabel string `json:"source_label"`
	Cursor      struct {
		Offset int  `json:"offset"`
		More   bool `json:"more"`
	} `json:"cursor"`
}

func (v *Visualization) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	result := v.CallDetailed(ctx, s, args)
	return result.Content, result.Err
}

func (v *Visualization) CallDetailed(_ context.Context, s *session.Session, args map[string]any) CallDetail {
	view, err := v.build(s, args)
	if err != nil {
		return CallDetail{Err: err}
	}
	if view.View == "summary" {
		return CallDetail{Content: view.summary()}
	}
	if view.View == "before_after" {
		if view.Loaded == 0 {
			if view.Partial {
				return CallDetail{Content: "No changes are available to display. Snapshot coverage is partial."}
			}
			return CallDetail{Content: "No changes to the selected fields."}
		}
		content := fmt.Sprintf("Visualization selected. Changed fields across covered records: %d. Explore breakdown lists %d.", view.Observed, view.Loaded)
		if view.Partial {
			content += " Coverage is partial."
		}
		return CallDetail{Content: content, Metadata: map[string]any{"visualization": view}}
	}
	if view.Total != "" {
		return CallDetail{Content: "Visualization selected. " + view.summary(), Metadata: map[string]any{"visualization": view}}
	}
	return CallDetail{Content: "Visualization selected. Answer in prose.", Metadata: map[string]any{"visualization": view}}
}

func visualizationArg(args map[string]any, key string) string {
	value, _ := args[key].(string)
	if len(value) > 160 {
		return ""
	}
	return strings.TrimSpace(value)
}

func (v *Visualization) read(s *session.Session, id string) (visualizationSource, error) {
	var source visualizationSource
	if v.source == nil || s == nil || id == "" {
		return source, fmt.Errorf("visualization source is unavailable in this chat")
	}
	content, ok := v.source(s, id)
	if !ok || len(content) > VisualizationSourceBytes+4096 {
		return source, fmt.Errorf("visualization source is unavailable in this chat")
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&source); err != nil || source.Status < 200 || source.Status >= 300 {
		return source, fmt.Errorf("visualization requires successful structured JSON")
	}
	return source, nil
}

func (v *Visualization) build(s *session.Session, args map[string]any) (*visualizationData, error) {
	arg := func(key string) string { return visualizationArg(args, key) }
	id, kind := arg("result_id"), arg("view")
	if kind == "before_after" {
		return v.beforeAfter(s, args)
	}
	source, rows, data, err := v.inputs(s, args)
	if err != nil {
		return nil, err
	}
	path := arg("rows_path")
	label, measure, unit := arg("label"), arg("value"), arg("unit")
	data.Title, data.ItemNoun = arg("title"), arg("item_noun")
	data.Unit = visualizationDimension(source.Body, nil, unit)
	data.AsOf = visualizationText(visualizationField(source.Body, arg("as_of")))
	data.Expected = visualizationCount(visualizationField(source.Body, arg("expected")))
	data.Reported = visualizationCount(visualizationField(source.Body, arg("reported")))
	data.SourceLink = visualizationLink(visualizationField(source.Body, arg("source_link")))
	if data.SourceLink == "" {
		data.SourceLink = source.SourceLink
	}
	if data.Expected != nil && data.Reported != nil && *data.Reported < *data.Expected {
		data.Partial = true
	}
	if kind == "comparison" {
		if len(visualizationIDs(args["result_ids"])) > 0 || data.Sample {
			return nil, fmt.Errorf("comparison needs two observations from explicit result IDs")
		}
		baselineID := arg("baseline_result_id")
		population := arg("population")
		baseline, beforeRows := source, rows
		if baselineID != "" && baselineID != id {
			baseline, err = v.read(s, baselineID)
			if err != nil {
				return nil, err
			}
			baselinePath := arg("baseline_rows_path")
			if baselinePath == "" {
				baselinePath = path
			}
			beforeRows, _ = visualizationField(baseline.Body, baselinePath).([]any)
			data.Partial = data.Partial || baseline.Cursor.More || baseline.Cursor.Offset > 1
		}
		before := visualizationRow(beforeRows, args["baseline_row"])
		after := visualizationRow(rows, args["current_row"])
		beforeUnit, afterUnit := visualizationDimension(baseline.Body, before, unit), visualizationDimension(source.Body, after, unit)
		beforePop, afterPop := visualizationDimension(baseline.Body, before, population), visualizationDimension(source.Body, after, population)
		bLabel, aLabel := visualizationText(visualizationField(before, label)), visualizationText(visualizationField(after, label))
		bMeasure, aMeasure := visualizationCellValue(visualizationField(before, measure)), visualizationCellValue(visualizationField(after, measure))
		if label == "" || measure == "" || bLabel == "" || aLabel == "" || bLabel == aLabel || (baselineID != "" && baselineID != id && (beforePop == "" || beforeUnit == "")) || beforePop != afterPop || beforeUnit != afterUnit || bMeasure == nil || aMeasure == nil || !bMeasure.Number || !aMeasure.Number {
			return nil, fmt.Errorf("visualization comparison needs two named observations with compatible measures, units and populations")
		}
		data.Fields = []string{label, measure}
		data.Rows = [][]*visualizationCell{{visualizationCellValue(bLabel), bMeasure}, {visualizationCellValue(aLabel), aMeasure}}
		data.Unit, data.Delta = afterUnit, visualizationDelta(bMeasure.Text, aMeasure.Text)
		if path := arg("detail_path"); path != "" {
			detail, _ := visualizationField(source.Body, path).([]any)
			data.DetailFields = visualizationFields(args["detail_fields"])
			if len(data.DetailFields) > 0 {
				for _, row := range detail[:min(len(detail), visualizationRows-len(data.Rows))] {
					data.DetailRows = append(data.DetailRows, visualizationCells(row, data.DetailFields))
				}
				data.Partial = data.Partial || len(data.DetailRows) < len(detail)
			}
		}
		data.Loaded = len(data.Rows)
		data.Fields = visualizationLabels(data.Fields, args["column_labels"])
		data.DetailFields = visualizationLabels(data.DetailFields, args["column_labels"])
		return data, nil
	}
	if aggregate := arg("aggregate"); aggregate != "" {
		rows, err = visualizationAggregate(data, rows, aggregate, label, measure, unit, source.Body)
		if err != nil {
			return nil, err
		}
	}
	if kind == "summary" {
		if data.Total == "" {
			return nil, fmt.Errorf("visualization summary needs an aggregate")
		}
		return data, nil
	}
	switch kind {
	case "table", "grouped":
		data.Fields = visualizationFields(args["fields"])
		if kind == "grouped" && label != "" {
			grouped := []string{label}
			for _, field := range data.Fields {
				if field != label && len(grouped) < 8 {
					grouped = append(grouped, field)
				}
			}
			data.Fields = grouped
		}
	case "timeline":
		data.Fields = []string{label, arg("event")}
		for _, field := range visualizationFields(args["fields"]) {
			if field != label && field != arg("event") && len(data.Fields) < 8 {
				data.Fields = append(data.Fields, field)
			}
		}
	case "bar", "line":
		if label != "" && measure != "" {
			data.Fields = []string{label, measure}
			if second := arg("value2"); kind == "bar" && second != "" && second != measure {
				data.Fields = append(data.Fields, second)
			}
		}
	default:
		return nil, fmt.Errorf("visualization view is unknown")
	}
	if len(data.Fields) == 0 || (kind == "timeline" && (label == "" || arg("event") == "")) || (kind == "grouped" && label == "") || (len(rows) == 1 && len(data.Fields) == 1) {
		return nil, fmt.Errorf("visualization needs fields from a series or a table")
	}
	hasValue := false
	if kind == "line" || kind == "timeline" {
		rows = visualizationChronological(rows, label)
	}
	data.Loaded = min(len(rows), visualizationRows)
	if kind == "grouped" {
		data.GroupCounts = map[string]int{}
		for _, row := range rows[:data.Loaded] {
			name := visualizationText(visualizationField(row, label))
			if name != "" {
				data.GroupCounts[name] = 0
			}
		}
		for _, row := range rows {
			name := visualizationText(visualizationField(row, label))
			if _, visible := data.GroupCounts[name]; visible {
				data.GroupCounts[name]++
			}
		}
	}
	for _, row := range rows[:data.Loaded] {
		cells := visualizationCells(row, data.Fields)
		if kind == "timeline" && (cells[0] == nil || !visualizationDate(cells[0].Text) || cells[1] == nil || cells[1].Text == "") {
			return nil, fmt.Errorf("visualization timeline needs a timestamp and event label")
		}
		if kind == "bar" || kind == "line" {
			if cells[0] == nil || (kind == "line" && !visualizationDate(cells[0].Text)) {
				return nil, fmt.Errorf("visualization chart needs category labels or ISO dates")
			}
			for _, value := range cells[1:] {
				if value != nil && !value.Number {
					return nil, fmt.Errorf("visualization chart needs numeric measures")
				}
				hasValue = hasValue || value != nil
			}
			rowUnit := visualizationDimension(source.Body, row, unit)
			if len(data.Rows) > 0 && data.Unit != rowUnit {
				return nil, fmt.Errorf("visualization chart needs compatible units")
			}
			data.Unit = rowUnit
		}
		data.Rows = append(data.Rows, cells)
	}
	if (kind == "line" || kind == "bar") && (!hasValue || len(data.Rows) < 2) {
		return nil, fmt.Errorf("visualization chart needs a series")
	}
	data.Fields = visualizationLabels(data.Fields, args["column_labels"])
	return data, nil
}

func visualizationFields(value any) []string {
	args, _ := value.([]any)
	var fields []string
	for _, field := range args[:min(len(args), 8)] {
		if name, ok := field.(string); ok && name != "" && len(name) <= 100 {
			fields = append(fields, name)
		}
	}
	return fields
}

func visualizationCells(row any, fields []string) []*visualizationCell {
	cells := make([]*visualizationCell, 0, len(fields))
	for _, field := range fields {
		cells = append(cells, visualizationCellValue(visualizationField(row, field)))
	}
	return cells
}

func visualizationField(object any, path string) any {
	value, _ := visualizationLookup(object, path)
	return value
}

func visualizationLookup(object any, path string) (any, bool) {
	if path == "" {
		return object, true
	}
	for range 8 {
		row, ok := object.(map[string]any)
		if !ok {
			return nil, false
		}
		if exact, found := row[path]; found {
			return exact, true
		}
		head, tail, found := strings.Cut(path, ".")
		if !found {
			return nil, false
		}
		object, path = row[head], tail
	}
	return nil, false
}

func visualizationText(value any) string {
	if cell := visualizationCellValue(value); cell != nil {
		return cell.Text
	}
	return ""
}

func visualizationCellValue(value any) *visualizationCell {
	switch value := value.(type) {
	case string:
		if len(value) > 512 {
			end := 509
			for !utf8.RuneStart(value[end]) {
				end--
			}
			value = value[:end] + "…"
		}
		cell := &visualizationCell{Text: value}
		if strings.Contains(value, "T") && visualizationDate(value) {
			cell.Kind = "timestamp"
		}
		return cell
	case json.Number:
		number, err := value.Float64()
		if _, exponent, found := strings.Cut(strings.ToLower(value.String()), "e"); found {
			power, parseErr := strconv.Atoi(exponent)
			if parseErr != nil || power < -324 || power > 308 {
				return nil
			}
		}
		if len(value) <= 64 && err == nil && !math.IsInf(number, 0) {
			return &visualizationCell{Text: value.String(), Number: true}
		}
	case bool:
		return &visualizationCell{Text: strconv.FormatBool(value), Kind: "boolean"}
	}
	return nil
}

func visualizationDimension(body, row any, path string) string {
	if path != "" {
		if value := visualizationText(visualizationField(row, path)); value != "" {
			return value
		}
		return visualizationText(visualizationField(body, path))
	}
	return ""
}

func visualizationRow(rows []any, value any) any {
	index, ok := value.(float64)
	if !ok || index < 0 || index >= float64(len(rows)) || index != math.Trunc(index) {
		return nil
	}
	return rows[int(index)]
}

func visualizationDate(value string) bool {
	if _, err := time.Parse(time.DateOnly, value); err == nil {
		return true
	}
	_, err := time.Parse(time.RFC3339, value)
	return err == nil
}

func visualizationTime(value string) time.Time {
	if date, err := time.Parse(time.DateOnly, value); err == nil {
		return date
	}
	date, _ := time.Parse(time.RFC3339Nano, value)
	return date
}

func visualizationChronological(rows []any, field string) []any {
	type observation struct {
		row any
		at  time.Time
	}
	ordered := make([]observation, len(rows))
	for i, row := range rows {
		ordered[i] = observation{row, visualizationTime(visualizationText(visualizationField(row, field)))}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].at.Before(ordered[j].at) })
	for i, observation := range ordered {
		rows[i] = observation.row
	}
	return rows
}

func visualizationCount(value any) *int {
	if number, ok := value.(json.Number); ok {
		if count, err := strconv.Atoi(number.String()); err == nil && count >= 0 {
			return &count
		}
	}
	return nil
}

func visualizationLink(value any) string {
	text, ok := value.(string)
	if !ok || len(text) > 2048 {
		return ""
	}
	link, err := url.Parse(text)
	if err != nil || link.Hostname() == "" || link.User != nil || (link.Scheme != "https" && link.Scheme != "http") {
		return ""
	}
	return link.String()
}

func visualizationDelta(before, after string) string {
	a, aOK := new(big.Rat).SetString(after)
	b, bOK := new(big.Rat).SetString(before)
	if !aOK || !bOK {
		return ""
	}
	return a.Sub(a, b).FloatString(min(324, max(decimalPlaces(before), decimalPlaces(after))))
}
