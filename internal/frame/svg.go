package frame

import (
	"cmp"
	_ "embed"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

//go:embed diagram-icons.svg
var diagramSymbols string

//go:embed diagram-icons.LICENSE
var diagramLicense string

var diagramIcons = func() map[string]string {
	var sheet struct {
		Symbols []struct {
			ID   string `xml:"id,attr"`
			Body string `xml:",innerxml"`
		} `xml:"symbol"`
	}
	if err := xml.Unmarshal([]byte(diagramSymbols), &sheet); err != nil {
		panic(err)
	}
	out := make(map[string]string, len(sheet.Symbols))
	for _, symbol := range sheet.Symbols {
		out[symbol.ID] = symbol.Body
	}
	return out
}()

func DiagramIconNames() []string {
	names := make([]string, 0, len(diagramIcons))
	for name := range diagramIcons {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func diagramIcon(attrs map[string]string) (string, error) {
	name := attrs["name"]
	shape, ok := diagramIcons[name]
	if !ok {
		names := DiagramIconNames()
		shortName := short(name, 48)
		slices.SortStableFunc(names, func(a, b string) int { return cmp.Compare(iconDistance(shortName, a), iconDistance(shortName, b)) })
		return "", fmt.Errorf("unknown diagram symbol %q. Try %s", shortName, strings.Join(names[:min(3, len(names))], ", "))
	}
	var dimensions strings.Builder
	for _, key := range []string{"x", "y", "width", "height"} {
		value := attrs[key]
		if _, err := strconv.Atoi(value); err != nil {
			if key == "x" || key == "y" {
				continue
			}
			value = "24"
		}
		fmt.Fprintf(&dimensions, ` %s="%s"`, key, esc(value))
	}
	notice := strings.ReplaceAll(diagramLicense, "--", "- -")
	return `<svg` + dimensions.String() + ` viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><!--` + notice + `-->` + shape + `</svg>`, nil
}

func iconDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 0
			if a[i] != b[j] {
				cost = 1
			}
			old := row[j+1]
			row[j+1] = min(old+1, row[j]+1, diagonal+cost)
			diagonal = old
		}
	}
	return row[len(b)]
}

var pictureElements = set("svg g path rect circle ellipse line polyline polygon text tspan defs marker lineargradient radialgradient stop title desc use clippath pattern symbol")

