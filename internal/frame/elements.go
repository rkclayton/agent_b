package frame

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

const (
	rowLimit    = 64
	seriesLimit = 4
)

func (w *writer) element(name string, attrs map[string]string, body string) {
	what := strings.TrimPrefix(name, "ab-")
	switch name {
	case "ab-icon":
		icon, err := diagramIcon(attrs)
		if err != nil {
			w.fail("icon", err.Error())
			return
		}
		w.write(icon)
	case "ab-chart":
		w.chart(attrs, body)
	case "ab-table":
		w.table(attrs)
	case "ab-steps":
		w.steps(attrs, body)
	case "ab-diagram":
		w.diagram(body)
	default:
		w.fail(what, "use ab-chart, ab-table, ab-steps, ab-diagram or ab-icon")
	}
}

func (w *writer) rows(what string, attrs map[string]string) (Table, bool) {
	id := strings.TrimSpace(attrs["rows"])
	if w.src.Rows == nil {
		w.fail(what, "no results can be read here")
		return Table{}, false
	}
	table, err := w.src.Rows(id, strings.TrimSpace(attrs["path"]))
	if err != nil {
		w.fail(what, err.Error())
		return Table{}, false
	}
	if len(table.Rows) == 0 {
		w.fail(what, id+" has no rows")
		return Table{}, false
	}
	return table, true
}

func fieldList(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func missing(id string, table Table, wanted ...string) string {
	have := map[string]bool{}
	for _, f := range table.Fields {
		have[f] = true
	}
	for _, f := range wanted {
		if !have[f] {
			shown := table.Fields
			if len(shown) > 8 {
				shown = shown[:8]
			}
			return fmt.Sprintf("%s has no column %q · it has: %s", id, f, strings.Join(shown, ", "))
		}
	}
	return ""
}

// Cell text and whether it is a number, as the rows hold it.
func cell(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", false
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case bool:
		return strconv.FormatBool(v), false
	case string:
		return v, false
	}
	encoded, _ := json.Marshal(value)
	return string(encoded), false
}

func number(value any) (float64, bool) {
	text, numeric := cell(value)
	if !numeric {
		if s, ok := value.(string); ok {
			text = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
		} else {
			return 0, false
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	return f, err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
}

// Heading writes a field name for people: devices_down is "Devices down".
func Heading(field string) string {
	field = strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(field))
	if field == "" {
		return field
	}
	return strings.ToUpper(field[:1]) + field[1:]
}

type point struct {
	label  string
	values []float64
}

// Named values have no category label. Keep their ordinal on the x axis.
func namedValues(line string) ([]string, []float64, bool) {
	var names []string
	var values []float64
	for {
		name, tail, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" || strings.Contains(name, ",") || name[0] >= '0' && name[0] <= '9' || slices.Contains(names, name) || len(names) >= seriesLimit {
			return nil, nil, false
		}
		tail = strings.TrimSpace(tail)
		at := strings.IndexAny(tail, " ,\t")
		if at < 0 {
			at = len(tail)
		}
		v, ok := number(tail[:at])
		if !ok {
			return nil, nil, false
		}
		names = append(names, name)
		values = append(values, v)
		line = strings.TrimSpace(tail[at:])
		if line == "" {
			return names, values, true
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, ","))
	}
}

