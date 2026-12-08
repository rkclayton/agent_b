package tools

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"harness/internal/session"
)

const visualizationInputLimit = 16
const visualizationScanRows = 16384

func visualizationIDs(input any) []string {
	raw, _ := input.([]any)
	if len(raw) < 1 || len(raw) > visualizationInputLimit {
		return nil
	}
	ids := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, value := range raw {
		id, _ := value.(string)
		if id == "" || len(id) > 160 || seen[id] {
			return nil
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

func (v *Visualization) inputs(s *session.Session, args map[string]any) (visualizationSource, []any, *visualizationData, error) {
	mode := 0
	if args["sample_rows"] != nil {
		mode++
	}
	if args["result_ids"] != nil {
		mode++
	}
	if args["result_id"] != nil {
		mode++
	}
	var primary visualizationSource
	var rows []any
	data := &visualizationData{View: visualizationArg(args, "view")}
	if mode != 1 {
		return primary, nil, nil, visualizationSourceError(args)
	}
	if args["sample_rows"] != nil {
		sample, _ := args["sample_rows"].([]any)
		if len(sample) == 0 || len(sample) > visualizationRows {
			return primary, nil, nil, fmt.Errorf("sample data needs 1 to %d rows", visualizationRows)
		}
		raw, err := json.Marshal(sample)
		if err != nil || len(raw) > 32<<10 {
			return primary, nil, nil, fmt.Errorf("sample data exceeds the size limit")
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&rows); err != nil {
			return primary, nil, nil, err
		}
		// item 351: figures the user typed are drawn as theirs; anything else is an example
		if source, _ := args["rows_source"].(string); source == "user" {
			data.UserFigures = true
		} else if source == "agent" {
			// item 35d: figures the agent worked out; checked against source_ids and marked
			data.agentRows = true
		} else if source != "" && source != "invented" {
			return primary, nil, nil, fmt.Errorf("rows_source must be user or invented, or agent with source_ids")
		} else {
			data.Sample = true
		}
		data.Observed = len(rows)
		return primary, rows, data, nil
	}
	ids := visualizationIDs(args["result_ids"])
	if args["result_ids"] == nil {
		ids = []string{visualizationArg(args, "result_id")}
	} else if len(ids) == 0 {
		return primary, nil, nil, fmt.Errorf("select up to %d distinct result IDs", visualizationInputLimit)
	}
	path := visualizationArg(args, "rows_path")
	unit := visualizationArg(args, "unit")
	for _, id := range ids {
		if len(rows) == visualizationScanRows {
			data.Skipped++
			continue
		}
		source, err := v.read(s, id)
		if err != nil {
			if len(ids) == 1 {
				return primary, nil, nil, err
			}
			data.Skipped++
			continue
		}
		values, err := visualizationRowsAt(source.Body, path, "rows_path")
		if err != nil || len(values) == 0 {
			if err != nil {
				return primary, nil, nil, err
			}
			if len(ids) == 1 {
				return primary, nil, nil, fmt.Errorf("rows_path selects an empty array")
			}
			data.Skipped++
			continue
		}
		if data.CoveredInputs == 0 {
			primary = source
		} else if visualizationDimension(source.Body, nil, unit) != visualizationDimension(primary.Body, nil, unit) {
			return primary, nil, nil, fmt.Errorf("visualization inputs need compatible units")
		}
		data.CoveredInputs++
		if source.SourceLabel != "" {
			data.SourceLabels = append(data.SourceLabels, source.SourceLabel)
		}
		taken := values[:min(len(values), visualizationScanRows-len(rows))]
		if visualizationUsesResult(args) {
			// item 35d: each row can be labelled with the result it came from
			taken = withResultLabel(taken, cmp.Or(source.SourceLabel, id))
		}
		rows = append(rows, taken...)
		data.Observed += len(values)
		data.Partial = data.Partial || source.Cursor.More || source.Cursor.Offset > 1
	}
	if count, ok := args["skipped_inputs"].(float64); ok && count >= 1 && count <= 1000 && count == float64(int(count)) {
		data.Skipped += int(count)
	}
	if len(rows) == 0 {
		return primary, nil, nil, fmt.Errorf("no selected rows from available sources")
	}
	data.Partial = data.Partial || data.Skipped > 0 || len(rows) < data.Observed
	data.Observed = len(rows)
	return primary, rows, data, nil
}

func visualizationAggregate(data *visualizationData, rows []any, action, label, measure, second, unit string, body any) ([]any, error) {
	if (action != "sum" && action != "count") || (action == "sum" && measure == "") || (label != "" && measure == label) {
		return nil, fmt.Errorf("choose count or a numeric measure to sum")
	}
	type bucket struct {
		category any
		value    big.Rat
		places   int
		// second is value2's sum, by the same label (item 35d)
		second       big.Rat
		secondPlaces int
		secondKnown  bool
	}
	buckets := map[string]*bucket{}
	order := make([]*bucket, 0)
	var total big.Rat
	precision, known := 0, 0
	for _, row := range rows {
		category := visualizationField(row, label)
		key := ""
		if label != "" {
			key = visualizationText(category)
			if key == "" {
				data.Missing++
				continue
			}
		}
		places := 0
		value := big.NewRat(1, 1)
		if action == "sum" {
			cell := visualizationCellValue(visualizationField(row, measure))
			if cell == nil || !cell.Number {
				data.Missing++
				continue
			}
			rowUnit := visualDimension(body, row, unit, "unit", "units", "currency")
			if incompatibleDimension(data.Unit, rowUnit) {
				return nil, fmt.Errorf("visualization sum needs compatible units")
			}
			if rowUnit != "" {
				data.Unit = rowUnit
			}
			if _, ok := value.SetString(cell.Text); !ok {
				data.Missing++
				continue
			}
			places = decimalPlaces(cell.Text)
		}
		known++
		total.Add(&total, value)
		precision = max(precision, places)
		group, ok := buckets[key]
		if !ok {
			group = &bucket{category: category}
			buckets[key] = group
			order = append(order, group)
		}
		group.value.Add(&group.value, value)
		group.places = max(group.places, places)
		if second != "" {
			if cell := visualizationCellValue(visualizationField(row, second)); cell != nil && cell.Number {
				if amount, ok := new(big.Rat).SetString(cell.Text); ok {
					group.second.Add(&group.second, amount)
					group.secondPlaces = max(group.secondPlaces, decimalPlaces(cell.Text))
					group.secondKnown = true
				}
			}
		}
	}
	if known == 0 {
		return nil, fmt.Errorf("visualization summary has no known values")
	}
	data.Total = total.FloatString(min(324, precision))
	if measure == "" {
		measure = "count"
	}
	result := make([]any, 0, len(order))
	for _, group := range order {
		row := map[string]any{label: group.category, measure: json.Number(group.value.FloatString(min(324, group.places)))}
		if second != "" && group.secondKnown {
			row[second] = json.Number(group.second.FloatString(min(324, group.secondPlaces)))
		}
		result = append(result, row)
	}
	return result, nil
}

func (data *visualizationData) summary() string {
	if data.Summary != "" {
		return data.Summary
	}
	text := "Total " + data.Total
	if data.Unit != "" {
		text += " " + data.Unit
	}
	text += fmt.Sprintf(" across %d covered records", data.Observed)
	if data.CoveredInputs > 0 {
		text += fmt.Sprintf(" from %d inputs", data.CoveredInputs)
	}
	if data.Missing > 0 {
		text += fmt.Sprintf("; %d records missing a required value", data.Missing)
	}
	if data.Skipped > 0 {
		text += fmt.Sprintf("; %d inputs skipped", data.Skipped)
	}
	if data.Partial {
		text += "; partial coverage"
	}
	return text + "."
}

func decimalPlaces(value string) int {
	base, exponent, _ := strings.Cut(strings.ToLower(value), "e")
	power, _ := strconv.Atoi(exponent)
	_, fraction, _ := strings.Cut(base, ".")
	return max(0, len(fraction)-power)
}

func visualizationLabels(fields []string, overrides any) []string {
	names, _ := overrides.(map[string]any)
	labels := make([]string, len(fields))
	for i, field := range fields {
		if label := visualizationArg(names, field); label != "" {
			labels[i] = label
			continue
		}
		var words strings.Builder
		runes := []rune(field)
		for j, current := range runes {
			if current == '_' || current == '-' || current == '.' {
				words.WriteByte(' ')
				continue
			}
			if j > 0 && unicode.IsUpper(current) && unicode.IsLower(runes[j-1]) {
				words.WriteByte(' ')
			}
			words.WriteRune(current)
		}
		parts := strings.Fields(words.String())
		for j, part := range parts {
			switch strings.ToLower(part) {
			case "id", "ip", "api", "url", "cpu":
				parts[j] = strings.ToUpper(part)
			default:
				part = strings.ToLower(part)
				if j == 0 {
					letters := []rune(part)
					letters[0] = unicode.ToUpper(letters[0])
					part = string(letters)
				}
				parts[j] = part
			}
		}
		labels[i] = strings.Join(parts, " ")
	}
	return labels
}

// visualizationSourceError names what was sent and the one retry that works
// (item 349 check 3); it never suggests that anything was drawn.
func visualizationSourceError(args map[string]any) error {
	given := []string{}
	for _, key := range []string{"result_id", "result_ids", "sample_rows"} {
		if args[key] != nil {
			given = append(given, key)
		}
	}
	keep := []string{}
	for _, key := range []string{"view", "label", "value", "value2", "rows_path"} {
		if value := visualizationArg(args, key); value != "" {
			keep = append(keep, fmt.Sprintf("%s %q", key, value))
		}
	}
	fields := ""
	if len(keep) > 0 {
		fields = ", keeping " + strings.Join(keep, ", ")
	}
	if len(given) == 0 {
		return fmt.Errorf("nothing was drawn: visualization needs one source; send result_id (one retained JSON result of this chat), result_ids (up to %d of them) or sample_rows%s", visualizationInputLimit, fields)
	}
	retry := ""
	switch {
	case args["result_ids"] != nil && len(visualizationIDs(args["result_ids"])) > 0:
		encoded, _ := json.Marshal(visualizationIDs(args["result_ids"]))
		retry = "result_ids " + string(encoded)
	case args["result_id"] != nil && visualizationArg(args, "result_id") != "":
		retry = fmt.Sprintf("result_id %q", visualizationArg(args, "result_id"))
	default:
		retry = "sample_rows"
	}
	return fmt.Errorf("nothing was drawn: visualization takes one source and this call sent %s; send again with only %s%s", strings.Join(given, " and "), retry, fields)
}
