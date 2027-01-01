package frame

import (
	"fmt"
	"html"
	"strings"
)

// Source answers the elements' questions about the chat: the rows of an earlier
// result, and the chat's task list. Either may be nil.
type Source struct {
	Rows   func(id, path string) (Table, error)
	Export func(name, id, path string, table Table)
	Tasks  func() []Task
}

// Table is the rows of one result, in the result's own order; Fields in first-seen order.
type Table struct {
	Fields  []string
	Rows    []map[string]any
	Total   int  // rows in the result, when more were read than kept
	Partial bool // the result itself holds only part of what was asked for
}

// Task is one line of the chat's task list.
type Task struct{ Text, Status string }

// Frame is what is saved, drawn on the PC and sent to a paired phone.
type Frame struct {
	HTML   string   `json:"html"`
	Text   string   `json:"text"`
	Style  string   `json:"style"`
	Errors []string `json:"errors,omitempty"`
	Filled int      `json:"filled,omitempty"`
}

// Record is the shape of a frame inside a tool result.
func (f Frame) Record() map[string]any {
	out := map[string]any{"html": f.HTML, "text": f.Text, "style": f.Style}
	if len(f.Errors) > 0 {
		errs := make([]any, len(f.Errors))
		for i, e := range f.Errors {
			errs[i] = e
		}
		out["errors"] = errs
	}
	return out
}

type ExportTable struct {
	Name string     `json:"name"`
	Rows [][]string `json:"rows"`
}

// Export reuses the frame parser, before drawing limits. Only the saved call selects sources.
func Export(html string, source Source) ([]ExportTable, error) {
	tables := []ExportTable{}
	remaining := 1 << 18
	var unavailable bool
	read := source.Rows
	source.Rows = func(id, path string) (Table, error) {
		table, err := read(id, path)
		if err != nil {
			unavailable = true
		}
		return table, err
	}
	source.Export = func(name, id, path string, t Table) {
		remaining -= (len(t.Rows) + 1) * len(t.Fields)
		if remaining < 0 || t.Total > len(t.Rows) || t.Partial {
			unavailable = true
			return
		}
		out := ExportTable{Name: strings.TrimSpace(name), Rows: [][]string{t.Fields}}
		for _, row := range t.Rows {
			values := make([]string, len(t.Fields))
			for i, k := range t.Fields {
				values[i], _ = cell(row[k])
			}
			out.Rows = append(out.Rows, values)
		}
		tables = append(tables, out)
	}
	if _, err := Build(html, source); err != nil || unavailable {
		return nil, fmt.Errorf("full source rows unavailable")
	}
	return tables, nil
}

type writer struct {
	modern bool
	marks  []chartMark
	out    strings.Builder
	text   strings.Builder
	src    Source
	errors []string
	filled int
}

func (w *writer) write(s string) { w.out.WriteString(s) }

func (w *writer) say(s string) {
	if w.text.Len() >= textLimit {
		return
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return
	}
	if w.text.Len() > 0 && !strings.HasSuffix(w.text.String(), "\n") && !strings.HasSuffix(w.text.String(), " ") && !strings.HasSuffix(w.text.String(), "| ") {
		w.text.WriteByte(' ')
	}
	w.text.WriteString(s)
}

func (w *writer) line() {
	t := w.text.String()
	if w.text.Len() > 0 && !strings.HasSuffix(t, "\n") && w.text.Len() < textLimit {
		w.text.WriteByte('\n')
	}
}

func (w *writer) fail(what, why string) {
	message := what + " not drawn · " + why
	w.errors = append(w.errors, message)
	w.write(`<div class="ab-err">` + esc(message) + `</div>`)
	w.say("(" + message + ")")
	w.line()
}

func esc(s string) string { return html.EscapeString(s) }

// Build cleans and fills one frame. An element that cannot be filled becomes one line
// saying what was wrong; the rest draws.
func Build(src string, source Source) (Frame, error) {
	return buildFrame(src, source, false)
}

const DisplayStyle = "ab-frame-2"

func BuildDisplay(src string, source Source) (Frame, error) {
	return buildFrame(src, source, true)
}

