package tools

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"harness/internal/session"
)

type AskPhoto struct{}

func NewAskPhoto() *AskPhoto   { return &AskPhoto{} }
func (*AskPhoto) Name() string { return "ask_photo" }
func (*AskPhoto) Description() string {
	return "Ask the linked phone for a photo when the task needs a current image."
}
func (*AskPhoto) Schema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"question"},
		"properties": map[string]any{"question": map[string]any{
			"type": "string", "maxLength": 200, "description": "One short sentence describing what to photograph.",
		}}}
}
func (*AskPhoto) Question(args map[string]any) (string, []string, error) {
	text, _ := args["question"].(string)
	text = strings.TrimSpace(text)
	if len(args) != 1 || text == "" || utf8.RuneCountInString(text) > 200 ||
		strings.ContainsFunc(text, func(value rune) bool {
			return unicode.IsControl(value) || value == '\u2028' || value == '\u2029'
		}) {
		return "", nil, fmt.Errorf("ask for one photo in a line of at most 200 characters")
	}
	return text, nil, nil
}
func (*AskPhoto) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "No phone linked.", nil
}
