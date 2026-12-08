package tools

import (
	"cmp"
	"fmt"
	"math/big"
	"sort"
	"time"

	"harness/internal/session"
)

// visualizationResultField labels each row with the result it came from (item 35d).
const visualizationResultField = "_result"

// visualizationUsesResult says whether a call names the result label anywhere a field goes.
func visualizationUsesResult(args map[string]any) bool {
	for _, key := range []string{"label", "value", "value2", "event"} {
		if visualizationArg(args, key) == visualizationResultField {
			return true
		}
	}
	for _, field := range visualizationFields(args["fields"]) {
		if field == visualizationResultField {
			return true
		}
	}
	return false
}

// withResultLabel copies each row with the result label added; a row that is not an
// object is kept as it is.
func withResultLabel(rows []any, name string) []any {
	labelled := make([]any, len(rows))
	for index, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			labelled[index] = value
			continue
		}
		copied := make(map[string]any, len(row)+1)
		for key, cell := range row {
			copied[key] = cell
		}
		copied[visualizationResultField] = name
		labelled[index] = copied
	}
	return labelled
}

// visualizationDay is the calendar day a date or time falls on in zone: an instant is
// placed in the zone; a date or a local time without an offset is its own day.
func visualizationDay(text string, zone *time.Location) (string, bool) {
	stamp, kind := parseVisualizationTime(text)
	switch kind {
	case "":
		return "", false
	case "instant":
		if zone != nil {
			stamp = stamp.In(zone)
		}
	}
	return stamp.Format(time.DateOnly), true
}

// visualizationByDay replaces each row's label with its calendar day in zone (UTC when
// none is named), so aggregate counts or sums per day; rows come back in day order.
func visualizationByDay(rows []any, label, zoneName string) ([]any, error) {
	zone := time.UTC
	if zoneName != "" {
		loaded, err := loadVisualizationZone(zoneName)
		if err != nil {
			return nil, fmt.Errorf("timezone %q is not a recognized IANA zone", zoneName)
		}
		zone = loaded
	}
	type dated struct {
		day string
		row any
	}
	days := make([]dated, 0, len(rows))
	for _, value := range rows {
		row, ok := value.(map[string]any)
		text := visualizationText(visualizationField(value, label))
		day, parsed := visualizationDay(text, zone)
		if !ok || !parsed {
			return nil, fmt.Errorf("bucket day needs label %q to be a date or time in every row; one row has %q", label, text)
		}
		copied := make(map[string]any, len(row))
		for key, cell := range row {
			copied[key] = cell
		}
		copied[label] = day
		days = append(days, dated{day, copied})
	}
	sort.SliceStable(days, func(i, j int) bool { return days[i].day < days[j].day })
	result := make([]any, len(days))
	for index, item := range days {
		result[index] = item.row
	}
	return result, nil
}

// visualizationAllDates says whether every row's label is an ISO date or time.
func visualizationAllDates(rows []any, label string) bool {
	for _, row := range rows {
		if !visualizationDate(visualizationText(visualizationField(row, label))) {
			return false
		}
	}
	return len(rows) > 0
}

const (
	visualizationChecked  = "checked against source"
	visualizationPrepared = "prepared by the agent"
)

// checkAgentRows compares the figures the agent worked out with the results it names
// (item 35d, the operator's ruling of 2026-12-07): each row's label must occur in the
// source rows, and its figure is reproduced when a plain count or sum by that label over
// them gives it. A view whose every figure was reproduced is marked checked against
// source; any other is marked prepared by the agent, and a figure the source gives
// differently is kept beside the row. Nothing here refuses the view.
func (v *Visualization) checkAgentRows(s *session.Session, args map[string]any, data *visualizationData, label, measure string) error {
	data.Mark = visualizationPrepared
	ids := visualizationIDs(args["source_ids"])
	if len(ids) == 0 || label == "" || measure == "" || len(data.Fields) < 2 {
		return nil
	}
	var zone *time.Location
	if data.TimeZone != "" {
		zone, _ = loadVisualizationZone(data.TimeZone)
	}
	bucket := visualizationArg(args, "bucket")
	type tally struct {
		count   int64
		sum     big.Rat
		summed  bool
		matched bool
	}
	tallies := map[string]*tally{}
	for _, id := range ids {
		source, err := v.read(s, id)
		if err != nil {
			continue
		}
		rows, err := visualizationRowsAt(source.Body, visualizationArg(args, "source_rows_path"), "source_rows_path")
		if err != nil {
			continue
		}
		for _, row := range rows[:min(len(rows), visualizationScanRows)] {
			key := visualizationText(visualizationField(row, label))
			if bucket == "day" {
				if day, ok := visualizationDay(key, cmp.Or(zone, time.UTC)); ok {
					key = day
				}
			}
			if key == "" {
				continue
			}
			entry := tallies[key]
			if entry == nil {
				entry = &tally{}
				tallies[key] = entry
			}
			entry.count++
			if cell := visualizationCellValue(visualizationField(row, measure)); cell != nil && cell.Number {
				if amount, ok := new(big.Rat).SetString(cell.Text); ok {
					entry.sum.Add(&entry.sum, amount)
					entry.summed = true
				}
			}
		}
	}
	all := len(data.Rows) > 0
	figures := make([]string, len(data.Rows))
	differs := false
	for index, row := range data.Rows {
		if row[0] == nil || row[1] == nil {
			all = false
			continue
		}
		entry := tallies[row[0].Text]
		agent, ok := new(big.Rat).SetString(row[1].Text)
		if entry == nil || !ok {
			all = false
			continue
		}
		count := new(big.Rat).SetInt64(entry.count)
		if agent.Cmp(count) == 0 || entry.summed && agent.Cmp(&entry.sum) == 0 {
			continue
		}
		all = false
		differs = true
		if entry.summed {
			figures[index] = entry.sum.FloatString(min(324, decimalPlaces(row[1].Text)))
		} else {
			figures[index] = count.FloatString(0)
		}
	}
	if all {
		data.Mark = visualizationChecked
	}
	if differs {
		data.SourceFigures = figures
	}
	return nil
}
