package tools

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

const visualizationResultBytes = 112 << 10

func retainVisualCells(rows *[][]*visualizationCell, cells []*visualizationCell, used *int) bool {
	encoded, err := json.Marshal(cells)
	if err != nil || *used+len(encoded)+1 > visualizationResultBytes {
		return false
	}
	*used += len(encoded) + 1
	*rows = append(*rows, cells)
	return true
}

func (data *visualizationData) retainRow(cells []*visualizationCell, used *int) {
	if data.Loaded >= visualizationRows {
		if !retainVisualCells(&data.MoreRows, cells, used) {
			data.Partial = true
			return
		}
	} else if !retainVisualCells(&data.Rows, cells, used) {
		data.Partial = true
		return
	}
	data.Loaded++
}

func applyVisualizationMetadata(data *visualizationData, source visualizationSource, args map[string]any) error {
	arg := func(name string) string { return visualizationArg(args, name) }
	data.Unit = visualDimension(source.Body, nil, arg("unit"), "unit", "units", "currency")
	if path := arg("as_of"); path != "" {
		data.AsOf = visualizationText(visualizationField(source.Body, path))
	}
	data.Expected = visualizationCount(visualizationField(source.Body, arg("expected")))
	data.Reported = visualizationCount(visualizationField(source.Body, arg("reported")))
	data.SourceLink = visualizationLink(visualizationField(source.Body, arg("source_link")))
	if data.SourceLink == "" {
		data.SourceLink = source.SourceLink
	}
	if data.Expected != nil && data.Reported != nil && *data.Reported < *data.Expected {
		data.Partial = true
	}
	data.TimeZone = arg("timezone")
	if data.TimeZone != "" {
		if _, err := loadVisualizationZone(data.TimeZone); err != nil {
			return fmt.Errorf("timezone %q is not a recognized IANA zone", data.TimeZone)
		}
	}
	return nil
}

func loadVisualizationZone(value string) (*time.Location, error) {
	if value == "Local" {
		return nil, fmt.Errorf("use an IANA zone")
	}
	return time.LoadLocation(value)
}

func parseVisualizationTime(value string) (time.Time, string) {
	if date, err := time.Parse(time.DateOnly, value); err == nil {
		return date, "date"
	}
	if date, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return date, "instant"
	}
	if date, err := time.Parse(time.DateTime, strings.Replace(value, "T", " ", 1)); err == nil {
		return date, "local"
	}
	if date, err := time.Parse("2006-01-02T15:04", value); err == nil {
		return date, "local"
	}
	return time.Time{}, ""
}

func visualizationDate(value string) bool {
	_, kind := parseVisualizationTime(value)
	return kind != ""
}

type visualTimeRow struct {
	row   any
	start int64
	end   *int64
}

func visualizationTimes(rows []any, label, end string, source any) ([]any, []visualTimeRow, string, error) {
	zone := visualDimension(source, nil, "", "timezone", "time_zone")
	var location *time.Location
	if zone != "" {
		location, _ = loadVisualizationZone(zone)
	}
	kind := ""
	clock := func(row any, name string) (int64, error) {
		stamp, mode := parseVisualizationTime(visualizationText(visualizationField(row, name)))
		if mode == "" {
			return 0, fmt.Errorf("time field %q needs an ISO date or timestamp; for ordered labels such as W1 or Q3 use view line", name)
		}
		if mode == "local" && location != nil {
			y, m, d := stamp.Date()
			h, min, sec := stamp.Clock()
			instant := time.Date(y, m, d, h, min, sec, stamp.Nanosecond(), location)
			wall := stamp.Format(time.DateTime)
			_, offset := instant.Zone()
			_, priorOffset := instant.Add(-24 * time.Hour).Zone()
			_, laterOffset := instant.Add(24 * time.Hour).Zone()
			if instant.Format(time.DateTime) != wall ||
				(priorOffset != offset && instant.Add(time.Duration(offset-priorOffset)*time.Second).Format(time.DateTime) == wall) ||
				(laterOffset != offset && instant.Add(time.Duration(offset-laterOffset)*time.Second).Format(time.DateTime) == wall) {
				return 0, fmt.Errorf("time field %q crosses an ambiguous local time in %s; supply an explicit offset", name, zone)
			}
			stamp, mode = instant, "instant"
		}
		if kind == "" {
			kind = mode
		}
		if kind != mode {
			return 0, fmt.Errorf("time field %q mixes calendar dates, local times or instants; choose one basis or supply the source zone", name)
		}
		return stamp.UnixMilli(), nil
	}
	times := make([]visualTimeRow, 0, len(rows))
	for _, row := range rows {
		start, err := clock(row, label)
		if err != nil {
			return nil, nil, "", err
		}
		result := visualTimeRow{row: row, start: start}
		if end != "" && visualizationText(visualizationField(row, end)) != "" {
			finish, err := clock(row, end)
			if err != nil {
				return nil, nil, "", err
			}
			if finish < start {
				return nil, nil, "", fmt.Errorf("end %q precedes %q", end, label)
			}
			result.end = &finish
		}
		times = append(times, result)
	}
	sort.SliceStable(times, func(i, j int) bool { return times[i].start < times[j].start })
	for index, value := range times {
		rows[index] = value.row
	}
	return rows, times, kind, nil
}