// CleanPictureSVG reuses the frame's attribute policy, but admits only inert SVG.
// Standalone pictures must stay safe when downloaded and opened outside a frame.
func CleanPictureSVG(source string, width, height int) (string, error) {
	if len(source) > 64<<10 {
		return "", fmt.Errorf("use at most 64 KiB of SVG")
	}
	decoder := xml.NewDecoder(strings.NewReader(source))
	var out strings.Builder
	depth := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("send a well-formed SVG")
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if depth == 0 && (name != "svg" || out.Len() != 0) {
				return "", fmt.Errorf("send one SVG document")
			}
			attrs := map[string]string{}
			if name == "ab-icon" {
				for _, attr := range t.Attr {
					attrs[attr.Name.Local] = attr.Value
				}
				icon, err := diagramIcon(attrs)
				if err != nil {
					return "", err
				}
				out.WriteString(icon)
				if err := decoder.Skip(); err != nil {
					return "", fmt.Errorf("send a well-formed SVG")
				}
				continue
			}
			if !pictureElements[name] {
				if err := decoder.Skip(); err != nil {
					return "", fmt.Errorf("send a well-formed SVG")
				}
				continue
			}
			out.WriteString("<" + pictureElementName(name))
			if depth == 0 {
				fmt.Fprintf(&out, ` xmlns="http://www.w3.org/2000/svg" width="%d" height="%d"`, width, height)
			}
			for _, attr := range t.Attr {
				key := strings.ToLower(attr.Name.Local)
				if depth == 0 && (key == "width" || key == "height") {
					continue
				}
				if key == "xmlns" || attr.Name.Space == "xmlns" || key == "style" || handler.MatchString(key) || strings.Contains(attr.Value, `\`) {
					continue
				}
				if key, value, ok := cleanAttr(name, key, attr.Value, true); ok {
					fmt.Fprintf(&out, ` %s="%s"`, key, esc(value))
				}
			}
			out.WriteByte('>')
			depth++
		case xml.EndElement:
			out.WriteString("</" + pictureElementName(strings.ToLower(t.Name.Local)) + ">")
			depth--
		case xml.CharData:
			if depth > 0 {
				out.WriteString(esc(string(t)))
			}
		}
		if depth > depthLimit || out.Len() > outputLimit {
			return "", fmt.Errorf("the picture is too complex; simplify the SVG")
		}
	}
	if depth != 0 || out.Len() == 0 {
		return "", fmt.Errorf("send one SVG document")
	}
	return out.String(), nil
}

func pictureElementName(name string) string {
	if cased := svgCase[name]; cased != "" {
		return cased
	}
	return name
}

// Logical coordinates only. The rendered width follows the containing section.
const chartWidth, chartHeight = 520.0, 180.0

func num(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

func short(label string, limit int) string {
	r := []rune(label)
	if len(r) <= limit {
		return label
	}
	return string(r[:limit-1]) + "…"
}

// scale returns the axis bounds: zero, and the data's own extremes kept to two
// significant figures (12 stays 12, 1234 becomes 1300), as the design draws them.
func scale(points []point) (low, high float64) {
	for _, p := range points {
		for _, v := range p.values {
			low, high = math.Min(low, v), math.Max(high, v)
		}
	}
	round := func(v float64) float64 {
		if v <= 0 {
			return 0
		}
		unit := math.Pow(10, math.Floor(math.Log10(v))-1)
		return math.Ceil(v/unit-1e-9) * unit
	}
	low, high = -round(-low), round(high)
	if low == 0 {
		low = 0 // never -0 on the axis
	}
	if high == low {
		high = low + 1
	}
	return low, high
}

func axis(b *strings.Builder, low, high, top, bottom, left, right float64) func(float64) float64 {
	y := func(v float64) float64 { return bottom - (v-low)/(high-low)*(bottom-top) }
	b.WriteString(`<g class="ab-grid">`)
	for _, v := range []float64{low, (low + high) / 2, high} {
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s"/>`, num(left), num(y(v)), num(right), num(y(v)))
	}
	b.WriteString(`</g><g class="ab-axis" text-anchor="end">`)
	for _, v := range []float64{low, (low + high) / 2, high} {
		fmt.Fprintf(b, `<text x="%s" y="%s">%s</text>`, num(left-8), num(y(v)+4), esc(strconv.FormatFloat(math.Round(v*1e6)/1e6, 'g', 6, 64)))
	}
	b.WriteString(`</g>`)
	if low < 0 {
		fmt.Fprintf(b, `<line class="ab-zero" x1="%s" y1="%s" x2="%s" y2="%s"/>`, num(left), num(y(0)), num(right), num(y(0)))
	}
	return y
}

// Key each point to a wrapping HTML legend. Dense axes need only occasional ticks.
func labels(b *strings.Builder, points []point, at func(int) float64, y, room float64) {
	b.WriteString(`<g class="ab-label" text-anchor="middle">`)
	for i := 0; i < len(points); i += max(1, int(math.Ceil(22/room))) {
		fmt.Fprintf(b, `<text x="%s" y="%s">%d</text>`, num(at(i)), num(y), i+1)
	}
	b.WriteString(`</g>`)
}

func open(b *strings.Builder, width, height float64, label string) {
	fmt.Fprintf(b, `<svg class="ab-svg" viewBox="0 0 %s %s" role="img" aria-label="%s">`, num(width), num(height), esc(label))
}

