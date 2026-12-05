package events

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type TaskItem struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

func ParseTaskItems(raw any) ([]TaskItem, error) {
	items, ok := raw.([]any)
	if !ok || len(items) > 20 {
		return nil, errors.New("items must be an array of at most 20 tasks")
	}
	tasks := make([]TaskItem, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("each task must be an object")
		}
		text, _ := item["text"].(string)
		status, _ := item["status"].(string)
		if text = strings.TrimSpace(text); text == "" || utf8.RuneCountInString(text) > 120 {
			return nil, errors.New("task text must be 1 to 120 characters")
		}
		if status != "pending" && status != "doing" && status != "done" {
			return nil, errors.New("task status must be pending, doing, or done")
		}
		tasks = append(tasks, TaskItem{Text: text, Status: status})
	}
	return tasks, nil
}
