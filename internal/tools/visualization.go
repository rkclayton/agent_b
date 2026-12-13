package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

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
	return "Answer in prose by default; draw one view per call, with a title, and explain the finding in prose. Rows come from earlier JSON results of this chat, or sample_rows. Example: a result whose body is {\"items\":[{\"day\":\"2026-12-01\",\"visits\":9},{\"day\":\"2026-12-02\",\"visits\":12}]} draws with {\"view\":\"bar\",\"result_id\":\"<its id>\",\"rows_path\":\"items\",\"label\":\"day\",\"value\":\"visits\"}. To chart several results together (a page per day), send result_ids; label _result names the result each row came from. To count or sum per day from date-times, send that field as label with bucket day, timezone and aggregate. sample_rows are figures the user typed (rows_source user), invented examples (invented), or figures you worked out (agent, with source_ids naming the results they came from). Line takes ordered labels of any kind; timeline needs times. Comparison draws two results, two rows of one result, or value and value2 of one result. Use before_after for matched record snapshots. Honor text-only requests."
}

func (v *Visualization) Schema() map[string]any {
	field := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	index := func(description string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 0, "description": description}
	}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"view"}, "properties": map[string]any{
		"result_id":          field("One authorized JSON result from this chat"),
		"result_ids":         map[string]any{"description": "Result IDs from this chat, in source order; use for multiple inputs.", "type": "array", "items": field("Authorized result ID, in source order"), "minItems": 1, "maxItems": 16},
		"sample_rows":        map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "minItems": 1, "maxItems": visualizationRows, "description": "Rows to draw when no result holds them: figures the user typed in this chat, or invented examples when requested. Say which in rows_source."},
		"rows_source":        map[string]any{"type": "string", "enum": []string{"invented", "user", "agent"}, "description": "For sample_rows: user for the user's own figures, drawn as theirs; agent for figures you worked out, with source_ids naming the results they came from; invented (the default) for examples, drawn as sample data."},
		"source_ids":         map[string]any{"type": "array", "items": field("Authorized result ID"), "minItems": 1, "maxItems": visualizationInputLimit, "description": "For rows_source agent: the results your rows were worked out from. Each row's label and figure is checked against them."},
		"source_rows_path":   field("Optional dotted path to the row array in each source_ids result."),
		"bucket":             map[string]any{"type": "string", "enum": []string{"day"}, "description": "Group a date-time label by calendar day in timezone before aggregate."},
		"view":               map[string]any{"description": "Chart or table layout; grouped collects rows by label.", "type": "string", "enum": []string{"table", "bar", "line", "timeline", "comparison", "grouped", "summary", "before_after", "pie"}},
		"title":              field("Optional descriptive title; omit redundant labels"),
		"column_labels":      map[string]any{"description": "Optional mapping from source field names to display labels.", "type": "object", "additionalProperties": field("Readable field label")},
		"item_noun":          field("Optional plural noun for grouped item counts"),
		"rows_path":          field("Optional dotted path. Omit for an array body or a sole top-level array."),
		"fields":             map[string]any{"description": "Up to eight source fields to show as columns; omit for inferred columns.", "type": "array", "items": field("Field in each row"), "maxItems": 8},
		"label":              field("Category or date field for a chart, group field for grouped, period field for comparison. _result labels each row with the result it came from."),
		"value":              field("Numeric measure field for a chart or comparison."),
		"value2":             field("Optional second numeric field for a paired bar or a second line, with the same units."),
		"event":              field("Event description field for a timeline; label is its timestamp field."),
		"aggregate":          map[string]any{"type": "string", "enum": []string{"sum", "count"}, "description": "Aggregate all covered records before limiting the view. Use label to group when applicable."},
		"skipped_inputs":     index("Number of inputs omitted from the supplied results."),
		"unit":               field("Path to a source unit, in the row or body."),
		"population":         field("Path to a source population identifier, in the row or body."),
		"end":                field("Optional end timestamp field for a timeline span."),
		"timezone":           field("Optional IANA display zone for timestamps that identify an instant."),
		"baseline_result_id": field("Optional second result from this chat. Defaults to the primary result."),
		"baseline_rows_path": field("Optional array path in the baseline body."),
		"key":                field("Stable unique string or numeric field path in both snapshots for before_after."),
		"before_label":       field("Label for the baseline snapshot in before_after. Defaults to Before."),
		"after_label":        field("Label for the primary snapshot in before_after. Defaults to After."),
		"detail_path":        field("Optional array of contributing rows from the primary body."),
		"detail_fields":      map[string]any{"description": "Source fields to show when a grouped entry expands.", "type": "array", "items": field("Field in each contributing row"), "maxItems": 8},
		"baseline_row":       index("Zero-based baseline row; defaults to the first."), "current_row": index("Zero-based current row; defaults to the second row, or the first in a separate result."),
		"as_of":       field("Body path to the time the source says the data is current as of."),
		"reported":    field("Body path to the reported observation count."),
		"expected":    field("Body path to the expected observation count."),
		"source_link": field("Body path to a source-provided link."),
		"composition": map[string]any{"type": "object", "description": visualizationCompositionReference},
	}}
}

