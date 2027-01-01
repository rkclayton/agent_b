package frame

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Allocate each gap for its own labels. Non-adjacent links need the outer
// routing lane of the original diagram renderer.
func (w *writer) flow(names []string, edges []edge, depth []int, columns map[int][]int, deepest, tallest int) bool {
	gaps := make([]int, deepest)
	for i := range gaps {
		gaps[i] = 76
	}
	for _, e := range edges {
		a, b := depth[e.from], depth[e.to]
		if abs := math.Abs(float64(a - b)); abs != 1 {
			return false
		}
		i := min(a, b)
		gaps[i] = max(gaps[i], utf8.RuneCountInString(e.label)*7+20)
	}
	box := 88
	for _, s := range names {
		box = max(box, 8*utf8.RuneCountInString(s)+16)
	}
	if box > 136 {
		return false
	}
	xs := []int{box/2 + 4}
	for _, g := range gaps {
		xs = append(xs, xs[len(xs)-1]+box+g)
	}
	width := xs[deepest] + box/2 + 4
	key := fmt.Sprintf("flow%d", w.filled)
	fmt.Fprintf(&w.out, `<figure class="ab-diagram %s"><style>@container (width < %dpx){.%s .ab-dh{display:none}.%s .ab-dv{display:block}}</style>`, key, width, key, key)
	for _, down := range []bool{false, true} {
		kind := "ab-dh"
		sw, sh := width, 100*tallest
		if down {
			kind = "ab-dv"
			sw, sh = 304, 116*deepest+54
		}
		id := key + kind
		fmt.Fprintf(&w.out, `<svg class="ab-svg %s" viewBox="0 0 %d %d" style="max-width:%dpx" role="img" aria-label="diagram"><defs><marker id="%s" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path class="ab-arrowhead" d="M0 0L10 5L0 10z"/></marker></defs>`, kind, sw, sh, sw, id)
		type position struct{ x, y int }
		places := make([]position, len(names))
		for d, col := range columns {
			for i, n := range col {
				offset := 2*i - len(col) + 1
				places[n] = position{xs[d], sh/2 + offset*50}
				if down {
					places[n] = position{sw/2 + offset*76, 27 + d*116}
				}
			}
		}
		w.write(`<g class="ab-edges">`)
		var labels strings.Builder
		for _, e := range edges {
			a, b := places[e.from], places[e.to]
			back := depth[e.from] > depth[e.to]
			dir, dash, shift := 1, "", 0
			if back {
				dir, dash, shift = -1, ` stroke-dasharray="4 4"`, -10
			} else {
				for _, other := range edges {
					if other.from == e.to && other.to == e.from {
						shift = 10
					}
				}
			}
			var c, d position
			if down {
				a.y += dir * 19
				b.y -= dir * 19
				a.x += shift
				b.x += shift
				c = position{a.x, (a.y + b.y) / 2}
				d = position{b.x, c.y}
			} else {
				a.x += dir * box / 2
				b.x -= dir * box / 2
				a.y += shift
				b.y += shift
				c = position{(a.x + b.x) / 2, a.y}
				d = position{c.x, b.y}
			}
			fmt.Fprintf(&w.out, `<path d="M%d %dC%d %d %d %d %d %d"%s marker-end="url(#%s)"/>`, a.x, a.y, c.x, c.y, d.x, d.y, b.x, b.y, dash, id)
			if e.label == "" {
				continue
			}
			x, y := (a.x+b.x)/2, (a.y+b.y)/2
			lines := []string{e.label}
			if down {
				if shift != 0 {
					y += dir * 14
				}
				if utf8.RuneCountInString(e.label) > 16 {
					lines = edgeLines(e.label)
				}
			} else if shift != 0 {
				y += dir * 9
			} else {
				y -= 11
			}
			for i, line := range lines {
				ly := y + 14*i - 7*(len(lines)-1)
				fmt.Fprintf(&labels, `<text x="%d" y="%d">%s</text>`, x, ly+4, esc(line))
			}
		}
		w.write(`</g><g class="ab-box">`)
		for _, p := range places {
			fmt.Fprintf(&w.out, `<rect x="%d" y="%d" width="%d" height="38" rx="8"/>`, p.x-box/2, p.y-19, box)
		}
		w.write(`</g><g class="ab-boxtext" text-anchor="middle">`)
		for i, p := range places {
			fmt.Fprintf(&w.out, `<text x="%d" y="%d">%s</text>`, p.x, p.y+5, esc(names[i]))
		}
		w.write(`</g><g class="ab-edgetext" text-anchor="middle">` + labels.String() + `</g></svg>`)
	}
	w.write(`</figure>`)
	return true
}
