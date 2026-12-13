package tools

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// errVisualizationSource marks a refusal about the source itself (absent, not JSON), which
// is not an argument the model can correct by naming another field.
var errVisualizationSource = errors.New("visualization source is unavailable in this chat")

// visualFieldError is a named field or path that the selected rows do not hold. It says
// what they do hold, so the next call can be right (item 35d).
type visualFieldError struct {
	argument, name string
	rows           int
	fields         []string
	path           string
}

func (e *visualFieldError) Error() string {
	where := "the body's row array"
	if e.path != "" {
		where = fmt.Sprintf("rows_path %q", e.path)
	}
	held := "no named fields"
	if len(e.fields) > 0 {
		held = "fields " + strings.Join(e.fields, ", ")
	}
	return fmt.Sprintf("%s %q is not a field of the selected rows; %s selected %d rows with %s", e.argument, e.name, where, e.rows, held)
}

// missingVisualField builds the refusal for a field the rows do not hold.
func missingVisualField(rows []any, argument, name string) error {
	return &visualFieldError{argument: argument, name: name, rows: len(rows), fields: visualRowFieldNames(rows, 20)}
}

// visualRowFieldNames lists the field names the rows hold, one level of nesting as dotted
// paths, at most limit of them and a count of the rest.
func visualRowFieldNames(rows []any, limit int) []string {
	seen := map[string]bool{}
	for _, value := range rows[:min(len(rows), visualizationScanRows)] {
		row, _ := value.(map[string]any)
		for name, cell := range row {
			if name == "" || len(name) > 160 {
				continue
			}
			if nested, ok := cell.(map[string]any); ok {
				for inner := range nested {
					if inner != "" && len(inner) <= 160 {
						seen[name+"."+inner] = true
					}
				}
				continue
			}
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) > limit {
		return append(names[:limit:limit], fmt.Sprintf("and %d more", len(names)-limit))
	}
	return names
}

// visualizationRefusal is what the model reads for a call that drew nothing. Every
// refusal but a missing source is about the call's arguments, and says so first, so it is
// counted as invalid_args and not as a fault of the tool (item 35d).
func visualizationRefusal(err error, args map[string]any) error {
	if errors.Is(err, errVisualizationSource) {
		return fmt.Errorf("%w; use a retained result_id from this chat or read the original JSON again", err)
	}
	var field *visualFieldError
	if errors.As(err, &field) && field.path == "" {
		field.path = visualizationArg(args, "rows_path")
	}
	return fmt.Errorf("invalid argument: %w", err)
}
