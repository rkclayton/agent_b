package capturing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"harness/internal/capture"
	"harness/internal/skills"
)

type routedFields struct {
	Values map[string]string              `json:"values"`
	Rows   map[string][]map[string]string `json:"rows,omitempty"`
}

type routeIssue struct {
	Class  string `json:"class"`
	Detail string `json:"detail"`
}

type captureRegion struct{ decimal, group, dateOrder string }

var defaultCaptureRegion = captureRegion{".", ",", "mdy"}
var printedNumber = regexp.MustCompile(`[-+−]?[0-9]+(?:[.,'  ][0-9]+| [0-9]{3}(?:[.,][0-9]+)?)*`)
var printedDate = regexp.MustCompile(`[0-9]{1,4}[-./][0-9]{1,2}[-./][0-9]{1,4}`)
var plainDecimal = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)

func validateRouteFields(kind *skills.CaptureKind, record capture.Record, values map[string]json.RawMessage, region captureRegion) (routedFields, []routeIssue) {
	out := routedFields{Values: map[string]string{}, Rows: map[string][]map[string]string{}}
	var issues []routeIssue
	printed := record.Text
	if printed == "" {
		var pages strings.Builder
		for _, page := range record.Pages {
			pages.WriteString(page.Text)
			pages.WriteByte('\n')
		}
		printed = pages.String()
	}
	for key := range values {
		if !slices.ContainsFunc(kind.Fields, func(field skills.CaptureField) bool { return key == field.Name }) {
			issues = append(issues, routeIssue{"invalid_answer", "The answer contains fields outside this kind."})
			break
		}
	}
	for _, field := range kind.Fields {
		raw := values[field.Name]
		if field.Repeated {
			rows, problems := routeRows(field, raw, printed, region)
			out.Rows[field.Name] = rows
			issues = append(issues, problems...)
			continue
		}
		value, issue := routeValue(field, raw, printed, region)
		if issue != nil {
			issues = append(issues, *issue)
		} else if value != "" {
			out.Values[field.Name] = value
		}
	}
	for _, rule := range kind.Sums {
		if issue := checkCaptureSum(out, rule); issue != nil {
			issues = append(issues, *issue)
		}
	}
	return out, issues
}

func routeRows(field skills.CaptureField, raw json.RawMessage, printed string, region captureRegion) ([]map[string]string, []routeIssue) {
	var inputs []json.RawMessage
	if len(raw) != 0 && json.Unmarshal(raw, &inputs) != nil || len(inputs) > 1000 {
		return nil, []routeIssue{{"invalid_answer", "Invalid repeated values for " + field.Name + "."}}
	}
	if field.Required && len(inputs) == 0 {
		return nil, []routeIssue{{"missing_field", "Missing " + field.Name + "."}}
	}
	rows := make([]map[string]string, 0, len(inputs))
	var issues []routeIssue
	for _, input := range inputs {
		columns, values := field.Fields, map[string]json.RawMessage{field.Name: input}
		if field.Type == "rows" {
			values = nil
			if json.Unmarshal(input, &values) != nil || len(values) == 0 || len(values) > len(columns) {
				return nil, []routeIssue{{"invalid_answer", "Invalid line in " + field.Name + "."}}
			}
			for key := range values {
				if !slices.ContainsFunc(columns, func(col skills.CaptureField) bool { return col.Name == key }) {
					return nil, []routeIssue{{"invalid_answer", "Unexpected column in " + field.Name + "."}}
				}
			}
		} else {
			columns = []skills.CaptureField{field}
		}
		row := map[string]string{}
		for _, col := range columns {
			value, issue := routeValue(col, values[col.Name], printed, region)
			if issue != nil {
				issues = append(issues, *issue)
			} else if value != "" {
				row[col.Name] = value
			}
		}
		rows = append(rows, row)
	}
	return rows, issues
}

func routeValue(field skills.CaptureField, raw json.RawMessage, printed string, region captureRegion) (string, *routeIssue) {
	var value string
	asString := json.Unmarshal(raw, &value) == nil
	if !asString && field.Type == "number" && plainDecimal.Match(raw) {
		value = string(raw)
	} else if !asString && len(raw) != 0 {
		return "", &routeIssue{"invalid_answer", "Invalid value for " + field.Name + "."}
	}
	value = strings.TrimSpace(value)
	if value == "" {
		if field.Required {
			return "", &routeIssue{"missing_field", "Missing " + field.Name + "."}
		}
		return "", nil
	}
	if len(value) > 4096 || strings.ContainsRune(value, 0) {
		return "", &routeIssue{"invalid_answer", "Invalid value for " + field.Name + "."}
	}
	switch field.Type {
	case "number":
		if asString {
			value = region.number(value)
		}
		if !plainDecimal.MatchString(value) {
			return "", &routeIssue{"invalid_number", "Could not read the number for " + field.Name + "."}
		}
	case "date":
		value = region.date(value)
		if value == "" {
			return "", &routeIssue{"invalid_date", "Could not read the date for " + field.Name + "."}
		}
	}
	if field.Check == "vin_check_digit" && !vinCheck(value) {
		return "", &routeIssue{"check_digit", "The VIN check digit does not match."}
	}
	if field.Source != "seen" && !printedValue(field.Type, value, printed, region) {
		return "", &routeIssue{"not_in_text", "Could not find " + field.Name + " in the photo text."}
	}
	return value, nil
}

