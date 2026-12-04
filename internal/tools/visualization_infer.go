package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

func visualizationRowsAt(body any, path, argument string) ([]any, error) {
	if path != "" {
		value, ok := visualizationField(body, path).([]any)
		if !ok {
			return nil, fmt.Errorf("%s %q does not select a row array", argument, path)
		}
		return value, nil
	}
	if rows, ok := body.([]any); ok {
		return rows, nil
	}
	object, _ := body.(map[string]any)
	var names []string
	for name, value := range object {
		if values, ok := value.([]any); ok && (len(values) == 0 || slices.ContainsFunc(values, func(row any) bool {
			_, object := row.(map[string]any)
			return object
		})) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	switch len(names) {
	case 0:
		return nil, fmt.Errorf("%s needs a row array", argument)
	case 1:
		return object[names[0]].([]any), nil
	default:
		return nil, fmt.Errorf("choose %s: %s", argument, strings.Join(names, ", "))
	}
}

type visualField struct {
	name                        string
	present, number, text, date int
}

func visualFields(rows []any) []visualField {
	stats := make(map[string]*visualField)
	for _, value := range rows {
		row, _ := value.(map[string]any)
		for name, cell := range row {
			if name == "" || len(name) > 160 {
				continue
			}
			field := stats[name]
			if field == nil {
				field = &visualField{name: name}
				stats[name] = field
			}
			if cell == nil {
				continue
			}
			field.present++
			switch cell := cell.(type) {
			case json.Number:
				field.number++
			case string:
				if cell != "" {
					field.text++
					if len(cell) >= 10 && visualizationDate(cell) {
						field.date++
					}
				}
			}
		}
	}
	fields := make([]visualField, 0, len(stats))
	for _, field := range stats {
		fields = append(fields, *field)
	}
	slices.SortFunc(fields, func(a, b visualField) int { return strings.Compare(a.name, b.name) })
	return fields
}

func visualWords(name string) []string {
	var words []string
	var word strings.Builder
	var prev rune
	for _, letter := range name {
		if !unicode.IsLetter(letter) && !unicode.IsDigit(letter) || unicode.IsLower(prev) && unicode.IsUpper(letter) {
			if word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
			}
		}
		if unicode.IsLetter(letter) || unicode.IsDigit(letter) {
			word.WriteRune(unicode.ToLower(letter))
		}
		prev = letter
	}
	if word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}

func visualNamed(name string, values ...string) bool {
	words := visualWords(name)
	for _, word := range words {
		if slices.Contains(values, word) {
			return true
		}
	}
	return false
}

func identifierField(name string) bool {
	return visualNamed(name, "id", "identifier", "uuid", "guid", "sku", "key", "code", "index", "serial", "zipcode", "postal")
}

func chooseVisualField(rows []any, fields []visualField, argument, override, role string, exclude ...string) (string, error) {
	if override != "" {
		for _, row := range rows {
			if _, present := visualizationLookup(row, override); present {
				return override, nil
			}
		}
		return "", fmt.Errorf("%s %q is not present in the selected rows", argument, override)
	}
	var candidates, preferred []string
	for _, field := range fields {
		if slices.Contains(exclude, field.name) || field.present == 0 || identifierField(field.name) {
			continue
		}
		match, strong := false, false
		switch role {
		case "measure":
			match = field.number == field.present
		case "time":
			match = field.date == field.present
		case "event":
			match = field.text == field.present && field.date != field.present
			strong = visualNamed(field.name, "event", "action", "activity", "description", "message", "incident", "milestone")
		case "category":
			match = field.text == field.present
			strong = visualNamed(field.name, "category", "label", "group", "name", "period", "date", "day", "month", "department", "region", "type", "segment")
		}
		if match {
			candidates = append(candidates, field.name)
			if strong {
				preferred = append(preferred, field.name)
			}
		}
	}
	if len(preferred) > 0 {
		candidates = preferred
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("choose %s: no %s field could be inferred", argument, role)
	}
	return "", fmt.Errorf("choose %s: %s", argument, visualChoices(candidates))
}

func comparableFields(fields []visualField) (string, string) {
	var planned, actual []string
	for _, field := range fields {
		if field.number == 0 || field.number != field.present || identifierField(field.name) {
			continue
		}
		if visualNamed(field.name, "planned", "plan", "budget", "target", "forecast", "expected") {
			planned = append(planned, field.name)
		}
		if visualNamed(field.name, "actual", "observed", "realized") {
			actual = append(actual, field.name)
		}
	}
	if len(planned) == 1 && len(actual) == 1 && planned[0] != actual[0] {
		return planned[0], actual[0]
	}
	return "", ""
}

func visualizationColumns(rows []any, fields []visualField, override []string) ([]string, error) {
	if len(override) > 0 {
		for _, field := range override {
			if _, err := chooseVisualField(rows, nil, "fields", field, ""); err != nil {
				return nil, err
			}
		}
		return override, nil
	}
	if len(fields) > 8 {
		return nil, fmt.Errorf("choose up to eight fields: %s", visualFieldNames(fields))
	}
	result := make([]string, 0, len(fields))
	for _, field := range fields {
		result = append(result, field.name)
	}
	return result, nil
}

func visualFieldNames(fields []visualField) string {
	names := make([]string, len(fields))
	for index, field := range fields {
		names[index] = field.name
	}
	return visualChoices(names)
}

func visualChoices(names []string) string {
	const displayLimit = 12
	if len(names) <= displayLimit {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:displayLimit], ", ") + fmt.Sprintf(" and %d more", len(names)-displayLimit)
}
