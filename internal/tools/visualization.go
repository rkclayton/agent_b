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
	return `Show the user an HTML answer in the chat, drawn in the app's look.
The page is dark. CSS colours include var(--ink), --soft, --mute, --signal, --trace, --alarm and --blue.
The current surfaces are var(--bezel), var(--well) and var(--hair) for borders.
Write ordinary HTML: headings, paragraphs, lists, tables, your own <style>, inline styles and inline SVG all apply. Inline scripts run, with no network; forms and outside scripts, images or fonts are removed; links open on the user's click. The app fills four elements:
<ab-chart kind="bar|line|pie" rows="RESULT_ID" x="FIELD" y="FIELD[,FIELD]"></ab-chart> charts rows of an earlier JSON result; without rows, write one "label: number" per line inside.
<ab-table rows="RESULT_ID" cols="FIELD,FIELD"></ab-table>
<ab-steps from="todo"></ab-steps> shows this chat's tasks; or write lines "done: …", "now: …", "next: …".
<ab-diagram>A -> B : label</ab-diagram>, one arrow per line.
Add path="a.b" when the rows sit under a key.`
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
		if len(arrays) != 1 {
			return frame.Table{}, fmt.Errorf("%s holds %d lists · name one with path: %s", id, len(arrays), strings.Join(arrays[:min(len(arrays), 6)], ", "))
		}
		value = object[arrays[0]]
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