func (w *writer) chart(attrs map[string]string, body string) {
	kind := strings.ToLower(strings.TrimSpace(attrs["kind"]))
	if kind == "" {
		kind = "bar"
	}
	if kind != "bar" && kind != "line" && kind != "pie" {
		w.fail("chart", fmt.Sprintf("kind %q is not bar, line or pie", kind))
		return
	}
	var points []point
	series := fieldList(attrs["y"])
	x := strings.TrimSpace(attrs["x"])
	mark, from, partial := "", "", false
	typed := strings.TrimSpace(body) != ""
	var named []string
	if typed {
		for n, raw := range strings.Split(body, "\n") {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			if strings.Count(line, ":") > 1 || named != nil {
				names, values, ok := namedValues(line)
				if !ok || len(names) < 2 || len(points) > 0 && !slices.Equal(names, named) || len(series) > 0 && !slices.Equal(names, series) || slices.Contains(names, cmpOr(x, "label")) || kind == "pie" {
					w.fail("chart", fmt.Sprintf("line %d: use label: number or the same named series on every line, e.g. Coffee: 14 Bugs: 3", n+1))
					return
				}
				named, series = names, names
				points = append(points, point{label: strconv.Itoa(len(points) + 1), values: values})
				continue
			}
			at := strings.LastIndex(line, ":")
			if at < 0 {
				w.fail("chart", fmt.Sprintf("line %d is not \"label: number\"", n+1))
				return
			}
			var values []float64
			for _, part := range strings.Split(line[at+1:], ",") {
				f, ok := number(strings.TrimSpace(part))
				if !ok {
					w.fail("chart", fmt.Sprintf("line %d has no number after the colon", n+1))
					return
				}
				values = append(values, f)
			}
			points = append(points, point{label: strings.TrimSpace(line[:at]), values: values})
		}
		mark = "prepared"
	}
	if attrs["rows"] != "" {
		table, ok := w.rows("chart", attrs)
		if !ok {
			return
		}
		from, partial = strings.TrimSpace(attrs["rows"]), table.Partial
		if x == "" || len(series) == 0 {
			w.fail("chart", "a chart of rows names x and y columns")
			return
		}
		if why := missing(from, table, append([]string{x}, series...)...); why != "" {
			w.fail("chart", why)
			return
		}
		if w.src.Export != nil {
			w.src.Export(attrs["title"], from, attrs["path"], table)
		}
		if typed {
			if checked(points, table, x, series[0]) {
				mark = "checked"
			}
		} else {
			mark = "checked"
			for _, row := range table.Rows {
				label, _ := cell(row[x])
				p := point{label: label}
				for _, s := range series {
					f, ok := number(row[s])
					if !ok {
						w.fail("chart", fmt.Sprintf("%s has a value in %q that is not a number", from, s))
						return
					}
					p.values = append(p.values, f)
				}
				points = append(points, p)
			}
		}
	}
	if len(points) == 0 {
		w.fail("chart", `put "label: number" lines between <ab-chart> and </ab-chart>, or give rows="RESULT_ID"`)
		return
	}
	all := points
	shownOf := 0
	if len(points) > rowLimit {
		shownOf = len(points)
		points = points[:rowLimit]
	}
	width := len(points[0].values)
	for _, p := range all {
		if len(p.values) != width {
			w.fail("chart", "every line needs the same count of numbers")
			return
		}
	}
	if width > seriesLimit {
		w.fail("chart", fmt.Sprintf("at most %d series", seriesLimit))
		return
	}
	if len(series) < width {
		series = nil
		for i := 0; i < width; i++ {
			series = append(series, fmt.Sprintf("value %d", i+1))
		}
		if width == 1 {
			series = []string{""}
		}
	}
	title := strings.TrimSpace(attrs["title"])
	if from == "" && w.src.Export != nil {
		table := Table{Fields: []string{cmpOr(x, "label")}}
		for i, s := range series[:width] {
			table.Fields = append(table.Fields, cmpOr(s, fmt.Sprintf("value %d", i+1)))
		}
		for _, p := range all {
			if len(p.values) != width {
				return
			}
			row := map[string]any{table.Fields[0]: p.label}
			for i, value := range p.values {
				row[table.Fields[i+1]] = value
			}
			table.Rows = append(table.Rows, row)
		}
		w.src.Export(title, "", "", table)
	}
	w.write(`<figure class="ab-chart ab-` + kind + `">`)
	if title != "" {
		w.write(`<figcaption class="ab-title">` + esc(title) + `</figcaption>`)
	}
	if w.modern {
		w.drawChart(kind, points, series[:width])
	} else {
		switch kind {
		case "bar":
			w.write(barSVG(points))
		case "line":
			w.write(lineSVG(points))
		case "pie":
			w.write(pieSVG(points))
		}
		if kind != "pie" && named == nil {
			w.write(`<div class="ab-legend">`)
			for i, p := range points {
				w.write(fmt.Sprintf(`<span>%d. %s</span>`, i+1, esc(p.label)))
			}
			w.write(`</div>`)
		}
		if width > 1 {
			w.write(`<div class="ab-legend">`)
			for i, s := range series[:width] {
				w.write(fmt.Sprintf(`<span><i class="ab-s%d"></i>%s</span>`, i+1, esc(Heading(s))))
			}
			w.write(`</div>`)
		}
	}
	var caption []string
	if !w.modern && series[0] != "" && x != "" {
		caption = append(caption, esc(strings.Join(series[:width], ", ")+" by "+x))
	}
	if !w.modern && from != "" {
		caption = append(caption, "from "+esc(from))
	}
	if shownOf > 0 {
		caption = append(caption, fmt.Sprintf("first %d of %d points", rowLimit, shownOf))
	}
	if partial {
		caption = append(caption, "partial: the result holds only some of the rows")
	}
	if w.modern {
		w.marks = append(w.marks, chartMark{w.out.Len(), mark})
	} else {
		switch mark {
		case "checked":
			caption = append(caption, `<span class="ab-ok"><i></i>checked against the rows</span>`)
		case "prepared":
			caption = append(caption, `<span class="ab-ok ab-prep"><i></i>prepared by the agent</span>`)
		}
	}
	if len(caption) > 0 || !w.modern {
		w.write(`<div class="ab-cap">` + strings.Join(caption, " · ") + `</div>`)
	}
	w.write(`</figure>`)
	// text form: the title and what it shows
	var shown []string
	for i, p := range points {
		if i == 12 {
			shown = append(shown, fmt.Sprintf("and %d more", len(points)-12))
			break
		}
		var values []string
		for _, v := range p.values {
			values = append(values, strconv.FormatFloat(v, 'f', -1, 64))
		}
		shown = append(shown, p.label+" "+strings.Join(values, "/"))
	}
	name := cmpOr(title, strings.TrimSpace(strings.Join(series[:width], ", ")+" by "+x), "values")
	w.say(fmt.Sprintf("%s chart: %s — %s.", Heading(kind), strings.Trim(name, " by"), strings.Join(shown, ", ")))
}

