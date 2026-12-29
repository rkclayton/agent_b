package recallquery

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

func ShortLine(s string, n int) string {
	if len(s) > 4*n {
		s = s[:4*n]
	}
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}

// Outline reads only the first level. Plain output keeps its first line.
func Outline(s string, n int) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	fallback := ShortLine(first, n)
	if !strings.HasPrefix(first, "{") && !strings.HasPrefix(first, "[") {
		return fallback
	}
	d := json.NewDecoder(strings.NewReader(s))
	t, err := d.Token()
	if err != nil {
		return fallback
	}
	if t == json.Delim('[') {
		return "array"
	}
	var keys []string
	for d.More() && len(keys) < 8 {
		k, err := d.Token()
		if err != nil {
			return fallback
		}
		keys = append(keys, ShortLine(fmt.Sprint(k), n))
		if len(strings.Join(keys, ", ")) >= n {
			break
		}
		var ignore json.RawMessage
		if d.Decode(&ignore) != nil {
			return fallback
		}
	}
	if len(keys) == 0 {
		return fallback
	}
	return ShortLine(strings.Join(keys, ", "), n)
}

// resultLines visits JSON leaves in wire order so even minified arrays have
// stable paths. Plain output is streamed by line. No index of the body is kept.
func resultLines(s string, visit func(string)) {
	t := strings.TrimSpace(s)
	if len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid([]byte(t)) {
		d := json.NewDecoder(strings.NewReader(t))
		d.UseNumber()
		var walk func(string, int)
		walk = func(path string, depth int) {
			if depth >= 64 {
				var body json.RawMessage
				if d.Decode(&body) == nil {
					visit(path + " = " + string(body))
				}
				return
			}
			v, err := d.Token()
			if err != nil {
				return
			}
			switch v {
			case json.Delim('{'):
				for d.More() {
					key, _ := d.Token()
					p := path
					if p != "" {
						p += "."
					}
					walk(ShortLine(p+fmt.Sprint(key), 192), depth+1)
				}
				_, _ = d.Token()
			case json.Delim('['):
				for i := 0; d.More(); i++ {
					walk(fmt.Sprintf("%s[%d]", path, i), depth+1)
				}
				_, _ = d.Token()
			default:
				visit(fmt.Sprintf("%s = %v", path, v))
			}
		}
		walk("", 0)
		return
	}
	for line := range strings.SplitSeq(s, "\n") {
		visit(line)
	}
}

// Evidence ranks lines using the same word and phrase scores as chat search.
// Keep the best excerpt and up to two additional matches, with adjacent lines.
func (q *Query) Evidence(s string) []string {
	type hit struct {
		score, index int
		lines        []string
	}
	var best []hit
	var before string
	index := 0
	resultLines(s, func(line string) {
		index++
		brief := ShortLine(line, 120)
		for i, h := range best {
			if h.index+1 == index && brief != "" {
				best[i].lines = append(h.lines, brief)
			}
		}
		match := q.Match(line)
		if match.Score > 0 {
			pos := 0
			for pos < len(best) && best[pos].score >= match.Score {
				pos++
			}
			if pos < 3 {
				excerpt := ShortLine(line, 260)
				if utf8.RuneCountInString(line) > 260 && len(match.Lines) > 0 {
					excerpt = ShortLine(line, 64) + " … " + ShortLine(match.Lines[0], 220)
				}
				lines := []string{excerpt}
				if before != "" {
					lines = []string{before, excerpt}
				}
				best = append(best, hit{})
				copy(best[pos+1:], best[pos:])
				best[pos] = hit{match.Score, index, lines}
				best = best[:min(len(best), 3)]
			}
		}
		before = brief
	})
	var out []string
	for _, h := range best {
		if h.score < best[0].score && best[0].score >= len(q.Words) {
			break
		}
		for _, line := range h.lines {
			duplicate := false
			for _, seen := range out {
				if seen == line {
					duplicate = true
					break
				}
			}
			if !duplicate {
				out = append(out, line)
			}
		}
	}
	return out
}