func barSVG(points []point) string {
	var b strings.Builder
	width := chartWidth
	open(&b, width, chartHeight, "bar chart")
	low, high := scale(points)
	left, right, top, bottom := 48.0, width-8, 12.0, chartHeight-28
	y := axis(&b, low, high, top, bottom, left, right)
	slot := (right - left) / float64(len(points))
	series := len(points[0].values)
	bar := math.Min(56, slot*0.7/float64(series))
	for s := 0; s < series; s++ {
		fmt.Fprintf(&b, `<g class="ab-s%d">`, s+1)
		for i, p := range points {
			v := p.values[s]
			x := left + slot*float64(i) + (slot-bar*float64(series))/2 + bar*float64(s)
			y0, y1 := y(math.Max(v, 0)), y(math.Min(v, 0))
			fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="2"><title>%s: %s</title></rect>`,
				num(x), num(y0), num(bar), num(math.Max(y1-y0, 0)), esc(p.label), esc(strconv.FormatFloat(v, 'f', -1, 64)))
		}
		b.WriteString(`</g>`)
	}
	labels(&b, points, func(i int) float64 { return left + slot*(float64(i)+0.5) }, chartHeight-8, slot)
	b.WriteString(`</svg>`)
	return b.String()
}

func lineSVG(points []point) string {
	var b strings.Builder
	width := chartWidth
	open(&b, width, chartHeight, "line chart")
	low, high := scale(points)
	left, right, top, bottom := 48.0, width-12, 12.0, chartHeight-28
	y := axis(&b, low, high, top, bottom, left, right)
	step := 0.0
	if len(points) > 1 {
		step = (right - left - 16) / float64(len(points)-1)
	}
	at := func(i int) float64 { return left + 8 + step*float64(i) }
	for s := range points[0].values {
		var path []string
		for i, p := range points {
			path = append(path, num(at(i))+","+num(y(p.values[s])))
		}
		fmt.Fprintf(&b, `<g class="ab-s%d"><polyline class="ab-line" points="%s"/>`, s+1, strings.Join(path, " "))
		if len(points) <= 24 {
			for i, p := range points {
				fmt.Fprintf(&b, `<circle cx="%s" cy="%s" r="3"><title>%s: %s</title></circle>`, num(at(i)), num(y(p.values[s])), esc(p.label), esc(strconv.FormatFloat(p.values[s], 'f', -1, 64)))
			}
		}
		b.WriteString(`</g>`)
	}
	labels(&b, points, at, chartHeight-8, math.Max(step, 1))
	b.WriteString(`</svg>`)
	return b.String()
}

func pieSVG(points []point) string {
	var b strings.Builder
	total := 0.0
	for _, p := range points {
		total += math.Max(p.values[0], 0)
	}
	open(&b, 180, 180, "pie chart")
	cx, cy, r := 90.0, 90.0, 88.0
	angle := -math.Pi / 2
	for i, p := range points {
		v := math.Max(p.values[0], 0)
		if total <= 0 || v <= 0 {
			continue
		}
		sweep := v / total * 2 * math.Pi
		class := fmt.Sprintf("ab-p%d", i%8+1)
		if sweep >= 2*math.Pi-1e-9 {
			fmt.Fprintf(&b, `<circle class="%s" cx="%s" cy="%s" r="%s"/>`, class, num(cx), num(cy), num(r))
		} else {
			x0, y0 := cx+r*math.Cos(angle), cy+r*math.Sin(angle)
			x1, y1 := cx+r*math.Cos(angle+sweep), cy+r*math.Sin(angle+sweep)
			large := 0
			if sweep > math.Pi {
				large = 1
			}
			fmt.Fprintf(&b, `<path class="%s" d="M%s %sL%s %sA%s %s 0 %d 1 %s %sZ"><title>%s</title></path>`, class,
				num(cx), num(cy), num(x0), num(y0), num(r), num(r), large, num(x1), num(y1), esc(p.label))
		}
		angle += sweep
	}
	b.WriteString(`</svg><div class="ab-legend">`)
	for i, p := range points {
		share := 0.0
		if total > 0 {
			share = math.Max(p.values[0], 0) / total * 100
		}
		fmt.Fprintf(&b, `<span><svg width="10" height="10"><rect class="ab-p%d" width="10" height="10" rx="2"/></svg> %s %s · %s%%</span>`, i%8+1, esc(p.label), num(p.values[0]), num(share))
	}
	b.WriteString(`</div>`)
	return b.String()
}

type edge struct {
	from, to int
	label    string
}

// diagram reads one "A -> B : label" per line and lays the boxes out by depth, left to
// right; a second, top-to-bottom drawing replaces it when the frame is narrow.
func (w *writer) diagram(body string) {
	var names []string
	index := map[string]int{}
	node := func(name string) int {
		if at, ok := index[name]; ok {
			return at
		}
		index[name] = len(names)
		names = append(names, name)
		return len(names) - 1
	}
	var edges []edge
	for n, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		label := ""
		if before, after, ok := strings.Cut(line, " : "); ok {
			line, label = before, strings.TrimSpace(after)
		} else if before, after, ok := strings.Cut(line, ":"); ok && strings.Contains(before, ">") {
			line, label = before, strings.TrimSpace(after)
		}
		arrow := ""
		for _, a := range []string{"-->", "->", "→"} {
			if strings.Contains(line, a) {
				arrow = a
				break
			}
		}
		if arrow == "" {
			w.fail("diagram", fmt.Sprintf("line %d is not \"A -> B : label\"", n+1))
			return
		}
		parts := strings.Split(line, arrow)
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
			if parts[i] == "" {
				w.fail("diagram", fmt.Sprintf("line %d has an arrow with no box on one side", n+1))
				return
			}
		}
		for i := 0; i+1 < len(parts); i++ {
			l := ""
			if i == len(parts)-2 {
				l = label
			}
			edges = append(edges, edge{from: node(parts[i]), to: node(parts[i+1]), label: l})
		}
		if len(names) > 24 || len(edges) > 40 {
			w.fail("diagram", "at most 24 boxes and 40 arrows")
			return
		}
	}
	if len(edges) == 0 {
		w.fail("diagram", "it has no \"A -> B\" lines")
		return
	}
	// depth: the longest chain of arrows that leads to a box, ignoring arrows back
	depth := make([]int, len(names))
	for range names {
		for _, e := range edges {
			if e.from < e.to && depth[e.to] < depth[e.from]+1 {
				depth[e.to] = depth[e.from] + 1
			}
		}
	}
	columns := map[int][]int{}
	deepest := 0
	for i, d := range depth {
		columns[d] = append(columns[d], i)
		deepest = max(deepest, d)
	}
	tallest := 0
	for _, c := range columns {
		tallest = max(tallest, len(c))
	}
	if !w.modern || tallest > 2 || !w.flow(names, edges, depth, columns, deepest, tallest) {
		w.write(`<figure class="ab-diagram">`)
		w.write(diagramSVG(names, edges, depth, columns, deepest, tallest, false))
		w.write(diagramSVG(names, edges, depth, columns, deepest, tallest, true))
		w.write(`</figure>`)
	}
	var said []string
	for _, e := range edges {
		s := names[e.from] + " → " + names[e.to]
		if e.label != "" {
			s += " (" + e.label + ")"
		}
		said = append(said, s)
	}
	w.say("Diagram: " + strings.Join(said, "; ") + ".")
}

func edgeLines(label string) []string {
	r := []rune(label)
	if len(r) <= 12 {
		return []string{label}
	}
	mid := len(r) / 2
	for d := 0; d < mid; d++ {
		for _, i := range []int{mid - d, mid + d} {
			if r[i] == ' ' {
				return []string{string(r[:i]), string(r[i+1:])}
			}
		}
	}
	return []string{string(r[:mid]), string(r[mid:])}
}

func diagramSVG(names []string, edges []edge, depth []int, columns map[int][]int, deepest, tallest int, down bool) string {
	const boxW, boxH = 112.0, 40.0
	gapA, gapB := 84.0, 24.0 // along the flow, across it
	if down {
		gapA, gapB = 48, 16
	}
	labelWidth := 0.0
	for _, e := range edges {
		for _, line := range edgeLines(e.label) {
			labelWidth = max(labelWidth, 8*float64(len([]rune(line))))
		}
	}
	if !down {
		gapA = max(gapA, labelWidth+16)
	}
	type pos struct{ x, y float64 }
	place := make([]pos, len(names))
	var span float64
	if down {
		span = float64(tallest)*(boxW+gapB) - gapB
	} else {
		span = float64(tallest)*(boxH+gapB) - gapB
	}
	for d := 0; d <= deepest; d++ {
		col := columns[d]
		var size float64
		if down {
			size = float64(len(col))*(boxW+gapB) - gapB
		} else {
			size = float64(len(col))*(boxH+gapB) - gapB
		}
		start := (span - size) / 2
		for k, i := range col {
			if down {
				place[i] = pos{x: 8 + start + float64(k)*(boxW+gapB), y: 8 + float64(d)*(boxH+gapA)}
			} else {
				place[i] = pos{x: 8 + float64(d)*(boxW+gapA), y: 18 + start + float64(k)*(boxH+gapB)}
			}
		}
	}
	room, side := 0.0, 0.0 // a bent arrow passes the boxes by half its bend, and its label beside it
	for _, e := range edges {
		if depth[e.to]-depth[e.from] != 1 {
			room = (boxH*1.2+24)/2 - boxH/2 + 22
			side = 32
		}
	}
	width, height := 16+float64(deepest+1)*(boxW+gapA)-gapA, 36+span+room
	class := "ab-dh"
	if down {
		width, height = 16+span+side, 16+float64(deepest+1)*(boxH+gapA)-gapA
		class = "ab-dv"
	}
	left, top := 0.0, 0.0
	if down {
		left = side + labelWidth/2
		width += left + labelWidth + 10
	} else {
		top = room
		height += top
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="ab-svg %s" viewBox="-%s -%s %s %s" style="max-width:%spx" role="img" aria-label="diagram">`, class, num(left), num(top), num(width), num(height), num(width))
	b.WriteString(`<defs><marker id="` + class + `-ar" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path class="ab-arrowhead" d="M0 0L10 5L0 10z"/></marker></defs>`)
	b.WriteString(`<g class="ab-edges">`)
	var texts strings.Builder
	for _, e := range edges {
		a, z := place[e.from], place[e.to]
		var x0, y0, x1, y1 float64
		if down {
			x0, y0, x1, y1 = a.x+boxW/2, a.y+boxH, z.x+boxW/2, z.y
			if z.y <= a.y {
				y0, y1 = a.y, z.y+boxH
			}
		} else {
			x0, y0, x1, y1 = a.x+boxW, a.y+boxH/2, z.x, z.y+boxH/2
			if z.x <= a.x {
				x0, x1 = a.x, z.x+boxW
			}
		}
		if e.from == e.to {
			continue
		}
		mx, my := (x0+x1)/2, (y0+y1)/2
		if steps := depth[e.to] - depth[e.from]; steps != 1 {
			// an arrow back, sideways or past a column bends around the boxes
			bend := boxH*1.2 + 24
			if steps > 1 {
				bend = -bend
			}
			if down {
				// to the right, its outermost point clear of the boxes' edge
				if bend < 0 {
					mx += boxW + 28
				} else {
					mx -= boxW + 28
				}
			} else {
				my -= bend
			}
			fmt.Fprintf(&b, `<path d="M%s %sQ%s %s %s %s" marker-end="url(#%s-ar)"/>`, num(x0), num(y0), num(mx), num(my), num(x1), num(y1), class)
		} else {
			fmt.Fprintf(&b, `<path d="M%s %sL%s %s" marker-end="url(#%s-ar)"/>`, num(x0), num(y0), num(x1-0.5), num(y1), class)
		}
		if e.label != "" {
			lines := edgeLines(e.label)
			lx, ly := mx, my-5
			steps := depth[e.to] - depth[e.from]
			if down {
				lx, ly = (x0+x1)/2+6, my+4
				if steps != 1 {
					lx = ((x0+x1)/2+mx)/2 + 6
				}
				ly -= float64(len(lines)-1) * 7
			} else if steps != 1 {
				ly = ((y0+y1)/2 + my) / 2
				if steps > 1 {
					ly += 14
				} else {
					ly -= 6 + 14*float64(len(lines)-1)
				}
			} else {
				ly -= 14 * float64(len(lines)-1)
			}
			if down {
				fmt.Fprintf(&texts, `<text text-anchor="start" x="%s" y="%s">`, num(lx), num(ly))
			} else {
				fmt.Fprintf(&texts, `<text x="%s" y="%s">`, num(lx), num(ly))
			}
			texts.WriteString(esc(lines[0]))
			if len(lines) > 1 {
				fmt.Fprintf(&texts, `<tspan x="%s" dy="14"> %s</tspan>`, num(lx), esc(lines[1]))
			}
			texts.WriteString("</text>")
		}
	}
	b.WriteString(`</g><g class="ab-box">`)
	for i := range names {
		p := place[i]
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="8"/>`, num(p.x), num(p.y), num(boxW), num(boxH))
	}
	b.WriteString(`</g><g class="ab-boxtext" text-anchor="middle">`)
	for i, name := range names {
		p := place[i]
		fmt.Fprintf(&b, `<text x="%s" y="%s"><title>%s</title>%s</text>`, num(p.x+boxW/2), num(p.y+boxH/2+5), esc(name), esc(short(name, 14)))
	}
	b.WriteString(`</g><g class="ab-edgetext" text-anchor="middle">` + texts.String() + `</g></svg>`)
	return b.String()
}