func cmpOr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(strings.Trim(v, " by")) != "" {
			return v
		}
	}
	return ""
}

// checked is item 35d's test: every label occurs in the rows, and its figure is the count
// of rows with that label or the sum of the y column over them.
func checked(points []point, table Table, x, y string) bool {
	type tally struct {
		count int64
		sum   big.Rat
		sums  bool
	}
	tallies := map[string]*tally{}
	for _, row := range table.Rows {
		key, _ := cell(row[x])
		t := tallies[key]
		if t == nil {
			t = &tally{}
			tallies[key] = t
		}
		t.count++
		if text, ok := cell(row[y]); ok {
			if amount, ok := new(big.Rat).SetString(text); ok {
				t.sum.Add(&t.sum, amount)
				t.sums = true
			}
		}
	}
	for _, p := range points {
		t := tallies[p.label]
		if t == nil || len(p.values) != 1 {
			return false
		}
		agent := new(big.Rat).SetFloat64(p.values[0])
		if agent == nil {
			return false
		}
		if agent.Cmp(new(big.Rat).SetInt64(t.count)) != 0 && !(t.sums && agent.Cmp(&t.sum) == 0) {
			return false
		}
	}
	return len(points) > 0
}

func (w *writer) table(attrs map[string]string) {
	if strings.TrimSpace(attrs["rows"]) == "" {
		w.fail("table", `give rows="RESULT_ID", or use an HTML <table> for inline records`)
		return
	}
	table, ok := w.rows("table", attrs)
	if !ok {
		return
	}
	id := strings.TrimSpace(attrs["rows"])
	cols := fieldList(attrs["cols"])
	if len(cols) == 0 {
		cols = table.Fields
		if len(cols) > 8 {
			cols = cols[:8]
		}
	}
	if why := missing(id, table, cols...); why != "" {
		w.fail("table", why)
		return
	}
	if w.src.Export != nil {
		w.src.Export(attrs["title"], id, attrs["path"], table)
	}
	writeTable(&w.out, cols, table.Rows, strings.TrimSpace(attrs["title"]), w.modern)
	total := max(table.Total, len(table.Rows))
	if total > rowLimit || table.Partial {
		caption := "from " + esc(id)
		if total > rowLimit {
			caption = fmt.Sprintf("first %d of %d rows · ", rowLimit, total) + caption
		}
		if table.Partial {
			caption += " · partial: the result holds only some of the rows"
		}
		w.write(`<div class="ab-cap">` + caption + `</div>`)
	}
	var head []string
	for _, c := range cols {
		head = append(head, Heading(c))
	}
	w.say(strings.Join(head, " | "))
	w.line()
	for i, row := range table.Rows {
		if i == 12 {
			w.say(fmt.Sprintf("… %d rows in all", total))
			w.line()
			break
		}
		var cells []string
		for _, c := range cols {
			text, _ := cell(row[c])
			cells = append(cells, text)
		}
		w.say(strings.Join(cells, " | "))
		w.line()
	}
}

