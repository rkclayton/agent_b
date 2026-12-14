package projection

import (
	"regexp"
	"strings"
	"unicode"
)

const lastSaidLimit = 120

var nonProseLine = regexp.MustCompile(`(?i)[\\/\x60]|^\s*(?:[>$#|]|[a-z]+>)|(?:^|[\s"'(])[\w.-]+\.[a-z0-9_-]{1,16}(?:\W|$)|^\s*(?:cd|dir|ls|git|curl|wget|ssh|scp|npm|node|python|cmd|pwsh|powershell|set-content|get-content|write-output)(?:\s+|$)|^\s*go\s+(?:build|run|test|vet|fmt|mod|install|get|list|env)(?:\s+|$)`)

func lastSaidLine(text string) string {
	if len(text) > 4096 || strings.Count(text, "\x60\x60\x60")%2 != 0 || strings.Count(text, "\x7e\x7e\x7e")%2 != 0 {
		return ""
	}
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	if line := strings.LastIndexFunc(text, func(value rune) bool {
		return value == '\n' || value == '\r' || value == '\u2028' || value == '\u2029'
	}); line >= 0 {
		text = text[line:]
	}
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "\x7e\x7e\x7e") || nonProseLine.MatchString(text) || strings.ContainsFunc(text, unicode.IsControl) {
		return ""
	}
	count := 0
	for index := range text {
		if count == lastSaidLimit {
			return strings.Clone(strings.TrimRightFunc(text[:index], unicode.IsSpace))
		}
		count++
	}
	return strings.Clone(text)
}

func (snapshot *Snapshot) rememberLastSaid(item ChatEntry) bool {
	// Only user-visible conversation, never projected tool output or a scheduled prompt.
	if item.Type != "user" && (item.Type != "agent" || !item.Done || len(item.ToolCallIDs) != 0) ||
		item.Type == "user" && snapshot.Origin == "scheduled" {
		return false
	}
	line := lastSaidLine(item.Text)
	if line == "" {
		return false
	}
	snapshot.LastSaid, snapshot.lastSaidKey = line, item.Key
	return true
}

func (snapshot *Snapshot) recoverLastSaid() {
	snapshot.LastSaid, snapshot.lastSaidKey = "", ""
	for index := len(snapshot.Chat) - 1; index >= 0; index-- {
		if snapshot.rememberLastSaid(snapshot.Chat[index]) {
			return
		}
	}
}
