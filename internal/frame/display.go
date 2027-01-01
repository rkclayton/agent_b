package frame

import (
	"fmt"
	"html"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type chartMark struct {
	offset int
	kind   string
}

func (w *writer) finishMarks(body string) string {
	if len(w.marks) == 0 {
		return body
	}
	render := func(kind string) string {
		switch kind {
		case "checked":
			return `<div class="ab-cap"><span class="ab-ok"><i></i>checked against the rows</span></div>`
		case "prepared":
			return `<div class="ab-cap"><span class="ab-ok ab-prep"><i></i>Prepared by the agent</span></div>`
		}
		return ""
	}
	same := true
	for _, m := range w.marks {
		same = same && m.kind == w.marks[0].kind
	}
	if same {
		return body + render(w.marks[0].kind)
	}
	var out strings.Builder
	prev := 0
	for _, m := range w.marks {
		out.WriteString(body[prev:m.offset])
		out.WriteString(render(m.kind))
		prev = m.offset
	}
	return out.String() + body[prev:]
}

func numericColumn(rows []map[string]any, c string) bool {
	seen := false
	for _, r := range rows[:min(len(rows), rowLimit)] {
		if r[c] == nil {
			continue
		}
		if _, ok := number(r[c]); !ok {
			return false
		}
		seen = true
	}
	return seen
}

// Keep the original markup and any author classes. Only infer simple columns.
func alignColumns(ts []token) {
	type column struct {
		cells     []int
		seen, bad bool
	}
	var cols []column
	depth, col, cell := 0, 0, -1
	var value strings.Builder
	finish := func() {
		if cell < 0 {
			return
		}
		c := &cols[cell]
		if s := strings.TrimSpace(html.UnescapeString(value.String())); s != "" && s != "—" {
			_, ok := number(s)
			c.seen = true
			c.bad = c.bad || !ok
		}
		cell = -1
		value.Reset()
	}
	for i, t := range ts {
		if t.name == "table" && t.kind == 's' {
			depth++
			if depth == 1 {
				cols = nil
				col = 0
			}
			continue
		}
		if t.name == "table" && t.kind == 'e' && depth > 1 {
			depth--
			continue
		}
		if depth != 1 {
			continue
		}
		if t.kind == 't' && cell >= 0 {
			value.WriteString(t.text)
			continue
		}
		switch t.name {
		case "tr":
			finish()
			col = 0
		case "td", "th":
			finish()
			if t.kind != 's' {
				continue
			}
			if col == len(cols) {
				cols = append(cols, column{})
			}
			cols[col].cells = append(cols[col].cells, i)
			if t.name == "td" {
				cell = col
			}
			col++
		case "table":
			finish()
			depth = 0
			for _, c := range cols {
				if !c.seen || c.bad {
					continue
				}
				for _, idx := range c.cells {
					a := ts[idx].attrs
					found := false
					for j := range a {
						if a[j][0] == "class" {
							a[j][1] += " num"
							found = true
							break
						}
					}
					if !found {
						ts[idx].attrs = append(a, [2]string{"class", "num"})
					}
				}
			}
		}
	}
}

func ordered(p []point) bool {
	if len(p) <= 12 {
		return false
	}
	for _, format := range []string{"", "2006-01-02", "2006-01", "1/2/2006", "1/2/06", "Jan 2, 2006", "Jan 2006", time.RFC3339} {
		var prev, dir float64
		for i, pt := range p {
			v, ok := number(pt.label)
			if format != "" {
				d, err := time.Parse(format, pt.label)
				ok = err == nil
				v = float64(d.Unix())
			}
			if !ok || i > 0 && (v == prev || (v-prev)*dir < 0) {
				break
			}
			if i == len(p)-1 {
				return true
			}
			dir = v - prev
			prev = v
		}
	}
	return false
}
func val(n float64) string { return strconv.FormatFloat(n, 'g', -1, 64) }
func (w *writer) drawChart(kind string, p []point, series []string) {
	if kind == "pie" {
		w.ring(p)
		return
	}
	lo, hi := 0., 0.
	for _, pt := range p {
		for _, v := range pt.values {
			lo = min(lo, v)
			hi = max(hi, v)
		}
	}
	if lo == hi {
		hi = 1
	}
	if kind == "line" || ordered(p) {
		w.plot(kind, p, series, lo, hi)
		return
	}
	w.write(`<div class="ab-bars">`)
	for _, pt := range p {
		w.write(`<span class="bl">` + esc(pt.label) + `</span><div class="tracks">`)
		for j, v := range pt.values {
			fmt.Fprintf(&w.out, `<div class="bt p%d" style="--zero:%s%%"><i style="margin-left:%s%%;width:%s%%"></i></div>`, j+1, num(-100*lo/(hi-lo)), num(100*(min(0., v)-lo)/(hi-lo)), num(100*math.Abs(v)/(hi-lo)))
		}
		w.write(`</div><div class="bv">`)
		for j, v := range pt.values {
			fmt.Fprintf(&w.out, `<span class="p%d">%s</span>`, j+1, val(v))
		}
		w.write(`</div>`)
	}
	w.write(`</div>`)
	w.seriesKey(series)
}
func (w *writer) seriesKey(series []string) {
	if len(series) < 2 {
		return
	}
	w.write(`<div class="ab-legend">`)
	for i, s := range series {
		fmt.Fprintf(&w.out, `<span class="p%d"><i></i>%s</span>`, i+1, esc(Heading(s)))
	}
	w.write(`</div>`)
}
func (w *writer) ring(p []point) {
	total := 0.
	for _, pt := range p {
		if pt.values[0] < 0 {
			w.write(pieSVG(p))
			return
		}
		total += pt.values[0]
	}
	if total == 0 || math.IsInf(total, 0) {
		w.write(pieSVG(p))
		return
	}
	w.write(`<div class="donut"><div class="ring"><svg viewBox="0 0 100 100" role="img" aria-label="pie"><g transform="rotate(-90 50 50)">`)
	offset := 0.
	for i, pt := range p {
		part := 100 * (pt.values[0] / total)
		fmt.Fprintf(&w.out, `<circle class="p%d" cx="50" cy="50" r="42" pathLength="100" stroke-dasharray="%g 100" stroke-dashoffset="%g"/>`, i%8+1, part, -offset)
		offset += part
	}
	w.write(`</g></svg><div class="mid"><b>` + strconv.FormatFloat(total, 'g', 12, 64) + `</b><span>Total</span></div></div><div class="leg">`)
	for i, pt := range p {
		v := pt.values[0]
		share := num(100*(v/total)) + "%"
		if math.Abs(total-100) > 1e-9 {
			share = val(v) + " · " + share
		}
		fmt.Fprintf(&w.out, `<span class="ll p%d"><i></i>%s</span><b>%s</b>`, i%8+1, esc(pt.label), share)
	}
	w.write(`</div></div>`)
}

func displayAxis(lo, hi float64) (float64, float64, int) {
	raw := (hi - lo) / 4
	unit := math.Pow10(int(math.Floor(math.Log10(raw))))
	for _, k := range []float64{1, 2, 2.5, 5, 10} {
		step := unit * k
		if step >= raw && step > 0 {
			start := math.Floor(lo / step)
			return start * step, step, int(math.Ceil(hi/step) - start)
		}
	}
	return 0, 1, 1
}

func (w *writer) ticks(p []point, left, right int, x func(int) float64) {
	key := fmt.Sprintf("ticks%d", w.filled)
	size := 24
	for _, pt := range p {
		size = max(size, min(96, utf8.RuneCountInString(pt.label)*8+10))
	}
	fmt.Fprintf(&w.out, `<div class="xs %s"><style>`, key)
	// Each narrower breakpoint doubles the interval between labels.
	for step := 1; len(p) > 2 && step < len(p); step *= 2 {
		fmt.Fprintf(&w.out, `@container (width < %dpx){.%s span:not(:nth-of-type(%dn+1)){display:none}}`, left+right+size*len(p)*3/(2*step), key, 2*step)
	}
	w.write("</style>")
	for i, pt := range p {
		fmt.Fprintf(&w.out, `<span style="--x:%s%%;--width:%dpx" title="%s">%s</span>`, num(x(i)), size, esc(pt.label), esc(pt.label))
	}
	w.write("</div>")
}

func (w *writer) plot(kind string, p []point, series []string, lo, hi float64) {
	start, step, n := displayAxis(lo, hi)
	if n < 1 || n > 12 || math.IsInf(step*float64(n), 0) {
		if kind == "line" {
			w.write(lineSVG(p))
		} else {
			w.write(barSVG(p))
		}
		return
	}
	x := func(i int) float64 {
		if kind == "bar" || len(p) == 1 {
			return 100 * (float64(i) + .5) / float64(len(p))
		}
		return 100 * float64(i) / float64(len(p)-1)
	}
	y := func(v float64) float64 { return 100 * (1 - (v-start)/(step*float64(n))) }
	wide, left, right := false, 30, 84
	var grid strings.Builder
	for i := 0; i <= n; i++ {
		label := strconv.FormatFloat(start+float64(i)*step, 'g', 8, 64)
		left = max(left, len(label)*8+12)
		fmt.Fprintf(&grid, `<div class="gl" style="top:%s%%"><span>%s</span></div>`, num(100*float64(n-i)/float64(n)), label)
	}
	for j, s := range series {
		right = max(right, 26+8*(utf8.RuneCountInString(s)+len(val(p[len(p)-1].values[j]))))
	}
	if kind == "bar" {
		right = 20
	}
	if right > 142 {
		wide = true
		right = 24
	}
	fmt.Fprintf(&w.out, `<div class="lc" style="--left:%dpx;--right:%dpx"><div class="plot">`, left, right)
	w.write(grid.String())
	type end struct {
		pos float64
		i   int
	}
	var ends []end
	for j := range series {
		var path strings.Builder
		for i, pt := range p {
			v := pt.values[j]
			if kind == "bar" {
				width := 100 / float64(len(p)*len(series))
				fmt.Fprintf(&w.out, `<i class="upright p%d" title="%s" style="left:%s%%;top:%s%%;width:%s%%;height:%s%%"></i>`, j+1, val(v), num(width*(float64(i*len(series)+j)+.08)), num(min(y(0), y(v))), num(width*.84), num(math.Abs(y(v)-y(0))))
				continue
			}
			fmt.Fprintf(&path, "%s,%s ", num(x(i)), num(y(v)))
		}
		if kind == "bar" {
			continue
		}
		fmt.Fprintf(&w.out, `<svg class="p%d" viewBox="0 0 100 100" preserveAspectRatio="none"><path class="ar" d="M%sL100 %s H0Z"/><path class="ln" d="M%s"/></svg>`, j+1, path.String(), num(y(0)), path.String())
		for i, pt := range p {
			fmt.Fprintf(&w.out, `<i class="dot p%d" title="%s" style="left:%s%%;top:%s%%"></i>`, j+1, val(pt.values[j]), num(x(i)), num(y(pt.values[j])))
		}
		ends = append(ends, end{y(p[len(p)-1].values[j]) * 1.9, j})
	}
	sort.SliceStable(ends, func(i, j int) bool { return ends[i].pos < ends[j].pos })
	prev := -22.
	var labels strings.Builder
	for i, e := range ends {
		pos := min(190-22*float64(len(ends)-1-i), max(prev+22, e.pos))
		prev = pos
		fmt.Fprintf(&labels, `<span class="end p%d" style="top:%spx">%s <b>%s</b></span>`, e.i+1, num(pos), esc(Heading(series[e.i])), val(p[len(p)-1].values[e.i]))
	}
	if !wide {
		w.write(labels.String())
	}
	w.write("</div>")
	w.ticks(p, left, right, x)
	w.write("</div>")
	if wide {
		w.write(`<div class="end-list">` + labels.String() + `</div>`)
	}
	if kind == "bar" {
		w.seriesKey(series)
	}
}
