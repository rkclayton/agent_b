package tools

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"harness/internal/session"
)

func (v *Visualization) compare(s *session.Session, args map[string]any) (*visualizationData, error) {
	arg := func(name string) string { return visualizationArg(args, name) }
	beforeID, afterID := arg("baseline_result_id"), arg("result_id")
	if ids := visualizationIDs(args["result_ids"]); args["result_ids"] != nil {
		if len(ids) != 2 || beforeID != "" || afterID != "" || args["sample_rows"] != nil {
			return nil, fmt.Errorf("comparison result_ids needs exactly two distinct IDs in baseline, current order; %s", comparisonForms)
		}
		beforeID, afterID = ids[0], ids[1]
	}
	var before, after visualizationSource
	var oldRows, newRows []any
	var data *visualizationData
	var err error
	separate := beforeID != "" && beforeID != afterID
	if separate {
		if args["sample_rows"] != nil {
			return nil, fmt.Errorf("comparison needs one source mode")
		}
		if before, err = v.read(s, beforeID); err != nil {
			return nil, err
		}
		if after, err = v.read(s, afterID); err != nil {
			return nil, err
		}
		oldRows, err = comparisonRows(before.Body, cmp.Or(arg("baseline_rows_path"), arg("rows_path")), "baseline_rows_path")
		if err == nil {
			newRows, err = comparisonRows(after.Body, arg("rows_path"), "rows_path")
		}
		if err != nil {
			return nil, err
		}
		data = &visualizationData{View: "comparison", CoveredInputs: 2,
			Partial: before.Cursor.More || after.Cursor.More || before.Cursor.Offset > 1 || after.Cursor.Offset > 1}
	} else {
		after, newRows, data, err = v.inputs(s, args)
		if err != nil {
			return nil, err
		}
		before, oldRows = after, newRows
	}
	data.Title = arg("title")
	if err := applyVisualizationMetadata(data, after, args); err != nil {
		return nil, err
	}
	fields := visualFields(newRows)
	oldFields := fields
	if separate {
		oldFields = visualFields(oldRows)
	}
	labelOverride, valueOverride, secondOverride := arg("label"), arg("value"), arg("value2")
	if secondOverride != "" && (separate || args["baseline_row"] != nil || args["current_row"] != nil) {
		return nil, fmt.Errorf("value2 applies to a comparison of two measures in one result")
	}
	if !separate && (secondOverride != "" || valueOverride == "") && args["baseline_row"] == nil && args["current_row"] == nil {
		first, second := comparableFields(fields)
		first, second = cmp.Or(valueOverride, first), cmp.Or(secondOverride, second)
		if first == "" && secondOverride != "" {
			first, err = chooseVisualField(newRows, fields, "value", "", "measure", labelOverride, secondOverride)
			if err != nil {
				return nil, err
			}
		}
		if first != "" && second != "" {
			paired := make(map[string]any, len(args)+2)
			for key, value := range args {
				paired[key] = value
			}
			paired["view"], paired["value"], paired["value2"] = "bar", first, second
			return v.build(s, paired)
		}
	}
	if separate && valueOverride == "" {
		fields = slices.DeleteFunc(fields, func(field visualField) bool {
			return !slices.ContainsFunc(oldFields, func(other visualField) bool {
				return other.name == field.name && other.number > 0 && other.number == other.present
			})
		})
	}
	measure, err := chooseVisualField(newRows, fields, "value", valueOverride, "measure")
	if err != nil {
		return nil, err
	}
	if separate {
		if _, err = chooseVisualField(oldRows, oldFields, "value in baseline", measure, "measure"); err != nil {
			return nil, err
		}
	}
	unit, population := arg("unit"), arg("population")
	for _, item := range []struct {
		source visualizationSource
		rows   []any
	}{{before, oldRows}, {after, newRows}} {
		if err := validateVisualDimension(item.source.Body, item.rows, unit, "unit"); err != nil {
			return nil, err
		}
		if err := validateVisualDimension(item.source.Body, item.rows, population, "population"); err != nil {
			return nil, err
		}
	}
	if separate && (len(oldRows) > 1 || len(newRows) > 1) && args["baseline_row"] == nil && args["current_row"] == nil {
		label, err := chooseVisualField(newRows, visualFields(newRows), "label", labelOverride, "category", measure)
		if err != nil {
			return nil, err
		}
		beforeName, afterName := cmp.Or(arg("before_label"), before.SourceLabel), cmp.Or(arg("after_label"), after.SourceLabel)
		if beforeName == "" || afterName == "" || beforeName == afterName {
			return nil, fmt.Errorf("choose before_label and after_label for the two aligned sources")
		}
		index := make(map[string]any, len(oldRows))
		for _, row := range oldRows {
			key := visualizationText(visualizationField(row, label))
			if _, exists := index[key]; exists || key == "" {
				return nil, fmt.Errorf("label %q needs unique values in the baseline rows", label)
			}
			index[key] = row
		}
		data.View, data.Fields = "bar", []string{visualizationLabels([]string{label}, args["column_labels"])[0], beforeName, afterName}
		seen := make(map[string]bool, len(newRows))
		retainedBytes := 0
		for _, row := range newRows {
			key := visualizationText(visualizationField(row, label))
			if seen[key] || key == "" {
				return nil, fmt.Errorf("label %q needs unique values in the current rows", label)
			}
			seen[key] = true
			old, found := index[key]
			if !found {
				data.Partial = true
				continue
			}
			cells, err := comparisonValues(before, after, old, row, measure, unit, population, data)
			if err != nil {
				return nil, err
			}
			data.Observed++
			data.retainRow(append([]*visualizationCell{{Text: key}}, cells...), &retainedBytes)
		}
		if len(data.Rows) == 0 {
			return nil, fmt.Errorf("label %q has no shared observations", label)
		}
		data.Partial = data.Partial || len(seen) != data.Observed || len(index) != data.Observed
		return data, nil
	}
	if !separate && len(newRows) != 2 && (args["baseline_row"] == nil || args["current_row"] == nil) {
		return nil, fmt.Errorf("comparison of one result with %d selected rows needs baseline_row and current_row; %s", len(newRows), comparisonForms)
	}
	defaultCurrent := float64(1)
	if separate {
		defaultCurrent = 0
	}
	old := visualizationRow(oldRows, cmp.Or(args["baseline_row"], any(float64(0))))
	next := visualizationRow(newRows, cmp.Or(args["current_row"], any(defaultCurrent)))
	if old == nil || next == nil {
		return nil, fmt.Errorf("baseline_row or current_row is outside the selected rows")
	}
	beforeName, afterName := arg("before_label"), arg("after_label")
	label := labelOverride
	if label != "" || !separate {
		label, err = chooseVisualField([]any{old, next}, visualFields([]any{old, next}), "label", label, "category", measure)
		if err != nil {
			return nil, err
		}
	} else if label == "" {
		label, _ = chooseVisualField([]any{old, next}, visualFields([]any{old, next}), "label", "", "category", measure)
	}
	beforeName = cmp.Or(beforeName, visualizationText(visualizationField(old, label)), before.SourceLabel)
	afterName = cmp.Or(afterName, visualizationText(visualizationField(next, label)), after.SourceLabel)
	if beforeName == "" || afterName == "" || beforeName == afterName {
		return nil, fmt.Errorf("choose distinct labels for both observations")
	}
	cells, err := comparisonValues(before, after, old, next, measure, unit, population, data)
	if err != nil {
		return nil, err
	}
	if cells[0] == nil || cells[1] == nil {
		return nil, fmt.Errorf("value %q is missing in an observation", measure)
	}
	data.Fields = visualizationLabels([]string{cmp.Or(label, "Source"), measure}, args["column_labels"])
	data.Rows = [][]*visualizationCell{{{Text: beforeName}, cells[0]}, {{Text: afterName}, cells[1]}}
	data.Observed, data.Loaded = 2, 2
	if args["baseline_row"] != nil && args["current_row"] != nil ||
		visualNamed(beforeName, "baseline", "before", "prior", "previous") && visualNamed(afterName, "current", "after", "now") ||
		visualNamed(label, "period", "date", "year", "month", "day", "quarter", "time", "week") {
		data.Delta = visualizationDelta(cells[0].Text, cells[1].Text)
		data.Direction = beforeName + " → " + afterName
	}
	if path := arg("detail_path"); path != "" {
		rows, err := visualizationRowsAt(after.Body, path, "detail_path")
		if err != nil {
			return nil, err
		}
		fields, err := visualizationColumns(rows, visualFields(rows[:min(len(rows), visualizationScanRows)]), visualizationFields(args["detail_fields"]))
		if err != nil {
			return nil, err
		}
		data.DetailFields = visualizationLabels(fields, args["column_labels"])
		budget := 0
		for _, row := range rows {
			cells := visualizationCells(row, fields)
			if !retainVisualCells(&data.DetailRows, cells, &budget) {
				data.Partial = true
				break
			}
		}
	}
	return data, nil
}

