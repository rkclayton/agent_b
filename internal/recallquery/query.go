// Package recallquery scores visible text without changing its spelling.
package recallquery

import (
	"bufio"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Query struct {
	Words  []string
	keys   []string
	phrase string
}

func normalize(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}
func New(raw string) *Query {
	q := &Query{phrase: strings.ToLower(strings.TrimSpace(raw))}
	seen := map[string]bool{}
	for _, w := range strings.Fields(raw) {
		k := normalize(w)
		if k == "" {
			k = w
		}
		if !seen[k] {
			seen[k] = true
			q.Words = append(q.Words, w)
			q.keys = append(q.keys, k)
		}
	}
	return q
}

type Match struct {
	Score int
	Found []bool
	Lines []string
	// Start is the original byte position of the first match in a single message.
	Start int
}

func (q *Query) Match(s string) Match {
	m := Match{}
	q.Add(&m, s)
	return m
}

// Add lets a record be searched in bounded chunks. A phrase outranks every
// combination of individual words. A repeated word contributes only once.
func (q *Query) Add(m *Match, s string) {
	lower := strings.ToLower(s)
	folded := lower
	if strings.ContainsAny(lower, "-_") {
		folded = normalize(lower)
	}
	exact := strings.Index(lower, q.phrase)
	for i, k := range q.keys {
		if m.Found != nil && m.Found[i] {
			continue
		}
		source := folded
		if strings.Trim(k, "-_") == "" {
			source = lower
		}
		at := strings.Index(source, k)
		if at < 0 {
			continue
		}
		if m.Found == nil {
			m.Found = make([]bool, len(q.keys))
		}
		m.Found[i] = true
		m.Score++
		if len(m.Lines) >= 4 {
			continue
		}
		pos := originalPosition(s, source, at, source != lower)
		if m.Score == 1 {
			m.Start = pos
		}
		m.line(s, pos)
	}
	if exact >= 0 && q.phrase != "" && m.Score <= len(q.keys) {
		m.Score = len(q.keys) + 1
		m.Start = originalPosition(s, lower, exact, false)
		m.Lines = nil
		m.line(s, m.Start)
	}
}

func originalPosition(raw, folded string, start int, stripped bool) int {
	if !stripped && len(raw) == len(folded) {
		return start
	}
	for i, r := range raw {
		if stripped && (r == '-' || r == '_') {
			continue
		}
		if start <= 0 {
			return i
		}
		start -= utf8.RuneLen(unicode.ToLower(r))
	}
	return len(raw)
}

func (m *Match) line(s string, at int) {
	left, right := at, at
	for i := 0; i < 96 && left > 0 && s[left-1] != '\n'; i++ {
		_, n := utf8.DecodeLastRuneInString(s[:left])
		left -= n
	}
	for i := 0; i < 256 && right < len(s) && s[right] != '\n'; i++ {
		_, n := utf8.DecodeRuneInString(s[right:])
		right += n
	}
	text := strings.TrimSpace(s[left:right])
	for _, line := range m.Lines {
		if text == line {
			return
		}
	}
	if text != "" {
		m.Lines = append(m.Lines, strings.Clone(text))
	}
}

// Scan keeps only a line fragment plus query overlap, including for long
// single-line records. Words on separate lines count toward the same result.
func (q *Query) Scan(reader *bufio.Reader, m *Match) error {
	var overlap string
	for {
		block, err := reader.ReadSlice('\n')
		text := overlap + string(block)
		end := len(text)
		if err == bufio.ErrBufferFull {
			for end > 0 && end > len(text)-utf8.UTFMax && !utf8.RuneStart(text[end-1]) {
				end--
			}
			if end > 0 && !utf8.FullRuneInString(text[end-1:]) {
				end--
			} else {
				end = len(text)
			}
		}
		q.Add(m, text[:end])
		switch err {
		case nil:
			overlap = ""
		case bufio.ErrBufferFull:
			start := max(0, end-2*len(q.phrase)-utf8.UTFMax)
			for start > 0 && !utf8.RuneStart(text[start]) {
				start--
			}
			overlap = strings.Clone(text[start:])
		case io.EOF:
			return nil
		default:
			return err
		}
	}
}
