package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

type structuredMeasure struct {
	As        string      `json:"as"`
	Op        string      `json:"op"`
	Field     string      `json:"field,omitempty"`
	Other     string      `json:"other,omitempty"`
	Ties      string      `json:"ties,omitempty"`
	UnitField string      `json:"unit_field,omitempty"`
	FromUnit  string      `json:"from_unit,omitempty"`
	Unit      string      `json:"unit,omitempty"`
	Factor    json.Number `json:"factor,omitempty"`
	Offset    json.Number `json:"offset,omitempty"`
	Places    *int        `json:"places,omitempty"`
}

type structuredGroup struct {
	keys     map[string]any
	measures []structuredMeasureState
}

type structuredMeasureState struct {
	count          int
	missing        int
	sum            big.Rat
	other          big.Rat
	extreme        *big.Rat
	unit           string
	frequencies    map[string]*structuredFrequency
	frequencyOrder []string
}

type structuredFrequency struct {
	value any
	count int
}

func (q structuredQuery) compute(ctx context.Context, source []map[string]any, coverage *structuredCoverage) ([]map[string]any, error) {
	zone, err := q.dayZone()
	if err != nil {
		return nil, err
	}
	if err := q.validateFields(source); err != nil {
		return nil, err
	}
	coverage.Included = 0
	rows := make([]map[string]any, 0, len(source))
	groups := map[string]*structuredGroup{}
	var groupOrder []*structuredGroup
	grouped := len(q.GroupBy) > 0 || q.Day != "" || len(q.Measures) > 0
	for _, row := range source {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if match, missing := structuredMatches(row, q.Filter); !match {
			coverage.Excluded++
			if missing {
				coverage.MissingFilter++
			}
			continue
		}
		var day string
		if q.Day != "" {
			value, _ := structuredField(row, q.Day)
			var ok bool
			day, ok = visualizationDay(visualizationText(value), zone)
			if !ok {
				coverage.MissingDay++
				coverage.Excluded++
				continue
			}
		}
		coverage.Included++
		if !grouped {
			if len(q.Select) == 0 {
				rows = append(rows, row)
			} else {
				rows = append(rows, structuredFields(row, q.Select))
			}
			continue
		}
		keys := structuredFields(row, q.GroupBy)
		if q.Day != "" {
			keys[q.Day] = day
		}
		key, err := json.Marshal(keys)
		if err != nil {
			return nil, err
		}
		group := groups[string(key)]
		if group == nil {
			group = &structuredGroup{keys: keys, measures: make([]structuredMeasureState, len(q.Measures))}
			groups[string(key)] = group
			groupOrder = append(groupOrder, group)
		}
		for index, measure := range q.Measures {
			if err := group.measures[index].add(measure, row); err != nil {
				return nil, err
			}
		}
	}
	if grouped && len(groupOrder) == 0 && len(q.GroupBy) == 0 && q.Day == "" {
		groupOrder = append(groupOrder, &structuredGroup{keys: map[string]any{}, measures: make([]structuredMeasureState, len(q.Measures))})
	}
	for _, group := range groupOrder {
		for index, measure := range q.Measures {
			if err := group.measures[index].finish(measure, group.keys); err != nil {
				return nil, err
			}
		}
		rows = append(rows, group.keys)
	}
	if err := structuredSortRows(ctx, rows, q.Sort); err != nil {
		return nil, err
	}
	return rows, nil
}

