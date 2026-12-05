package session

import "harness/internal/events"

func (s *Session) TaskItems() []events.TaskItem {
	if s == nil {
		return []events.TaskItem{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]events.TaskItem{}, s.tasks...)
}

func (s *Session) SetTaskItems(tasks []events.TaskItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks = append([]events.TaskItem(nil), tasks...)
}