func buildFrame(src string, source Source, modern bool) (Frame, error) {
	if len(src) > SourceLimit {
		return Frame{}, fmt.Errorf("the HTML is %d bytes; send at most %d", len(src), SourceLimit)
	}
	if strings.TrimSpace(src) == "" {
		return Frame{}, fmt.Errorf("send the HTML to show")
	}
	w := &writer{src: source, modern: modern}
	type open struct {
		name, link string
		svg        bool
	}
	var stack []open
	inSVG := func() bool { return len(stack) > 0 && stack[len(stack)-1].svg }
	toks := tokens(src)
	if modern {
		alignColumns(toks)
	}
	skip, skipName := 0, ""
	for index := 0; index < len(toks); index++ {
		t := toks[index]
		if w.out.Len() > outputLimit {
			w.errors = append(w.errors, "the rest of the frame was not drawn · it passed the size limit")
			break
		}
		if skip > 0 {
			if t.name == skipName && t.kind == 's' && !t.self {
				skip++
			} else if t.name == skipName && t.kind == 'e' {
				skip--
			}
			continue
		}
		switch t.kind {
		case 't':
			switch {
			case t.name == "script":
				if len(stack) > 0 && stack[len(stack)-1].name == "script" {
					w.write(t.text) // ends before "</script" by how it was read
				}
			case t.name == "style":
				if len(stack) > 0 && stack[len(stack)-1].name == "style" {
					w.write(cleanCSS(t.text))
				}
			case strings.HasPrefix(t.name, "ab-"):
				// handled with its start tag
			case drop[t.name] || t.name == "title" || t.name == "xmp":
			default:
				w.write(esc(html.UnescapeString(t.text)))
				if !inSVG() {
					w.say(html.UnescapeString(t.text))
				}
			}
		case 's':
			name := t.name
			if strings.HasPrefix(name, "ab-") {
				body := ""
				if index+1 < len(toks) && toks[index+1].kind == 't' && toks[index+1].name == name {
					body = toks[index+1].text
				}
				attrs := map[string]string{}
				for _, a := range t.attrs {
					attrs[a[0]] = a[1]
				}
				w.line()
				if w.filled >= fillLimit {
					w.fail(strings.TrimPrefix(name, "ab-"), fmt.Sprintf("a frame fills at most %d elements", fillLimit))
				} else {
					w.filled++
					w.element(name, attrs, html.UnescapeString(body))
				}
				w.line()
				continue
			}
			if drop[name] {
				if !t.self && !void[name] && !raw[name] {
					skip, skipName = 1, name
				}
				continue
			}
			lower := strings.ToLower(name)
			svgChild := inSVG() || lower == "svg"
			if !keep[lower] || len(stack) >= depthLimit {
				continue // unwrapped: its content stays
			}
			if lower == "style" && inSVG() {
				continue
			}
			if lower == "script" && !scriptInline(t.attrs) {
				skip, skipName = 1, name // a script from an address is removed with its body
				continue
			}
			tag := lower
			if named, ok := svgCase[lower]; ok && svgChild {
				tag = named
			}
			var b strings.Builder
			b.WriteString("<" + tag)
			link := ""
			for _, a := range t.attrs {
				key, value, ok := cleanAttr(lower, a[0], a[1], svgChild)
				if !ok {
					continue
				}
				if key == "href" && lower == "a" {
					link = value
				}
				b.WriteString(" " + key + `="` + esc(value) + `"`)
			}
			if link != "" {
				b.WriteString(` target="_blank" rel="noopener noreferrer"`)
			}
			if lower == "img" && !strings.Contains(b.String(), ` src="data:image/`) {
				continue // an image from outside is removed, not left empty
			}
			if block[lower] {
				w.line()
			}
			if lower == "td" || lower == "th" {
				w.say("|")
			}
			if void[lower] || t.self && svgChild {
				b.WriteString("/>")
				w.write(b.String())
				continue
			}
			b.WriteString(">")
			w.write(b.String())
			stack = append(stack, open{name: lower, link: link, svg: svgChild})
		case 'e':
			name := t.name
			at := -1
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].name == name {
					at = i
					break
				}
			}
			if at < 0 {
				continue
			}
			for len(stack) > at {
				w.close(stack[len(stack)-1].name, stack[len(stack)-1].link, stack[len(stack)-1].svg)
				stack = stack[:len(stack)-1]
			}
		}
	}
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		w.close(top.name, top.link, top.svg)
		stack = stack[:len(stack)-1]
	}
	text := strings.TrimSpace(w.text.String())
	if w.text.Len() >= textLimit {
		text += " …"
	}
	style := StyleVersion
	body := w.out.String()
	if modern {
		style = DisplayStyle
		body = `<div class="ab-display">` + w.finishMarks(body) + `</div>`
		if len(body) > outputLimit {
			return Frame{}, fmt.Errorf("display exceeds the frame size limit")
		}
	}
	return Frame{HTML: body, Text: text, Style: style, Errors: w.errors, Filled: w.filled}, nil
}

func (w *writer) close(name, link string, svg bool) {
	tag := name
	if named, ok := svgCase[name]; ok && svg {
		tag = named
	}
	w.write("</" + tag + ">")
	if name == "a" && link != "" {
		if shown := address(link); shown != "" {
			w.write(` <span class="ab-addr">` + esc(shown) + `</span>`)
		}
	}
	if block[name] {
		w.line()
	}
}

func scriptInline(attrs [][2]string) bool {
	for _, a := range attrs {
		if a[0] == "src" {
			return false
		}
	}
	return true
}