func (q structuredQuery) validateFields(rows []map[string]any) error {
	check := func(path string) error {
		if path == "" || len(path) > 120 || strings.ContainsAny(path, "[]*") {
			return fmt.Errorf("field %q needs a single dotted path of at most 120 bytes", path)
		}
		for _, row := range rows {
			if _, found := structuredField(row, path); found {
				return nil
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return fmt.Errorf("field %q was not found in %d rows; inspect the source's schema and paths", path, len(rows))
	}
	if len(q.Select) > 0 && (len(q.GroupBy) > 0 || len(q.Measures) > 0 || q.Day != "") {
		return fmt.Errorf("select is for individual rows; use group_by and measures for aggregate output")
	}
	if (len(q.GroupBy) > 0 || q.Day != "") && len(q.Measures) == 0 {
		return fmt.Errorf("group_by and day require at least one measure")
	}
	for _, field := range append(append([]string{}, q.Select...), q.GroupBy...) {
		if err := check(field); err != nil {
			return err
		}
	}
	if q.Day != "" {
		if err := check(q.Day); err != nil {
			return err
		}
	}
	for _, condition := range q.Filter {
		if err := check(condition.Field); err != nil {
			return err
		}
		switch condition.Op {
		case "eq", "ne", "lt", "lte", "gt", "gte", "present", "missing":
		default:
			return fmt.Errorf("filter %q needs eq, ne, lt, lte, gt, gte, present or missing", condition.Field)
		}
		switch condition.Value.(type) {
		case nil, bool, json.Number, string:
		default:
			return fmt.Errorf("filter %q needs a null, boolean, number or string value", condition.Field)
		}
		if value, numeric := condition.Value.(json.Number); numeric {
			if _, ok := structuredDecimal(value); !ok {
				return fmt.Errorf("filter %q exceeds numeric precision bounds", condition.Field)
			}
		}
	}
	outputNames := map[string]bool{}
	for _, name := range q.GroupBy {
		outputNames[name] = true
	}
	outputNames[q.Day] = true
	for _, measure := range q.Measures {
		if err := measure.validate(check); err != nil {
			return err
		}
		for _, suffix := range []string{"", "_covered", "_missing", "_unit", "_denominator"} {
			name := measure.As + suffix
			if outputNames[name] {
				return fmt.Errorf("measure %q conflicts with output field %q", measure.As, name)
			}
			outputNames[name] = true
		}
	}
	for _, key := range q.Sort {
		if len(q.Measures) > 0 {
			if !outputNames[key.Field] || key.Field == "" {
				return fmt.Errorf("sort field %q is not a group or measure output", key.Field)
			}
		} else if len(q.Select) > 0 && !hasStructuredPath(q.Select, key.Field) {
			return fmt.Errorf("sort field %q must be selected", key.Field)
		} else if err := check(key.Field); err != nil {
			return err
		}
	}
	return nil
}

func structuredField(row map[string]any, field string) (any, bool) {
	if value, found := row[field]; found {
		return value, true
	}
	return visualizationLookup(row, field)
}

func structuredFields(row map[string]any, fields []string) map[string]any {
	picked := make(map[string]any, len(fields))
	for _, field := range fields {
		if value, found := structuredField(row, field); found {
			picked[field] = value
		}
	}
	return picked
}

func structuredMatches(row map[string]any, filters []structuredFilter) (match, missing bool) {
	for _, condition := range filters {
		value, found := structuredField(row, condition.Field)
		if condition.Op == "missing" {
			if !found {
				continue
			}
			return false, false
		}
		if !found {
			return false, true
		}
		if condition.Op == "present" {
			continue
		}
		order, comparable := structuredCompare(value, condition.Value)
		if condition.Op == "eq" || condition.Op == "ne" {
			if (order == 0 && comparable) == (condition.Op == "eq") {
				continue
			}
			return false, false
		}
		if !comparable || value == nil {
			return false, true
		}
		switch {
		case condition.Op == "lt" && order < 0, condition.Op == "lte" && order <= 0,
			condition.Op == "gt" && order > 0, condition.Op == "gte" && order >= 0:
		default:
			return false, false
		}
	}
	return true, false
}

func structuredCompare(left, right any) (int, bool) {
	switch a := left.(type) {
	case nil:
		return 0, right == nil
	case bool:
		b, ok := right.(bool)
		return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)), ok
	case string:
		b, ok := right.(string)
		return strings.Compare(a, b), ok
	case int:
		return structuredCompare(json.Number(fmt.Sprint(a)), right)
	case json.Number:
		if n, ok := right.(int); ok {
			right = json.Number(fmt.Sprint(n))
		}
		leftNumber, rightNumber := structuredRational(a), structuredRational(right)
		if leftNumber != nil && rightNumber != nil {
			return leftNumber.Cmp(rightNumber), true
		}
	}
	return 0, false
}