type visualizationCell struct {
	Text   string `json:"text"`
	Number bool   `json:"number,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Time   *int64 `json:"time,omitempty"`
}

type visualizationData struct {
	Composition   *visualizationComposition `json:"composition,omitempty"`
	Diagnostics   []string                  `json:"diagnostics,omitempty"`
	Summary       string                    `json:"-"`
	MoreRows      [][]*visualizationCell    `json:"more_rows,omitempty"`
	TimeZone      string                    `json:"timezone,omitempty"`
	AxisMode      string                    `json:"axis_mode,omitempty"`
	TimelineEnd   int                       `json:"timeline_end,omitempty"`
	Direction     string                    `json:"direction,omitempty"`
	DetailFields  []string                  `json:"detail_fields,omitempty"`
	DetailRows    [][]*visualizationCell    `json:"detail_rows,omitempty"`
	View          string                    `json:"view"`
	Fields        []string                  `json:"fields"`
	Rows          [][]*visualizationCell    `json:"rows"`
	Unit          string                    `json:"unit,omitempty"`
	Delta         string                    `json:"delta,omitempty"`
	Partial       bool                      `json:"partial,omitempty"`
	Loaded        int                       `json:"loaded"`
	AsOf          string                    `json:"as_of,omitempty"`
	Reported      *int                      `json:"reported,omitempty"`
	Expected      *int                      `json:"expected,omitempty"`
	SourceLink    string                    `json:"source_link,omitempty"`
	SourceLabels  []string                  `json:"source_labels,omitempty"`
	Title         string                    `json:"title,omitempty"`
	Sample        bool                      `json:"sample,omitempty"`
	UserFigures   bool                      `json:"user_figures,omitempty"` // item 351: sample_rows the user typed, not invented
	CoveredInputs int                       `json:"covered_inputs,omitempty"`
	Skipped       int                       `json:"skipped,omitempty"`
	Observed      int                       `json:"observed,omitempty"`
	Missing       int                       `json:"missing,omitempty"`
	ItemNoun      string                    `json:"item_noun,omitempty"`
	Total         string                    `json:"total,omitempty"`
	GroupCounts   map[string]int            `json:"group_counts,omitempty"`
	// Mark and SourceFigures are for rows the agent worked out (item 35d): "checked against
	// source" when every figure was reproduced from the results named, "prepared by the
	// agent" otherwise; a figure reproduced differently is given beside the row, by index.
	Mark          string   `json:"mark,omitempty"`
	SourceFigures []string `json:"source_figures,omitempty"`
	agentRows     bool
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

func (v *Visualization) CallDetailed(ctx context.Context, s *session.Session, args map[string]any) CallDetail {
	if input, present := args["composition"]; present {
		started := time.Now()
		composed, err := v.compose(ctx, s, input)
		if err == nil {
			message := "Visualization selected. Explain the result in prose."
			if len(composed.Diagnostics) > 0 {
				message += " " + strings.Join(composed.Diagnostics, " ")
			}
			return CallDetail{Content: message, Metadata: map[string]any{"visualization": composed}}
		}
		if ctx.Err() != nil {
			return CallDetail{Err: ctx.Err()}
		}
		var invalidLayout visualizationLayoutError
		if errors.As(err, &invalidLayout) {
			log.Printf("visualization composition failed phase=layout class=invalid duration_ms=%d", time.Since(started).Milliseconds())
			ordinary, buildErr := v.build(s, args)
			if buildErr == nil && ordinary.View != "summary" && ordinary.Loaded > 0 {
				ordinary.Diagnostics = []string{invalidLayout.Error()}
				return CallDetail{
					Content:  "The ordinary view is available. " + invalidLayout.Error(),
					Metadata: map[string]any{"visualization": ordinary},
				}
			}
		} else {
			log.Printf("visualization composition failed phase=bindings class=invalid duration_ms=%d", time.Since(started).Milliseconds())
		}
		return CallDetail{Err: visualizationRefusal(err, args)}
	}
	view, err := v.build(s, args)
	if err != nil {
		return CallDetail{Err: visualizationRefusal(err, args)}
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
		return source, errVisualizationSource
	}
	content, ok := v.source(s, id)
	if !ok || len(content) > VisualizationSourceBytes+4096 {
		return source, errVisualizationSource
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&source); err != nil || source.Status < 200 || source.Status >= 300 {
		return source, fmt.Errorf("%w: it requires successful structured JSON", errVisualizationSource)
	}
	if source.Body == nil {
		// a batch receipt or an exact count is its own body (item 349 check 3);
		// its cursor carries its coverage
		whole := json.NewDecoder(strings.NewReader(content))
		whole.UseNumber()
		_ = whole.Decode(&source.Body)
	}
	return source, nil
}

func (v *Visualization) build(s *session.Session, args map[string]any) (*visualizationData, error) {
	arg := func(key string) string { return visualizationArg(args, key) }
	kind := arg("view")
	if kind == "comparison" {
		return v.compare(s, args)
	}
	if kind == "before_after" {
		return v.beforeAfter(s, args)
	}
	source, rows, data, err := v.inputs(s, args)
	if err != nil {
		return nil, err
	}
	data.Title, data.ItemNoun = arg("title"), arg("item_noun")
	if err := applyVisualizationMetadata(data, source, args); err != nil {
		return nil, err
	}
	fields := visualFields(rows)
	label, measure, unit := arg("label"), arg("value"), arg("unit")
	action, second := arg("aggregate"), arg("value2")
	if bucket := arg("bucket"); bucket != "" {
		if bucket != "day" {
			return nil, fmt.Errorf("bucket takes day")
		}
		if label == "" {
			return nil, fmt.Errorf("bucket day needs label, the date or time field to group by day")
		}
		if rows, err = visualizationByDay(rows, label, cmp.Or(data.TimeZone, visualDimension(source.Body, nil, "", "timezone", "time_zone"))); err != nil {
			return nil, err
		}
		fields = visualFields(rows)
	}
	labelRole := "category"
	if kind == "line" || kind == "timeline" {
		labelRole = "time"
	}
	if label != "" || slices.Contains([]string{"bar", "line", "timeline", "pie", "grouped"}, kind) {
		chosen, chooseErr := chooseVisualField(rows, fields, "label", label, labelRole, arg("end"), arg("event"))
		if chooseErr != nil && kind == "line" && label == "" {
			// item 35d: a line takes ordered labels that are not dates
			chosen, chooseErr = chooseVisualField(rows, fields, "label", "", "category", arg("end"), arg("event"))
		}
		if chooseErr != nil {
			return nil, chooseErr
		}
		label = chosen
	}
	if kind == "bar" && measure == "" && second == "" && action == "" {
		measure, second = comparableFields(fields)
	}
	// a count needs no measure, whatever the view (item 35d: a line of records per day)
	if measure != "" || (kind == "line" || kind == "pie" || kind == "bar") && action != "count" || action == "sum" {
		measure, err = chooseVisualField(rows, fields, "value", measure, "measure", label, second)
		if err != nil {
			return nil, err
		}
	}
	if second != "" {
		if _, err := chooseVisualField(rows, fields, "value2", second, "measure"); err != nil {
			return nil, err
		}
		switch {
		case second == measure:
			return nil, fmt.Errorf("value2 %q is also value; value2 is a second measure, another numeric field", second)
		case kind != "bar" && kind != "line":
			return nil, fmt.Errorf("value2 is a second measure for a bar or a line; view %s draws one measure, so send it without value2", kind)
		case action == "count":
			return nil, fmt.Errorf("value2 needs aggregate sum or no aggregate; count makes one measure")
		}
	}
	if err := validateVisualDimension(source.Body, rows, unit, "unit"); err != nil {
		return nil, err
	}
	if action != "" {
		rows, err = visualizationAggregate(data, rows, action, label, measure, second, unit, source.Body)
		if err != nil {
			return nil, err
		}
		measure = cmp.Or(measure, "count")
		fields = visualFields(rows)
	}
	if kind == "summary" {
		if data.Total == "" {
			data.Summary = fmt.Sprintf("%d covered records. Available fields: %s.", data.Observed, visualFieldNames(fields))
			if data.Partial {
				data.Summary += " Coverage is partial."
			}
		}
		return data, nil
	}
	if label != "" && measure == label {
		return nil, fmt.Errorf("label and value need distinct fields")
	}
	switch kind {
	case "table", "grouped":
		data.Fields, err = visualizationColumns(rows, fields, visualizationFields(args["fields"]))
		if err != nil {
			return nil, err
		}
		if kind == "grouped" {
			grouped := []string{label}
			for _, field := range data.Fields {
				if field != label && len(grouped) < 8 {
					grouped = append(grouped, field)
				}
			}
			data.Fields = grouped
		}
	case "timeline":
		event, err := chooseVisualField(rows, fields, "event", arg("event"), "event", label, arg("end"))
		if err != nil {
			return nil, err
		}
		if event == label {
			return nil, fmt.Errorf("event and label need distinct fields")
		}
		data.Fields = []string{label, event}
		if end := arg("end"); end != "" {
			if _, err := chooseVisualField(rows, fields, "end", end, "time"); err != nil {
				return nil, err
			}
			data.Fields = append(data.Fields, end)
			data.TimelineEnd = 2
		}
		extra, err := visualizationColumns(rows, nil, visualizationFields(args["fields"]))
		if err != nil {
			return nil, err
		}
		for _, field := range extra {
			if !slices.Contains(data.Fields, field) && len(data.Fields) < 8 {
				data.Fields = append(data.Fields, field)
			}
		}
	case "bar", "line", "pie":
		data.Fields = []string{label, measure}
		if second != "" {
			data.Fields = append(data.Fields, second)
		}
	default:
		return nil, fmt.Errorf("visualization view is unknown")
	}
	if len(data.Fields) == 0 {
		return nil, fmt.Errorf("visualization needs fields from a series or a table")
	}
	var times []visualTimeRow
	if kind == "line" && !visualizationAllDates(rows, label) {
		// item 35d: labels that are not dates (W1, Q3, Mon, a name) are drawn in the
		// order the rows give them, evenly spaced, as written
		data.AxisMode = "ordered"
	} else if kind == "line" || kind == "timeline" {
		rows, times, data.AxisMode, err = visualizationTimes(rows, label, arg("end"), source.Body)
		if err != nil {
			return nil, err
		}
	}
	if kind == "grouped" {
		data.GroupCounts = map[string]int{}
		for _, row := range rows[:min(len(rows), visualizationRows)] {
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
	retainedBytes := 0
	hasValue, isChart := false, kind == "bar" || kind == "line" || kind == "pie"
	var pieTotal big.Rat
	pieLabels := map[string]bool{}
	piePopulation := ""
	if kind == "pie" {
		if visualNamed(measure, "rate", "ratio", "average", "mean") {
			return nil, fmt.Errorf("pie value %q is a rate or average; choose amounts from one whole", measure)
		}
		if err := validateVisualDimension(source.Body, rows, arg("population"), "population"); err != nil {
			return nil, err
		}
	}
	for index, row := range rows {
		cells := visualizationCells(row, data.Fields)
		if kind == "timeline" && (cells[1] == nil || cells[1].Text == "") {
			return nil, fmt.Errorf("event %q needs a label in every selected row", data.Fields[1])
		}
		if isChart {
			if cells[0] == nil {
				return nil, fmt.Errorf("label %q is missing in a selected row", label)
			}
			for field, value := range cells[1:] {
				if value != nil && !value.Number {
					return nil, fmt.Errorf("value field %q needs numeric values", data.Fields[field+1])
				}
				hasValue = hasValue || value != nil
			}
			rowUnit := visualDimension(source.Body, row, unit, "unit", "units", "currency")
			if incompatibleDimension(data.Unit, rowUnit) {
				return nil, fmt.Errorf("unit is incompatible between selected rows")
			}
			data.Unit = cmp.Or(rowUnit, data.Unit)
		}
		if kind == "pie" {
			population := visualDimension(source.Body, row, arg("population"), "population", "denominator", "cohort")
			if incompatibleDimension(piePopulation, population) {
				return nil, fmt.Errorf("pie needs compatible populations or denominators")
			}
			piePopulation = cmp.Or(population, piePopulation)
			if cells[1] == nil || pieLabels[cells[0].Text] {
				return nil, fmt.Errorf("pie needs distinct categories and a known value for each part")
			}
			pieLabels[cells[0].Text] = true
			value, ok := new(big.Rat).SetString(cells[1].Text)
			if !ok || value.Sign() < 0 {
				return nil, fmt.Errorf("pie parts must be nonnegative")
			}
			pieTotal.Add(&pieTotal, value)
		}
		if len(times) > 0 {
			cells[0].Time = &times[index].start
			if data.TimelineEnd > 0 && cells[data.TimelineEnd] != nil {
				cells[data.TimelineEnd].Time = times[index].end
			}
		}
		data.retainRow(cells, &retainedBytes)
	}
	if kind == "pie" && (pieTotal.Sign() <= 0 || len(rows) > 8 || data.Partial) {
		return nil, fmt.Errorf("pie needs a complete positive whole of up to eight categories")
	}
	if isChart && (!hasValue || len(data.Rows) < 2) {
		return nil, fmt.Errorf("visualization chart needs a series")
	}
	if data.agentRows {
		if err := v.checkAgentRows(s, args, data, label, measure); err != nil {
			return nil, err
		}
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
	if cell := visualizationCellValue(value); cell != nil && cell.Kind != "json" {
		return cell.Text
	}
	return ""
}

func visualizationCellValue(value any) *visualizationCell {
	switch value := value.(type) {
	case string:
		cell := &visualizationCell{Text: value}
		if len(value) >= 10 && visualizationDate(value) {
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
	case map[string]any, []any:
		encoded, _ := json.Marshal(value)
		return &visualizationCell{Text: string(encoded), Kind: "json"}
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

// Item 36s: sent short. The arguments are the ones his journals' calls used most; the rest are in
// the whole reference that comes with the first use, and are accepted from the first call.
func (*Visualization) ShortDescription() string {
	return "Use prose by default. A bar needs retained result_id, label and value."
}

func (v *Visualization) ShortSchema() map[string]any {
	full := v.Schema()["properties"].(map[string]any)
	properties := map[string]any{}
	for name, description := range map[string]string{
		"view":        "Display layout; grouped collects rows by label.",
		"title":       "Optional chart title.",
		"result_id":   "Earlier JSON result ID.",
		"rows_path":   "Dotted array path.",
		"sample_rows": "Inline rows to draw.",
		"rows_source": "Invented examples, user figures or agent-derived rows.",
		"label":       "Category or ISO date.",
		"value":       "Numeric field.",
		"value2":      "Second measure for bar, line or comparison.",
		"fields":      "Fields to display in order.",
	} {
		properties[name] = shortProperty(full[name], description)
	}
	properties["composition"] = map[string]any{"type": "object", "description": "Layout v1. See reference_only."}
	return map[string]any{"type": "object", "required": []string{"view"}, "properties": properties}
}

func shortProperty(value any, description string) map[string]any {
	property := maps.Clone(value.(map[string]any))
	property["description"] = description
	return property
}
