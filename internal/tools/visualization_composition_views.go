package tools

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"harness/internal/session"
)

func (c *visualizationComposer) component(kind string, component visualizationComponent) *visualizationSlot {
	slot := &visualizationSlot{Kind: kind, Status: "missing"}
	hint := func(text string) *visualizationSlot {
		slot.Hint = "component " + component.ID + ": " + text
		return slot
	}
	switch kind {
	case "caption":
		if component.ResultID != "" || len(component.Options) != 0 || len(component.Text) > 512 || strings.TrimSpace(component.Text) == "" {
			return hint("provide caption text up to 512 bytes")
		}
		slot.Status, slot.Text = "interpretation", component.Text
		return slot
	case "source":
		if component.Text != "" || len(component.Options) != 0 {
			return hint("use result_id to refer to an authorized source")
		}
		source, err := c.source(component.ResultID)
		if err != nil {
			return hint("result_id is unavailable; use a retained result from this chat or read the source again")
		}
		slot.Inputs, slot.Status = []string{component.ResultID}, "checked"
		if !source.snapshot.Complete {
			slot.Status, slot.Hint = "partial", "Source coverage is partial."
		}
		return slot
	}
	if component.Text != "" || len(component.Options) == 0 {
		return hint("provide options with the ordinary visualization arguments")
	}
	args := maps.Clone(component.Options)
	for _, key := range structuredKeys(args) {
		if c.componentOptions[key] == nil || slices.Contains([]string{"composition", "column_labels"}, key) {
			return hint(fmt.Sprintf("options.%s is not a supported component argument", key))
		}
	}
	if component.ResultID != "" {
		if args["result_id"] != nil || args["result_ids"] != nil {
			return hint("supply result_id either on the component or in options")
		}
		args["result_id"] = component.ResultID
	}
	view := visualizationArg(args, "view")
	switch kind {
	case "chart":
		if !slices.Contains([]string{"bar", "line", "pie", "comparison"}, view) {
			return hint("options.view for ab-chart must be bar, line, pie or comparison")
		}
	case "table":
		if !slices.Contains([]string{"table", "grouped", "before_after"}, view) {
			return hint("options.view for ab-table must be table, grouped or before_after")
		}
	case "timeline":
		if view != "timeline" {
			return hint("options.view for ab-timeline must be timeline")
		}
	}
	ids := append(visualizationIDs(args["result_ids"]), visualizationIDs(args["source_ids"])...)
	for _, field := range []string{"baseline_result_id", "result_id"} {
		if id := visualizationArg(args, field); id != "" {
			ids = append(ids, id)
		}
	}
	complete := true
	for _, id := range ids {
		if slices.Contains(slot.Inputs, id) {
			continue
		}
		source, err := c.source(id)
		if err != nil {
			return hint("a result_id is unavailable; use a retained result from this chat or read the source again")
		}
		slot.Inputs = append(slot.Inputs, id)
		complete = complete && source.snapshot.Complete
	}
	snapshotTool := NewVisualization(func(_ *session.Session, id string) (string, bool) {
		source, found := c.sources[id]
		return source.raw, found && source.snapshot != nil
	})
	data, err := snapshotTool.build(c.owner, args)
	if err != nil {
		return hint(visualizationRefusal(err, args).Error())
	}
	slot.View, slot.Mappings, slot.Status = data, args, "checked"
	delete(slot.Mappings, "sample_rows")
	switch {
	case data.Sample:
		slot.Status = "illustrative"
	case data.UserFigures:
		slot.Status = "user"
	case data.agentRows && data.Mark != visualizationChecked:
		slot.Status = "interpretation"
	case data.Partial || !complete:
		slot.Status, slot.Hint = "partial", "Source coverage is partial."
	}
	return slot
}

func (c *visualizationComposer) fallback() (*visualizationData, error) {
	data := &visualizationData{
		View:   "table",
		Fields: []string{"Section", "Field", "Value", "Unit", "Source", "Status"},
		Rows:   make([][]*visualizationCell, 0),
	}
	used := 0
	plain := func(text string) *visualizationCell { return &visualizationCell{Text: text} }
	var addError error
	add := func(section, field string, value *visualizationCell, unit, source, status string) {
		if addError != nil {
			return
		}
		if data.Loaded >= 2048 {
			addError = fmt.Errorf("composition fallback exceeds 2048 rows; use fewer components or narrower results")
			return
		}
		row := []*visualizationCell{plain(section), plain(field), value, plain(unit), plain(source), plain(status)}
		previous := data.Loaded
		data.retainRow(row, &used)
		if data.Loaded == previous {
			addError = fmt.Errorf("composition fallback exceeds the retained byte bound; use fewer components or narrower results")
		}
	}
	var visit func([]*visualizationLayoutNode)
	visit = func(nodes []*visualizationLayoutNode) {
		for _, node := range nodes {
			if text := strings.TrimSpace(node.Text); text != "" {
				add("", "", plain(text), "", "", "Agent interpretation")
			}
			slot := c.result.Slots[node.Ref]
			if slot == nil {
				visit(node.Children)
				continue
			}
			source := strings.Join(slot.Inputs, ", ")
			status := visualizationSlotStatus(slot.Status)
			if slot.Hint != "" {
				status += " · " + slot.Hint
			}
			if slot.Status == "missing" || slot.Status == "partial" {
				data.Partial = true
			}
			switch {
			case slot.View != nil:
				for k, rows := range [][][]*visualizationCell{slot.View.Rows, slot.View.MoreRows, slot.View.DetailRows} {
					fields := slot.View.Fields
					if k == 2 {
						fields = slot.View.DetailFields
					}
					for _, row := range rows {
						for index, value := range row {
							if index < len(fields) {
								unit := ""
								if value != nil && value.Number {
									unit = slot.View.Unit
								}
								add(node.Ref, fields[index], value, unit, source, status)
							}
						}
					}
				}
				for _, value := range slot.View.SourceFigures {
					if value != "" {
						add(node.Ref, "From source", &visualizationCell{Text: value, Number: true}, slot.View.Unit, source, "Source differs from proposal")
					}
				}
			case slot.Kind == "caption" && slot.Text != "":
				add(node.Ref, "", plain(slot.Text), "", source, status)
			default:
				add(node.Ref, slot.Field, slot.Value, slot.Unit, source, status)
				if slot.Proposed != nil {
					add(node.Ref, slot.Field, slot.Proposed, slot.Unit, "", "Agent proposal")
				}
			}
		}
	}
	visit(c.result.Layout)
	return data, addError
}

func visualizationSlotStatus(status string) string {
	switch status {
	case "checked":
		return "Checked against source"
	case "partial":
		return "Partial source"
	case "user":
		return "User figures"
	case "illustrative":
		return "Illustrative figures"
	case "missing":
		return "Missing or unverified"
	default:
		return "Agent interpretation"
	}
}
