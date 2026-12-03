package tools

import (
	"bytes"
	"encoding/json"
	"fmt"

	"harness/internal/session"
)

const visualizationChangeBytes = 128 << 10

type visualizationSnapshot struct {
	label, source string
	records       map[string]visualizationRecord
	order         []string
	skipped       int
	partial       bool
}

type visualizationRecord struct {
	key  any
	body any
}

func (v *Visualization) beforeAfter(s *session.Session, args map[string]any) (*visualizationData, error) {
	arg := func(key string) string { return visualizationArg(args, key) }
	key, beforeID, afterID := arg("key"), arg("baseline_result_id"), arg("result_id")
	fields := visualizationFields(args["fields"])
	if key == "" || beforeID == "" || afterID == "" || beforeID == afterID || len(fields) == 0 || args["result_ids"] != nil || args["sample_rows"] != nil {
		return nil, fmt.Errorf("before/after needs two different result IDs, a stable key and fields to compare")
	}
	beforePath, afterPath := arg("baseline_rows_path"), arg("rows_path")
	if _, explicit := args["baseline_rows_path"]; !explicit {
		beforePath = afterPath
	}
	before, err := v.snapshot(s, beforeID, beforePath, key, arg("before_label"), "Before")
	if err != nil {
		return nil, err
	}
	after, err := v.snapshot(s, afterID, afterPath, key, arg("after_label"), "After")
	if err != nil {
		return nil, err
	}
	labels := visualizationLabels(append([]string{key}, fields...), args["column_labels"])
	data := &visualizationData{
		View: "before_after", Title: arg("title"),
		Fields:        []string{labels[0], "Field", "Change", before.label, after.label},
		CoveredInputs: 2, Missing: before.skipped + after.skipped,
		Partial: before.partial || after.partial,
	}
	for _, source := range []string{before.source, after.source} {
		if source != "" {
			data.SourceLabels = append(data.SourceLabels, source)
		}
	}
	retainedBytes := 0
	addChanges := func(id string, key any, from, to any) {
		var record *visualizationCell
		for i, field := range fields {
			fieldLabel := labels[i+1]
			old, oldPresent := visualizationLookup(from, field)
			next, nextPresent := visualizationLookup(to, field)
			oldJSON, _ := json.Marshal(old)
			nextJSON, _ := json.Marshal(next)
			if oldPresent == nextPresent && bytes.Equal(oldJSON, nextJSON) {
				continue
			}
			data.Observed++
			size := len(id) + len(fieldLabel) + len(oldJSON) + len(nextJSON)
			if len(data.Rows) == visualizationRows || retainedBytes+size > visualizationChangeBytes {
				continue
			}
			change := "Changed"
			if !oldPresent {
				change = "Added"
			} else if !nextPresent {
				change = "Removed"
			}
			if record == nil {
				record = visualizationChangeCell(key, []byte(id), true)
			}
			data.Rows = append(data.Rows, []*visualizationCell{
				record,
				{Text: fieldLabel}, {Text: change},
				visualizationChangeCell(old, oldJSON, oldPresent),
				visualizationChangeCell(next, nextJSON, nextPresent),
			})
			retainedBytes += size
		}
	}
	for _, id := range before.order {
		from := before.records[id]
		to, found := after.records[id]
		if found || !after.partial {
			addChanges(id, from.key, from.body, to.body)
		}
	}
	if !before.partial {
		for _, id := range after.order {
			if _, found := before.records[id]; !found {
				to := after.records[id]
				addChanges(id, to.key, nil, to.body)
			}
		}
	}
	data.Loaded = len(data.Rows)
	data.Partial = data.Partial || data.Loaded < data.Observed
	return data, nil
}

func (v *Visualization) snapshot(s *session.Session, id, path, key, label, fallback string) (visualizationSnapshot, error) {
	result, err := v.read(s, id)
	if err != nil {
		return visualizationSnapshot{}, err
	}
	rows, ok := visualizationField(result.Body, path).([]any)
	if !ok {
		return visualizationSnapshot{}, fmt.Errorf("before/after snapshots need arrays at the selected paths")
	}
	if label == "" {
		label = fallback
	}
	limit := min(len(rows), visualizationScanRows/2)
	input := visualizationSnapshot{
		label: label, source: result.SourceLabel, records: make(map[string]visualizationRecord, limit),
		partial: limit < len(rows) || result.Cursor.More || result.Cursor.Offset > 1,
	}
	for _, row := range rows[:limit] {
		value := visualizationField(row, key)
		switch value := value.(type) {
		case string:
			if value == "" {
				input.skipped++
				continue
			}
		case json.Number:
		default:
			input.skipped++
			continue
		}
		encoded, _ := json.Marshal(value)
		id := string(encoded)
		if _, duplicate := input.records[id]; duplicate {
			return visualizationSnapshot{}, fmt.Errorf("before/after needs a unique key in each snapshot")
		}
		input.records[id] = visualizationRecord{key: value, body: row}
		input.order = append(input.order, id)
	}
	input.partial = input.partial || input.skipped > 0
	return input, nil
}

func visualizationChangeCell(value any, encoded []byte, present bool) *visualizationCell {
	if !present {
		return nil
	}
	switch value := value.(type) {
	case nil:
		return &visualizationCell{Text: "null", Kind: "null"}
	case string:
		return &visualizationCell{Text: value, Kind: "string"}
	case json.Number:
		return &visualizationCell{Text: value.String(), Number: true}
	case bool:
		return &visualizationCell{Text: string(encoded), Kind: "boolean"}
	default:
		return &visualizationCell{Text: string(encoded), Kind: "json"}
	}
}