func (r captureRegion) number(value string) string {
	value = strings.TrimFunc(value, func(char rune) bool {
		return unicode.IsSpace(char) || unicode.Is(unicode.Sc, char)
	})
	value = strings.NewReplacer("−", "-", " ", " ", " ", " ").Replace(value)
	sign := ""
	if strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		if value[0] == '-' {
			sign = "-"
		}
		value = value[1:]
	}
	whole, fraction, hasFraction := strings.Cut(value, r.decimal)
	group := strings.NewReplacer(" ", " ", " ", " ").Replace(r.group)
	if group != "" && strings.Contains(whole, group) {
		groups := strings.Split(whole, group)
		if len(groups[0]) == 0 || len(groups[0]) > 3 || slices.ContainsFunc(groups[1:], func(part string) bool { return len(part) != 3 }) {
			return ""
		}
		whole = strings.Join(groups, "")
	}
	if hasFraction {
		return sign + whole + "." + fraction
	}
	return sign + whole
}

func (r captureRegion) date(value string) string {
	value = strings.NewReplacer("/", "-", ".", "-").Replace(value)
	local := map[string]string{"mdy": "1-2-2006", "dmy": "2-1-2006", "ymd": "2006-1-2"}[r.dateOrder]
	for _, format := range []string{"2006-1-2", local} {
		if date, err := time.Parse(format, value); err == nil && date.Year() > 0 {
			return date.Format("2006-01-02")
		}
	}
	return ""
}

func printedValue(kind, value, printed string, region captureRegion) bool {
	switch kind {
	case "number":
		wanted, _ := new(big.Rat).SetString(value)
		for _, candidate := range printedNumber.FindAllString(printed, -1) {
			if number, ok := new(big.Rat).SetString(region.number(candidate)); ok && wanted != nil && number.Cmp(wanted) == 0 {
				return true
			}
		}
	case "date":
		for _, candidate := range printedDate.FindAllString(printed, -1) {
			if region.date(candidate) == value {
				return true
			}
		}
	default:
		var pattern strings.Builder
		for _, char := range value {
			if unicode.IsLetter(char) || unicode.IsNumber(char) {
				if pattern.Len() > 0 {
					pattern.WriteString(`[\s\p{Z}\p{P}]*`)
				}
				pattern.WriteString(regexp.QuoteMeta(string(char)))
			}
		}
		if pattern.Len() > 0 && pattern.Len() <= 4096 {
			match, err := regexp.Compile(`(?i)(?:^|[^\p{L}\p{N}])` + pattern.String() + `(?:$|[^\p{L}\p{N}])`)
			return err == nil && match.MatchString(printed)
		}
	}
	return false
}

func checkCaptureSum(fields routedFields, rule skills.CaptureSum) *routeIssue {
	get := func(path string) (*big.Rat, bool) {
		group, column, repeated := strings.Cut(path, ".")
		if !repeated {
			return new(big.Rat).SetString(fields.Values[group])
		}
		rows, total := fields.Rows[group], new(big.Rat)
		for _, row := range rows {
			value, ok := new(big.Rat).SetString(row[column])
			if !ok {
				return nil, false
			}
			total.Add(total, value)
		}
		return total, len(rows) > 0
	}
	expected, ok := get(rule.Result)
	if !ok {
		return nil
	}
	actual := new(big.Rat)
	for _, term := range rule.Add {
		value, ok := get(term)
		if !ok {
			return nil
		}
		actual.Add(actual, value)
	}
	for _, term := range rule.Subtract {
		value, ok := get(term)
		if !ok {
			return nil
		}
		actual.Sub(actual, value)
	}
	if new(big.Rat).Abs(new(big.Rat).Sub(actual, expected)).Cmp(big.NewRat(1, 100)) <= 0 {
		return nil
	}
	return &routeIssue{"total_mismatch", fmt.Sprintf("The parts add up to %s, but %s reads %s.", actual.FloatString(2), rule.Result, expected.FloatString(2))}
}

func vinCheck(value string) bool {
	value = strings.ToUpper(strings.Map(func(char rune) rune {
		if unicode.IsSpace(char) || char == '-' {
			return -1
		}
		return char
	}, value))
	if len(value) != 17 {
		return false
	}
	sum := 0
	for i, weight := range [...]int{8, 7, 6, 5, 4, 3, 2, 10, 0, 9, 8, 7, 6, 5, 4, 3, 2} {
		char := value[i]
		switch {
		case char >= '0' && char <= '9':
			sum += int(char-'0') * weight
		case char >= 'A' && char <= 'Z':
			digit := "12345678012345070923456789"[char-'A'] - '0'
			if digit == 0 {
				return false
			}
			sum += int(digit) * weight
		default:
			return false
		}
	}
	return value[8] == "0123456789X"[sum%11]
}

func routeJSON(data string, value any) bool {
	if !strings.HasPrefix(strings.TrimSpace(data), "{") {
		return false
	}
	decoder := json.NewDecoder(bytes.NewBufferString(data))
	decoder.DisallowUnknownFields()
	var trailing json.RawMessage
	return decoder.Decode(value) == nil && decoder.Decode(&trailing) == io.EOF
}
