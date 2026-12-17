package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"harness/internal/events"
	"harness/internal/session"
)

type Todo struct{}

func NewTodo() *Todo       { return &Todo{} }
func (*Todo) Name() string { return "todo" }
func (*Todo) Description() string {
	return "For jobs with more than a couple of steps, write a task list before starting. Mark items done as they finish and read the list before replying. Use action=read to view it, or replace it with items. An empty items array clears the list."
}
func (*Todo) Schema() map[string]any {
	task := map[string]any{"type": "object", "properties": map[string]any{
		"text":   map[string]any{"description": "Task description, up to 120 characters.", "type": "string", "maxLength": 120},
		"status": map[string]any{"description": "Whether the task is pending, in progress (doing), or done.", "type": "string", "enum": []string{"pending", "doing", "done"}},
	}, "required": []string{"text", "status"}, "additionalProperties": false}
	return map[string]any{"type": "object", "properties": map[string]any{
		"action": map[string]any{"description": "Read the current task list or write a replacement.", "type": "string", "enum": []string{"read", "write"}},
		"items":  map[string]any{"description": "Ordered replacement task list; an empty list clears it.", "type": "array", "maxItems": 20, "items": task},
	}, "additionalProperties": false}
}
func (*Todo) Call(_ context.Context, chat *session.Session, args map[string]any) (string, error) {
	action := args["action"]
	if action == "read" {
		if _, present := args["items"]; present {
			return "", fmt.Errorf("omit items when reading the task list")
		}
		items, err := json.Marshal(chat.TaskItems())
		return string(items), err
	}
	if action != nil && action != "write" {
		return "", fmt.Errorf("task action must be read or write")
	}
	items, err := events.ParseTaskItems(args["items"])
	if err != nil {
		return "", err
	}
	if chat != nil {
		chat.SetTaskItems(items)
	}
	return "task list updated", nil
}
