package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"harness/internal/session"
)

const (
	visualizationCompositionSlots   = 16
	visualizationCompositionSources = 8
	visualizationCompositionBytes   = visualizationResultBytes
)

const visualizationCompositionReference = `Optional version 1 composition: {version:1,html,bindings:[{id,result_id,field,rows?,row?,unit?,type?,proposed?}],components:[{id,result_id?,options?,text?}]}. Example: with a retained forecast result use binding {id:"today.high",result_id:"forecast",rows:"body.daily[]",row:0,field:"high",unit:"units.temperature",type:"number"}, component {id:"hourly",result_id:"forecast",options:{view:"line",rows_path:"hourly",label:"time",value:"temperature"}}, and html '<section layout="columns"><h2>Today</h2><ab-value ref="today.high"></ab-value><ab-chart ref="hourly"></ab-chart></section>'. Set the ordinary view and source arguments for the safe fallback. Use retained compute results for calculated values. Rows paths match aggregate inspect; row is zero-based. Unit names a source field. Types are number, string, boolean, date. Chart, table and timeline slots take ordinary visualization options; source slots take result_id and caption slots take text. Use section, article, div, header, footer, figure, figcaption, h2–h4, p, ul, ol, li, strong, em, span, br (write <br/>), and ab-value/chart/table/timeline/source/caption with ref. Use layout="stack|row|columns", span="2|3|4" or space="compact|normal|wide". Escape text and close tags. Up to 16 slots, 8 sources and 8 KiB of HTML. Use prose by default.`

type visualizationCompositionRequest struct {
	Version    int                      `json:"version"`
	HTML       string                   `json:"html"`
	Bindings   []visualizationBinding   `json:"bindings,omitempty"`
	Components []visualizationComponent `json:"components,omitempty"`
}

type visualizationBinding struct {
	ID       string `json:"id"`
	ResultID string `json:"result_id"`
	Rows     string `json:"rows,omitempty"`
	Row      *int   `json:"row,omitempty"`
	Field    string `json:"field"`
	Unit     string `json:"unit,omitempty"`
	Type     string `json:"type,omitempty"`
	Proposed any    `json:"proposed,omitempty"`
}

type visualizationComponent struct {
	ID       string         `json:"id"`
	ResultID string         `json:"result_id,omitempty"`
	Text     string         `json:"text,omitempty"`
	Options  map[string]any `json:"options,omitempty"`
}

type visualizationRetainedSnapshot struct {
	ID              string              `json:"result_id"`
	Digest          string              `json:"sha256"`
	Label           string              `json:"label,omitempty"`
	Complete        bool                `json:"complete"`
	Input           string              `json:"input_id,omitempty"`
	Calculation     *structuredQuery    `json:"calculation,omitempty"`
	CalculationJSON string              `json:"calculation_json,omitempty"`
	Coverage        *structuredCoverage `json:"coverage,omitempty"`
}

type visualizationComposition struct {
	Version   int                                       `json:"version"`
	Layout    []*visualizationLayoutNode                `json:"layout"`
	Slots     map[string]*visualizationSlot             `json:"slots"`
	Snapshots map[string]*visualizationRetainedSnapshot `json:"snapshots"`
}

type visualizationSlot struct {
	Kind     string             `json:"kind"`
	Value    *visualizationCell `json:"value,omitempty"`
	Proposed *visualizationCell `json:"proposed,omitempty"`
	Type     string             `json:"type,omitempty"`
	Unit     string             `json:"unit,omitempty"`
	Rows     string             `json:"rows_path,omitempty"`
	Row      *int               `json:"row,omitempty"`
	Observed int                `json:"observed_rows,omitempty"`
	Field    string             `json:"field,omitempty"`
	UnitPath string             `json:"unit_field,omitempty"`
	Status   string             `json:"status"`
	Hint     string             `json:"hint,omitempty"`
	Text     string             `json:"text,omitempty"`
	Inputs   []string           `json:"inputs,omitempty"`
	View     *visualizationData `json:"view,omitempty"`
	Mappings map[string]any     `json:"mappings,omitempty"`
}

type visualizationCompositionSource struct {
	raw      string
	body     map[string]any
	snapshot *visualizationRetainedSnapshot
}

type visualizationComposer struct {
	ctx              context.Context
	tool             *Visualization
	owner            *session.Session
	sources          map[string]visualizationCompositionSource
	result           *visualizationComposition
	ordered          []string
	componentOptions map[string]any
}

