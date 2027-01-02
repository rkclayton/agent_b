package tools

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type outputSaverKey struct{}

// WithOutputSaver lets the chat retain the original bytes before console
// escape removal, UTF-8 repair and head/tail selection.
func WithOutputSaver(ctx context.Context, save func(string) (string, error)) context.Context {
	return context.WithValue(ctx, outputSaverKey{}, save)
}

func badOutputRune(r rune) bool {
	return r == utf8.RuneError || unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' && r != '\x1b'
}

// PowerShell can emit UTF-16 with a byte-order mark, or plain UTF-16LE
// to a pipe. Require a consistent zero lane for unmarked text.
func consoleUTF16(raw string) (string, bool) {
	if len(raw) < 2 || len(raw)%2 != 0 {
		return "", false
	}
	start, low := 0, 0
	switch raw[:2] {
	case "\xff\xfe":
		start = 2
	case "\xfe\xff":
		start, low = 2, 1
	default:
		if len(raw) < 4 || !strings.ContainsRune(raw, 0) {
			return "", false
		}
		zeros := 0
		for i := 1; i < len(raw); i += 2 {
			if raw[i] == 0 {
				zeros++
			}
			if raw[i] == 0 && raw[i-1] == 0 {
				return "", false
			}
		}
		if zeros*4 < len(raw) {
			return "", false
		}
	}
	var b strings.Builder
	unit := func(i int) rune { return rune(raw[i+low]) | rune(raw[i+1-low])<<8 }
	for i := start; i < len(raw); i += 2 {
		r := unit(i)
		if utf16.IsSurrogate(r) {
			if i+3 >= len(raw) {
				return "", false
			}
			r = utf16.DecodeRune(r, unit(i+2))
			i += 2
		}
		if badOutputRune(r) {
			return "", false
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// OutputText leaves normal text alone. A mixed result keeps its clean
// leading and trailing lines and stores the entire byte sequence once.
func OutputText(raw string, save func(string) (string, error)) string {
	if decoded, ok := consoleUTF16(raw); ok {
		return decoded
	}
	start, end := -1, 0
	bad, total := 0, 0
	for i, r := range raw {
		total++
		if badOutputRune(r) {
			if start < 0 {
				start = i
			}
			end = i + 1
			bad++
		}
	}
	if start < 0 || bad*2 <= total && !strings.ContainsRune(raw, 0) {
		return raw
	}
	left := strings.LastIndexByte(raw[:start], '\n') + 1
	right := len(raw)
	if i := strings.IndexByte(raw[end:], '\n'); i >= 0 {
		right = end + i
	}
	// Keep text immediately beside a run of NULs in an otherwise
	// printable line, without exposing fragments of an opaque binary line.
	if bad*2 <= total && strings.Count(raw[start:end], "\x00") == end-start {
		left, right = start, end
	}
	path, err := save(raw)
	note := fmt.Sprintf("[binary output: %d bytes saved at %s]", len(raw), path)
	if err != nil {
		note = fmt.Sprintf("[binary output: %d bytes, save failed: %v]", len(raw), err)
	}
	return raw[:left] + note + raw[right:]
}