func structuredSortRows(ctx context.Context, rows []map[string]any, keys []structuredSort) error {
	if len(keys) == 0 {
		return ctx.Err()
	}
	sort.SliceStable(rows, func(i, j int) bool {
		for _, key := range keys {
			a, _ := structuredField(rows[i], key.Field)
			b, _ := structuredField(rows[j], key.Field)
			if a == nil || b == nil {
				if a != nil || b != nil {
					return a != nil
				}
				continue
			}
			order, ok := structuredCompare(a, b)
			if !ok {
				order = strings.Compare(structuredType(a), structuredType(b))
			}
			if order != 0 {
				return (order < 0) != key.Desc
			}
		}
		return false
	})
	return ctx.Err()
}

func (m structuredMeasure) validate(check func(string) error) error {
	if m.As == "" || len(m.As) > 48 || strings.ContainsAny(m.As, ".*[]") {
		return fmt.Errorf("measure needs a short output name in as")
	}
	switch m.Op {
	case "count", "sum", "average", "min", "max", "most_common", "difference", "ratio":
	default:
		return fmt.Errorf("measure %q has unknown operation %q", m.As, m.Op)
	}
	if m.Field != "" || m.Op != "count" {
		if err := check(m.Field); err != nil {
			return err
		}
	}
	binary := m.Op == "ratio" || m.Op == "difference"
	if binary {
		if err := check(m.Other); err != nil {
			return err
		}
	} else if m.Other != "" {
		return fmt.Errorf("other is for ratio and difference")
	}
	if m.Op == "most_common" {
		if m.Ties != "all" && m.Ties != "first" && m.Ties != "error" {
			return fmt.Errorf("most_common needs ties all, first or error")
		}
	} else if m.Ties != "" {
		return fmt.Errorf("ties is for most_common")
	}
	if m.UnitField != "" {
		if err := check(m.UnitField); err != nil {
			return err
		}
	}
	if m.Places != nil && (*m.Places < 0 || *m.Places > 16) {
		return fmt.Errorf("places must be between 0 and 16")
	}
	if m.Factor != "" {
		if factor := structuredRational(m.Factor); factor == nil || factor.Sign() <= 0 || m.FromUnit == "" || m.Unit == "" {
			return fmt.Errorf("conversion needs a positive factor, from_unit and unit")
		}
	}
	if m.Offset != "" && (m.Factor == "" || structuredRational(m.Offset) == nil || m.Op == "difference" || m.Op == "ratio") {
		return fmt.Errorf("conversion offset needs a factor and a unary numeric measure")
	}
	if (m.Op == "count" || m.Op == "most_common") && (m.Factor != "" || m.Places != nil) {
		return fmt.Errorf("conversion and rounding apply to numeric measures")
	}
	if m.Factor == "" && m.FromUnit != "" {
		return fmt.Errorf("from_unit requires a conversion factor")
	}
	return nil
}

func structuredRational(value any) *big.Rat {
	text, ok := structuredDecimal(value)
	if !ok {
		return nil
	}
	number, _ := new(big.Rat).SetString(text)
	return number
}