func (v *Visualization) compose(ctx context.Context, owner *session.Session, input any) (*visualizationData, error) {
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > 16<<10 {
		return nil, fmt.Errorf("composition exceeds 16384 argument bytes; use fewer slots or a shorter layout")
	}
	var request visualizationCompositionRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&request); err != nil {
		return nil, fmt.Errorf("composition: %w", err)
	}
	if request.Version != 1 || len(request.Bindings)+len(request.Components) > visualizationCompositionSlots {
		return nil, fmt.Errorf("composition needs version 1 and at most %d declared slots", visualizationCompositionSlots)
	}
	layout, err := visualizationLayout(request.HTML)
	if err != nil {
		return nil, err
	}
	composition := &visualizationComposition{
		Version: 1, Layout: layout, Slots: make(map[string]*visualizationSlot),
		Snapshots: make(map[string]*visualizationRetainedSnapshot),
	}
	composer := visualizationComposer{
		ctx: ctx, owner: owner, tool: v, sources: make(map[string]visualizationCompositionSource), result: composition,
		componentOptions: v.Schema()["properties"].(map[string]any),
	}
	bindings := make(map[string]visualizationBinding)
	components := make(map[string]visualizationComponent)
	for _, binding := range request.Bindings {
		if !visualizationDesignID.MatchString(binding.ID) || bindings[binding.ID].ID != "" {
			return nil, fmt.Errorf("composition.bindings need unique IDs beginning with a letter")
		}
		bindings[binding.ID] = binding
	}
	for _, component := range request.Components {
		if !visualizationDesignID.MatchString(component.ID) || components[component.ID].ID != "" || bindings[component.ID].ID != "" {
			return nil, fmt.Errorf("composition.components need unique IDs beginning with a letter")
		}
		components[component.ID] = component
	}
	if err := composer.resolveLayout(layout, bindings, components); err != nil {
		return nil, err
	}
	if len(composer.ordered) == 0 {
		return nil, visualizationLayoutError{reason: "composition.html needs a declared data or caption slot"}
	}
	if len(composition.Slots) != len(bindings)+len(components) {
		return nil, fmt.Errorf("composition contains an unused binding or component; use its ref or remove it")
	}
	view, err := composer.fallback()
	if err != nil {
		return nil, err
	}
	for _, id := range structuredKeys(composition.Slots) {
		slot := composition.Slots[id]
		if slot.Status == "missing" && len(view.Diagnostics) < 6 {
			view.Diagnostics = append(view.Diagnostics, slot.Hint)
		}
	}
	allMissing := true
	for _, slot := range composition.Slots {
		allMissing = allMissing && slot.Status == "missing"
	}
	if allMissing {
		return nil, fmt.Errorf("%s", strings.Join(view.Diagnostics, " "))
	}
	view.Composition = composition
	encoded, err := json.Marshal(view)
	if err != nil || len(encoded) > visualizationCompositionBytes {
		return nil, fmt.Errorf("composition exceeds the retained visualization bound; use fewer components or narrower results")
	}
	return view, nil
}

func (c *visualizationComposer) resolveLayout(nodes []*visualizationLayoutNode, bindings map[string]visualizationBinding, components map[string]visualizationComponent) error {
	for _, node := range nodes {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if node.Ref == "" {
			if err := c.resolveLayout(node.Children, bindings, components); err != nil {
				return err
			}
			continue
		}
		kind := strings.TrimPrefix(node.Tag, "ab-")
		if prior := c.result.Slots[node.Ref]; prior != nil {
			if prior.Kind != kind {
				return visualizationLayoutError{reason: fmt.Sprintf("composition.html: use the same slot tag for %q", node.Ref)}
			}
		} else if binding, ok := bindings[node.Ref]; ok && kind == "value" {
			c.result.Slots[node.Ref] = c.bind(binding)
		} else if component, ok := components[node.Ref]; ok && kind != "value" {
			c.result.Slots[node.Ref] = c.component(kind, component)
		} else {
			return visualizationLayoutError{reason: fmt.Sprintf("composition.html: %s ref %q needs a matching declaration", node.Tag, node.Ref)}
		}
		c.ordered = append(c.ordered, node.Ref)
	}
	return nil
}

func (c *visualizationComposer) source(id string) (visualizationCompositionSource, error) {
	if prior, ok := c.sources[id]; ok {
		if prior.snapshot == nil {
			return prior, errVisualizationSource
		}
		return prior, nil
	}
	var source visualizationCompositionSource
	if id == "" || len(id) > 160 || c.owner == nil || c.tool.source == nil {
		return source, errVisualizationSource
	}
	if len(c.sources) == visualizationCompositionSources {
		return source, fmt.Errorf("use at most %d distinct result IDs", visualizationCompositionSources)
	}
	c.sources[id] = source
	raw, ok := c.tool.source(c.owner, id)
	if !ok {
		return source, errVisualizationSource
	}
	envelope, err := decodeStructuredSource(raw)
	if err != nil {
		return source, errVisualizationSource
	}
	status, _ := strconv.Atoi(fmt.Sprint(envelope["status"]))
	if status < 200 || status >= 300 {
		return source, errVisualizationSource
	}
	name, _ := envelope["source_label"].(string)
	snapshot := &visualizationRetainedSnapshot{
		ID: id, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(raw))), Label: name,
		Complete: retainedSourceComplete(envelope),
	}
	if envelope["kind"] == "source_backed" {
		var calculation struct {
			Source   string              `json:"source_id"`
			Plan     *structuredQuery    `json:"calculation"`
			Coverage *structuredCoverage `json:"coverage"`
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&calculation) == nil && calculation.Plan != nil && calculation.Coverage != nil {
			snapshot.Input, snapshot.Calculation, snapshot.Coverage = calculation.Source, calculation.Plan, calculation.Coverage
			encodedPlan, _ := json.Marshal(calculation.Plan)
			snapshot.CalculationJSON = string(encodedPlan)
			snapshot.Complete = snapshot.Complete && snapshot.Coverage.SourceComplete &&
				snapshot.Coverage.MissingDay == 0 && snapshot.Coverage.MissingFilter == 0
		}
	}
	source = visualizationCompositionSource{raw: raw, body: envelope, snapshot: snapshot}
	c.sources[id], c.result.Snapshots[id] = source, snapshot
	return source, nil
}

