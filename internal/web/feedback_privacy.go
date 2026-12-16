package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var feedbackSecrets = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY|\b(?:(?:gh[pousr]_\w{30,})|(?:github_pat_\w{30,})|(?:sk-[a-z0-9_-]{20,})|(?:AKIA[0-9A-Z]{16})|(?:AIza[A-Za-z0-9_-]{35})|(?:xox[abprs]-[a-z0-9-]{10,})|(?:eyJ[a-z0-9_-]{8,}\.eyJ[a-z0-9_-]{8,}\.)|(?:[a-f0-9]{40,}\b))|\b(?:bearer|basic)\s+[A-Za-z0-9._~+/=-]{20,}|\b(?:password|passwd|secret|api[_-]?key|access[_-]?token)\s*[:=]\s*\S{6,}|[a-z][a-z0-9+.-]*://[^\s/@]+:[^\s/@]+@`)

var feedbackPrivateText = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s<>()\[\]"']+`),
	regexp.MustCompile(`(?i)(?:[A-Z]:[\\/]|\\\\)[^\r\n<>()\[\]"']+`),
	regexp.MustCompile(`/[\p{L}\p{N}_.~+-][^\s<>()\[\]"']*`),
	regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)+`),
	regexp.MustCompile(`(?i)\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b|\b[a-f0-9]{1,4}:[a-f0-9:]+:[a-f0-9:]*|::[a-f0-9:]*`),
	regexp.MustCompile(`@[a-zA-Z][a-zA-Z0-9_.-]*`),
	regexp.MustCompile(`(?im)^\s*(?:system|developer|reasoning|tool(?: result| payload)?|authorization)\s*:[^\r\n]*`),
}

func reviewFeedbackContent(w http.ResponseWriter, body feedbackContent) (comment, excerpt string, ok bool) {
	if len(body.Comment) > 2048 || len(body.Excerpt) > 8192 {
		writeFeedbackError(w, http.StatusRequestEntityTooLarge, "too_large")
		return "", "", false
	}
	if strings.TrimSpace(body.Excerpt) != "" && !body.ExcerptOK {
		writeFeedbackError(w, http.StatusUnprocessableEntity, "consent_required")
		return "", "", false
	}
	if body.ExcerptOK && strings.TrimSpace(body.Excerpt) == "" || !body.Diagnostics && strings.TrimSpace(body.Comment) == "" && strings.TrimSpace(body.Excerpt) == "" {
		writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
		return "", "", false
	}
	for _, field := range []string{body.Comment, body.Excerpt} {
		if strings.ContainsFunc(field, feedbackControl) {
			writeFeedbackError(w, http.StatusBadRequest, "invalid_payload")
			return "", "", false
		}
		if feedbackSecrets.MatchString(field) {
			writeFeedbackError(w, http.StatusUnprocessableEntity, "secret_detected")
			return "", "", false
		}
	}
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	accounts := []string{os.Getenv("USERNAME"), os.Getenv("USER"), host}
	if home != "" {
		accounts = append(accounts, filepath.Base(home))
	}
	comment, excerpt = redactFeedback(body.Comment, accounts), redactFeedback(body.Excerpt, accounts)
	if len(comment) > 2048 || len(excerpt) > 8192 {
		writeFeedbackError(w, http.StatusRequestEntityTooLarge, "too_large")
		return "", "", false
	}
	return comment, excerpt, true
}

func feedbackControl(value rune) bool {
	return unicode.IsControl(value) && value != '\n' && value != '\t' && value != '\r' ||
		value == '\u061c' || value == '\u200e' || value == '\u200f' || value >= '\u202a' && value <= '\u202e' || value >= '\u2066' && value <= '\u2069'
}

func redactFeedback(value string, accounts []string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
	for _, pattern := range feedbackPrivateText {
		value = pattern.ReplaceAllString(value, "[redacted]")
	}
	for _, account := range accounts {
		if len(account) <= 1 {
			continue
		}
		pattern := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(account) + `\b`)
		value = pattern.ReplaceAllString(value, "[redacted]")
	}
	return value
}