func (m *structuredMeasureState) add(spec structuredMeasure, row map[string]any) error {
	value, found := structuredField(row, spec.Field)
	if spec.Op == "count" && spec.Field == "" {
		m.count++
		return nil
	}
	if !found || value == nil {
		m.missing++
		return nil
	}
	if spec.Op == "count" {
		m.count++
		return nil
	}
	if spec.Op == "most_common" {
		switch value.(type) {
		case string, json.Number, bool:
		default:
			m.missing++
			return nil
		}
		if m.frequencies == nil {
			m.frequencies = map[string]*structuredFrequency{}
		}
		key, _ := json.Marshal(value)
		if number := structuredRational(value); number != nil {
			key = []byte(number.RatString())
		}
		entry := m.frequencies[string(key)]
		if entry == nil {
			entry = &structuredFrequency{value: value}
			m.frequencies[string(key)] = entry
			m.frequencyOrder = append(m.frequencyOrder, string(key))
		}
		entry.count++
		m.count++
		return nil
	}
	number := structuredRational(value)
	if number == nil {
		m.missing++
		return nil
	}
	var other *big.Rat
	if spec.Other != "" {
		comparison, _ := structuredField(row, spec.Other)
		other = structuredRational(comparison)
		if other == nil {
			m.missing++
			return nil
		}
	}
	if spec.UnitField != "" {
		input, _ := structuredField(row, spec.UnitField)
		unit, _ := input.(string)
		if unit == "" {
			m.missing++
			return nil
		}
		expected := m.unit
		if spec.FromUnit != "" {
			expected = spec.FromUnit
		}
		if expected != "" && unit != expected {
			return fmt.Errorf("measure %q received incompatible units in %q; filter or group by unit", spec.As, spec.UnitField)
		}
		m.unit = unit
	}
	if spec.Factor != "" && spec.Op != "ratio" {
		number.Mul(number, structuredRational(spec.Factor))
		if spec.Offset != "" {
			number.Add(number, structuredRational(spec.Offset))
		}
		if other != nil {
			other.Mul(other, structuredRational(spec.Factor))
		}
	}
	m.count++
	m.sum.Add(&m.sum, number)
	if other != nil {
		m.other.Add(&m.other, other)
	}
	switch spec.Op {
	case "min", "max":
		if m.extreme == nil || (spec.Op == "min" && number.Cmp(m.extreme) < 0) || (spec.Op == "max" && number.Cmp(m.extreme) > 0) {
			m.extreme = number
		}
	}
	return nil
}

func (m structuredMeasureState) finish(spec structuredMeasure, row map[string]any) error {
	row[spec.As], row[spec.As+"_covered"], row[spec.As+"_missing"] = nil, m.count, m.missing
	unit := spec.Unit
	if unit == "" && spec.Op != "ratio" {
		unit = m.unit
	}
	if unit != "" {
		row[spec.As+"_unit"] = unit
	}
	if spec.Op == "count" {
		row[spec.As] = m.count
		return nil
	}
	if m.count == 0 {
		return nil
	}
	if spec.Op == "most_common" {
		return m.finishMostCommon(spec, row)
	}
	value := new(big.Rat).Set(&m.sum)
	switch spec.Op {
	case "average":
		row[spec.As+"_denominator"] = m.count
		value.Quo(value, big.NewRat(int64(m.count), 1))
	case "min", "max":
		value = m.extreme
	case "difference":
		value.Sub(value, &m.other)
	case "ratio":
		row[spec.As+"_denominator"] = structuredOutputNumber(&m.other, structuredNumberPlaces(&m.other))
		if m.other.Sign() == 0 {
			return nil
		}
		value.Quo(value, &m.other)
		if spec.Factor != "" {
			value.Mul(value, structuredRational(spec.Factor))
		}
	}
	places := structuredNumberPlaces(value)
	if spec.Places != nil {
		places = *spec.Places
	}
	row[spec.As] = structuredOutputNumber(value, places)
	return nil
}

func structuredNumberPlaces(value *big.Rat) int {
	denominator := new(big.Int).Set(value.Denom())
	twos := denominator.TrailingZeroBits()
	denominator.Rsh(denominator, twos)
	five, one := big.NewInt(5), big.NewInt(1)
	remainder := new(big.Int)
	fives := 0
	for denominator.Cmp(one) > 0 {
		denominator.QuoRem(denominator, five, remainder)
		if remainder.Sign() != 0 {
			return 16
		}
		fives++
	}
	return max(int(twos), fives)
}

func structuredOutputNumber(value *big.Rat, places int) json.Number {
	text := value.FloatString(places)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		text = "0"
	}
	return json.Number(text)
}

func (m structuredMeasureState) finishMostCommon(spec structuredMeasure, row map[string]any) error {
	var tied []any
	highest := 0
	for _, key := range m.frequencyOrder {
		entry := m.frequencies[key]
		if entry.count > highest {
			tied, highest = tied[:0], entry.count
		}
		if entry.count == highest {
			tied = append(tied, entry.value)
		}
	}
	switch {
	case spec.Ties == "all":
		row[spec.As] = tied
	case spec.Ties == "error" && len(tied) > 1:
		return fmt.Errorf("measure %q is tied; choose ties all or first", spec.As)
	default:
		row[spec.As] = tied[0]
	}
	return nil
}