func (c *visualizationComposer) bind(binding visualizationBinding) *visualizationSlot {
	slot := &visualizationSlot{
		Kind: "value", Status: "missing", Field: binding.Field, Row: binding.Row, Rows: binding.Rows, UnitPath: binding.Unit,
	}
	hint := func(format string, args ...any) *visualizationSlot {
		slot.Status = "missing"
		slot.Hint = fmt.Sprintf("binding %s: ", binding.ID) + fmt.Sprintf(format, args...)
		return slot
	}
	if binding.Field == "" || len(binding.Field) > 160 || len(binding.Unit) > 160 ||
		binding.Row == nil && binding.Rows != "" || binding.Row != nil && (*binding.Row < 0 || *binding.Row >= visualizationScanRows) {
		return hint("provide a field and, for an array, a zero-based row with an optional rows path")
	}
	if !slices.Contains([]string{"", "number", "string", "boolean", "date"}, binding.Type) {
		return hint("type must be number, string, boolean or date")
	}
	source, err := c.source(binding.ResultID)
	if err != nil {
		return hint("result_id is unavailable; use a retained result from this chat or read the source again")
	}
	slot.Inputs = []string{binding.ResultID}
	value := source.body["body"]
	if binding.Row != nil {
		paths := structuredPaths(source.body)
		slot.Rows, err = resolveStructuredRows(binding.Rows, paths)
		if err != nil || slot.Rows == "" {
			return hint("choose rows from the retained result's array paths: %v", paths)
		}
		rows := walkRows(source.body, strings.Split(slot.Rows, "."))
		slot.Observed = len(rows)
		if *binding.Row >= len(rows) {
			return hint("row %d is missing from rows %q (observed %d)", *binding.Row, slot.Rows, len(rows))
		}
		value = rows[*binding.Row]
	}
	record, _ := value.(map[string]any)
	actual, _ := structuredField(record, binding.Field)
	slot.Value, slot.Type = visualizationBoundCell(actual, binding.Type)
	if slot.Value == nil {
		if binding.Type == "date" && actual != nil {
			return hint("field %q needs an ISO date or timestamp", binding.Field)
		}
		fields := visualRowFieldNames([]any{value}, 12)
		return hint("field %q has no requested scalar value; available fields: %v", binding.Field, fields)
	}
	if binding.Unit != "" {
		unit, found := structuredField(record, binding.Unit)
		if !found {
			unit, found = visualizationLookup(source.body["body"], binding.Unit)
		}
		text, ok := unit.(string)
		if !found || !ok || strings.TrimSpace(text) == "" || len(text) > 160 {
			return hint("unit field %q needs a source text value", binding.Unit)
		}
		slot.Unit = text
	} else {
		slot.Unit, _ = record[binding.Field+"_unit"].(string)
		if slot.Unit == "" {
			slot.Unit = visualDimension(source.body["body"], []any{value}, "", "unit", "units", "currency")
		}
	}
	if unit, _ := record[binding.Field+"_unit"].(string); unit != "" && unit != slot.Unit {
		slot.Unit = unit
		return hint("unit field %q differs from the calculated unit; omit unit or use %q", binding.Unit, binding.Field+"_unit")
	}
	slot.Status = "checked"
	if missing := visualizationCount(record[binding.Field+"_missing"]); source.snapshot.Calculation != nil && missing != nil && *missing > 0 {
		slot.Status = "partial"
		slot.Hint = fmt.Sprintf("%d calculation inputs had no value for this field.", *missing)
	} else if !source.snapshot.Complete {
		slot.Status = "partial"
		slot.Hint = "Source coverage is partial."
	}
	if binding.Proposed != nil {
		proposed, _ := visualizationBoundCell(binding.Proposed, "")
		if proposed == nil {
			return hint("proposed must be a scalar of at most 512 bytes")
		}
		if equal, compatible := structuredCompare(actual, binding.Proposed); !compatible || equal != 0 {
			slot.Proposed = proposed
		}
	}
	return slot
}

func visualizationBoundCell(value any, expected string) (*visualizationCell, string) {
	kind := structuredType(value)
	if expected == "date" {
		text, ok := value.(string)
		if !ok || !visualizationDate(text) {
			return nil, ""
		}
		return &visualizationCell{Text: text, Kind: "date"}, "date"
	}
	if (expected != "" && expected != kind) || !slices.Contains([]string{"string", "number", "boolean"}, kind) {
		return nil, ""
	}
	text := fmt.Sprint(value)
	if len(text) > 512 {
		return nil, ""
	}
	return &visualizationCell{Text: text, Number: kind == "number", Kind: kind}, kind
}