// comparisonForms lists the three calls a comparison draws, one line each (item 35d).
const comparisonForms = "comparison draws one of: " +
	"(1) result_ids with two results, baseline then current; " +
	"(2) result_id with baseline_row and current_row, two rows of one result by index; " +
	"(3) result_id with value and value2, two measures of one result across its labels"

func comparisonRows(body any, path, argument string) ([]any, error) {
	if path == "" {
		if object, ok := body.(map[string]any); ok && !slices.ContainsFunc(visualFields([]any{object}), func(field visualField) bool {
			_, array := object[field.name].([]any)
			return array
		}) {
			return []any{object}, nil
		}
	}
	rows, err := visualizationRowsAt(body, path, argument)
	if err == nil && len(rows) == 0 {
		return nil, fmt.Errorf("%s selects an empty array", argument)
	}
	if len(rows) > visualizationScanRows {
		return nil, fmt.Errorf("%s exceeds the row scan bound", argument)
	}
	return rows, err
}

func comparisonValues(before, after visualizationSource, old, next any, measure, unit, population string, data *visualizationData) ([]*visualizationCell, error) {
	beforeUnit := visualDimension(before.Body, old, unit, "unit", "units", "currency")
	afterUnit := visualDimension(after.Body, next, unit, "unit", "units", "currency")
	beforePopulation := visualDimension(before.Body, old, population, "population", "denominator", "cohort")
	afterPopulation := visualDimension(after.Body, next, population, "population", "denominator", "cohort")
	if incompatibleDimension(beforeUnit, afterUnit) || incompatibleDimension(data.Unit, cmp.Or(afterUnit, beforeUnit)) {
		return nil, fmt.Errorf("unit is incompatible between observations")
	}
	if incompatibleDimension(beforePopulation, afterPopulation) {
		return nil, fmt.Errorf("population or denominator is incompatible between observations")
	}
	data.Unit = cmp.Or(afterUnit, beforeUnit, data.Unit)
	result := []*visualizationCell{
		visualizationCellValue(visualizationField(old, measure)), visualizationCellValue(visualizationField(next, measure)),
	}
	for _, cell := range result {
		if cell != nil && !cell.Number {
			return nil, fmt.Errorf("value %q needs numeric observations", measure)
		}
	}
	return result, nil
}

func incompatibleDimension(left, right string) bool {
	return left != "" && right != "" && !strings.EqualFold(left, right)
}

func visualDimension(body, row any, override string, defaults ...string) string {
	if override != "" {
		return visualizationDimension(body, row, override)
	}
	for _, name := range defaults {
		if value := visualizationDimension(body, row, name); value != "" {
			return value
		}
	}
	return ""
}

func validateVisualDimension(body any, rows []any, path, argument string) error {
	if path == "" {
		return nil
	}
	if _, found := visualizationLookup(body, path); found {
		return nil
	}
	for _, row := range rows {
		if _, found := visualizationLookup(row, path); found {
			return nil
		}
	}
	return fmt.Errorf("%s %q is not present in the selected source", argument, path)
}