// WriteTable draws rows as the frame's table.
func WriteTable(out *strings.Builder, cols []string, rows []map[string]any, title string) {
	writeTable(out, cols, rows, title, false)
}
func writeTable(out *strings.Builder, cols []string, rows []map[string]any, title string, modern bool) {
	out.WriteString(`<table class="ab-table">`)
	if title != "" {
		out.WriteString(`<caption>` + esc(title) + `</caption>`)
	}
	out.WriteString(`<thead><tr>`)
	for _, c := range cols {
		tag := "<th>"
		if modern && numericColumn(rows, c) {
			tag = `<th class="num">`
		}
		out.WriteString(tag + esc(Heading(c)) + `</th>`)
	}
	out.WriteString(`</tr></thead><tbody>`)
	for i, row := range rows {
		if i == rowLimit {
			break
		}
		out.WriteString(`<tr>`)
		for _, c := range cols {
			text, numeric := cell(row[c])
			if row[c] == nil {
				text = "—"
			}
			if modern {
				_, numeric = number(text)
			}
			if numeric {
				out.WriteString(`<td class="num">` + esc(text) + `</td>`)
			} else {
				out.WriteString(`<td>` + esc(text) + `</td>`)
			}
		}
		out.WriteString(`</tr>`)
	}
	out.WriteString(`</tbody></table>`)
}

func (w *writer) steps(attrs map[string]string, body string) {
	var tasks []Task
	if from := strings.TrimSpace(attrs["from"]); from != "" {
		if from != "todo" {
			w.fail("steps", fmt.Sprintf("from %q is not todo", from))
			return
		}
		if w.src.Tasks != nil {
			tasks = w.src.Tasks()
		}
		if len(tasks) == 0 {
			w.fail("steps", "this chat has no tasks")
			return
		}
	} else {
		for n, raw := range strings.Split(body, "\n") {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			status, text, ok := strings.Cut(line, ":")
			status = strings.ToLower(strings.TrimSpace(status))
			if !ok || (status != "done" && status != "now" && status != "next") {
				w.fail("steps", fmt.Sprintf("line %d is not \"done: …\", \"now: …\" or \"next: …\"", n+1))
				return
			}
			tasks = append(tasks, Task{Text: strings.TrimSpace(text), Status: map[string]string{"done": "done", "now": "doing", "next": "pending"}[status]})
		}
		if len(tasks) == 0 {
			w.fail("steps", "it has no lines")
			return
		}
	}
	w.write(`<ul class="ab-steps">`)
	for i, t := range tasks {
		if i == 32 {
			break
		}
		class, glyph := "next", "·"
		switch t.Status {
		case "done":
			class, glyph = "done", "✓"
		case "doing":
			class, glyph = "now", "›"
		}
		w.write(`<li class="` + class + `"><b>` + glyph + `</b>` + esc(t.Text) + `</li>`)
		w.say(glyph + " " + t.Text)
		w.line()
	}
	w.write(`</ul>`)
}
