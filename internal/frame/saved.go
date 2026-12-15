package frame

import (
	"encoding/json"
	"strings"
)

// Saved draws a visualization saved by the old form (before item 38k) with the new
// elements, from the rows it saved: a bar, line or pie view as that chart, every other
// view as a table. It reports false when the record is already a frame or holds no rows.
func Saved(record any) (Frame, bool) {
	old, ok := record.(map[string]any)
	if !ok || old["html"] != nil {
		return Frame{}, false
	}
	var saved struct {
		View   string `json:"view"`
		Title  string `json:"title"`
		Fields []string
		Rows   [][]*struct {
			Text   string `json:"text"`
			Number bool   `json:"number"`
		} `json:"rows"`
		Sample      bool   `json:"sample"`
		UserFigures bool   `json:"user_figures"`
		Mark        string `json:"mark"`
	}
	encoded, err := json.Marshal(old)
	if err != nil || json.Unmarshal(encoded, &saved) != nil || len(saved.Fields) == 0 || len(saved.Rows) == 0 {
		return Frame{}, false
	}
	w := &writer{}
	if saved.Title != "" {
		w.write(`<h3>` + esc(saved.Title) + `</h3>`)
		w.say(saved.Title)
		w.line()
	}
	rows := make([]map[string]any, 0, len(saved.Rows))
	for _, row := range saved.Rows {
		values := map[string]any{}
		for i, c := range row {
			if c == nil || i >= len(saved.Fields) {
				continue
			}
			if c.Number {
				values[saved.Fields[i]] = json.Number(c.Text)
			} else {
				values[saved.Fields[i]] = c.Text
			}
		}
		rows = append(rows, values)
	}
	numeric := len(saved.Fields) >= 2
	for _, row := range saved.Rows {
		for _, c := range row[1:min(len(row), seriesLimit+1)] {
			if c != nil && !c.Number {
				numeric = false
			}
		}
	}
	var body strings.Builder
	switch saved.View {
	case "bar", "line", "pie":
		if numeric {
			series := saved.Fields[1:min(len(saved.Fields), seriesLimit+1)]
			if saved.View == "pie" {
				series = series[:1]
			}
			for _, row := range rows {
				body.WriteString(stringOf(row[saved.Fields[0]]) + ":")
				for i, s := range series {
					if i > 0 {
						body.WriteString(",")
					}
					body.WriteString(stringOf(row[s]))
				}
				body.WriteString("\n")
			}
			attrs := map[string]string{"kind": saved.View, "x": saved.Fields[0], "y": strings.Join(series, ",")}
			w.filled++
			w.chart(attrs, body.String())
			w.relabel(saved.Mark == "checked against source", saved.Sample, saved.UserFigures)
			break
		}
		fallthrough
	default:
		w.src.Rows = func(string, string) (Table, error) { return Table{Fields: saved.Fields, Rows: rows}, nil }
		w.filled++
		w.table(map[string]string{"rows": "saved", "cols": strings.Join(saved.Fields, ",")})
	}
	return Frame{HTML: w.out.String(), Text: strings.TrimSpace(w.text.String()), Style: StyleVersion, Errors: w.errors, Filled: w.filled}, true
}

// relabel gives a saved chart the mark it was saved with, not "prepared by the agent".
func (w *writer) relabel(checked, sample, user bool) {
	words := ""
	switch {
	case checked:
		words = `<span class="ab-ok"><i></i>checked against the rows</span>`
	case sample:
		words = `<span class="ab-ok ab-prep"><i></i>sample data</span>`
	case user:
		words = `<span class="ab-ok"><i></i>your figures</span>`
	default:
		return
	}
	html := w.out.String()
	html = strings.Replace(html, `<span class="ab-ok ab-prep"><i></i>prepared by the agent</span>`, words, 1)
	w.out.Reset()
	w.out.WriteString(html)
}

func stringOf(value any) string {
	text, _ := cell(value)
	return text
}
