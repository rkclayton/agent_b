package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"harness/internal/frame"
	"harness/internal/session"
)

// VisualizationSourceBytes bounds one retained JSON result the elements read rows from.
const VisualizationSourceBytes = 256 << 10

// visualizationScanRows bounds the rows read from one result.
const visualizationScanRows = 16384

var errVisualizationSource = errors.New("is not a JSON result of this chat")

// Visualization shows the agent's HTML in the chat as a sealed frame; four elements are
// filled by the app from rows it already holds (item 38k).
type Visualization struct {
	source func(*session.Session, string) (string, bool)
}

func NewVisualization(source func(*session.Session, string) (string, bool)) *Visualization {
	return &Visualization{source: source}
}

func (*Visualization) Name() string { return "visualization" }

func (*Visualization) Description() string {
	return `Show HTML in a dark chat frame. Use HTML, CSS, SVG and scripts without network access. Links open on click.
Theme colours: --ink, --soft, --mute, --signal, --trace, --alarm, --blue, --bezel, --well, --hair.
<ab-chart kind="bar|line|pie" rows="RESULT_ID" x="FIELD" y="FIELD[,FIELD]"></ab-chart>
<ab-table rows="RESULT_ID" cols="FIELD,FIELD"></ab-table>
Use earlier JSON result IDs and path="a.b" for nested rows. Use HTML <table> for inline records and put inline numbers inside charts:
<ab-chart kind="bar">Maine Coon: 24
Ragdoll: 18</ab-chart>
<ab-chart kind="line">Coffee: 14 Bugs: 3
Coffee: 19 Bugs: 6</ab-chart>
Use short chart labels and tables for long labels.
<ab-steps from="todo"></ab-steps> or write lines "done: …", "now: …", "next: …".
<ab-diagram>A -> B : label</ab-diagram> takes one arrow per line. <ab-icon name="server"/> draws a bundled diagram symbol. The image tool's symbols option lists the names.`
}

func (*Visualization) Schema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"html"}, "properties": map[string]any{
		"html": map[string]any{"type": "string", "description": fmt.Sprintf("The HTML to show, up to %d bytes.", frame.SourceLimit)},
	}}
}

func (v *Visualization) Call(ctx context.Context, s *session.Session, args map[string]any) (string, error) {
	result := v.CallDetailed(ctx, s, args)
	return result.Content, result.Err
}

func (v *Visualization) CallDetailed(_ context.Context, s *session.Session, args map[string]any) CallDetail {
	source, _ := args["html"].(string)
	built, err := frame.Build(source, frame.Source{
		Rows: func(id, path string) (frame.Table, error) { return v.rows(s, id, path) },
		Tasks: func() []frame.Task {
			if s == nil {
				return nil
			}
			var tasks []frame.Task
			for _, item := range s.TaskItems() {
				tasks = append(tasks, frame.Task{Text: item.Text, Status: item.Status})
			}
			return tasks
		},
	})
	if err != nil {
		return CallDetail{Err: failuref(FailureInvalidArgs, "invalid argument: html: %s", err.Error())}
	}
	content := "Shown in the chat."
	if len(built.Errors) > 0 {
		content += fmt.Sprintf(" %d not drawn: %s.", len(built.Errors), strings.Join(built.Errors, "; "))
	}
	return CallDetail{Content: content, Metadata: map[string]any{"visualization": built.Record()}}
}

type visualizationSource struct {
	Status     int    `json:"status"`
	SourceLink string `json:"source_link"`
	Body       any    `json:"body"`
	Cursor     struct {
		Offset int  `json:"offset"`
		More   bool `json:"more"`
	} `json:"cursor"`
	Coverage any `json:"coverage"` // a receipt's words, or a calculation's record
}

func (v *Visualization) read(s *session.Session, id string) (visualizationSource, error) {
	var source visualizationSource
	if v.source == nil || s == nil || id == "" || len(id) > 160 {
		return source, errVisualizationSource
	}
	content, ok := v.source(s, id)
	if !ok || len(content) > VisualizationSourceBytes+4096 {
		return source, errVisualizationSource
	}
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	if err := decoder.Decode(&source); err != nil || source.Status < 200 || source.Status >= 300 {
		return source, errVisualizationSource
	}
	if source.Body == nil {
		// a batch receipt or an exact count is its own body (item 349 check 3)
		whole := json.NewDecoder(strings.NewReader(content))
		whole.UseNumber()
		_ = whole.Decode(&source.Body)
	}
	return source, nil
}

func (v *Visualization) ExportSource(s *session.Session) frame.Source {
	return frame.Source{Rows: func(id, path string) (frame.Table, error) { return v.rows(s, id, path) }}
}

// rows finds the row array of one result: at path, or the body itself, or the body's
// only array.
func (v *Visualization) rows(s *session.Session, id, path string) (frame.Table, error) {
	source, err := v.read(s, id)
	if err != nil {
		return frame.Table{}, fmt.Errorf("%s %w", id, err)
	}
	value := source.Body
	if path != "" {
		found, ok := visualizationLookup(source.Body, path)
		if !ok {
			return frame.Table{}, fmt.Errorf("%s has nothing at %q", id, path)
		}
		value = found
	} else if object, ok := value.(map[string]any); ok {
		var arrays []string
		for key, item := range object {
			if _, ok := item.([]any); ok {
				arrays = append(arrays, key)
			}
		}
		sort.Strings(arrays)
		switch {
		case len(arrays) == 1:
			value = object[arrays[0]]
		case len(arrays) == 2 && paginatedRecords(object) != nil:
			value = object["data"]
		default:
			return frame.Table{}, fmt.Errorf("%s holds %d lists · name one with path: %s", id, len(arrays), strings.Join(arrays[:min(len(arrays), 6)], ", "))
		}
	}
	list, ok := value.([]any)
	if !ok {
		return frame.Table{}, fmt.Errorf("%s has no list of rows there", id)
	}
	table := frame.Table{Total: len(list), Partial: source.Cursor.More || source.Cursor.Offset > 1 || partialCoverage(source.Coverage)}
	seen := map[string]bool{}
	for _, item := range list[:min(len(list), visualizationScanRows)] {
		row, ok := item.(map[string]any)
		if !ok {
			return frame.Table{}, fmt.Errorf("%s rows are not records with named fields", id)
		}
		keys := make([]string, 0, len(row))
		for key := range row {
			if !seen[key] {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			seen[key] = true
			table.Fields = append(table.Fields, key)
		}
		table.Rows = append(table.Rows, row)
	}
	return table, nil
}

// visualizationLookup follows a dotted path through objects and array indexes.
func visualizationLookup(object any, path string) (any, bool) {
	current := object
	for _, part := range strings.Split(strings.TrimPrefix(path, "body."), ".") {
		switch value := current.(type) {
		case map[string]any:
			next, ok := value[part]
			if !ok {
				return nil, false
			}
			current = next
		case []any:
			var index int
			if _, err := fmt.Sscanf(part, "%d", &index); err != nil || index < 0 || index >= len(value) {
				return nil, false
			}
			current = value[index]
		default:
			return nil, false
		}
	}
	return current, true
}

func partialCoverage(coverage any) bool {
	switch value := coverage.(type) {
	case string:
		return strings.HasPrefix(value, "PARTIAL")
	case map[string]any:
		return value["source_complete"] == false
	}
	return false
}
