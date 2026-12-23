package tools

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"harness/internal/session"
)

type AskNetwork struct{}

func (AskNetwork) Name() string { return "ask_network" }
func (AskNetwork) Description() string {
	return "Ask the connected phone for its current network reading with the person's approval."
}
func (AskNetwork) Schema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"question"}, "properties": map[string]any{"question": map[string]any{"type": "string", "maxLength": 200, "description": "One short question explaining why the phone's current network reading is needed."}}}
}
func (AskNetwork) Question(args map[string]any) (string, []string, error) {
	question, _ := args["question"].(string)
	question = strings.TrimSpace(question)
	if len(args) != 1 || question == "" || utf8.RuneCountInString(question) > 200 || strings.ContainsFunc(question, unicode.IsControl) {
		return "", nil, fmt.Errorf("question must be one line of at most 200 characters")
	}
	return question, nil, nil
}
func (AskNetwork) Call(context.Context, *session.Session, map[string]any) (string, error) {
	return "No phone is connected.", nil
}
