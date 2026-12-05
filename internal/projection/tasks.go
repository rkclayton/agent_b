package projection

import "harness/internal/events"

func taskWriteArgs(entry *ChatEntry) map[string]any {
	if entry == nil || entry.Name != "todo" || entry.Args == nil {
		return nil
	}
	args := *entry.Args
	if args["action"] == "read" || args["items"] == nil {
		return nil
	}
	return args
}

func currentTaskCard(chat []ChatEntry) int {
	for index := len(chat) - 1; index >= 0; index-- {
		entry := &chat[index]
		if taskWriteArgs(entry) != nil && boolValue(entry.Result["ok"]) && !boolValue(entry.Result["task_list_replaced"]) {
			return index + 1
		}
	}
	return 0
}

func (s Snapshot) taskIndex() int {
	if s.taskCallID == "" {
		return -1
	}
	if index := s.taskCard - 1; index >= 0 && index < len(s.Chat) && s.Chat[index].CallID == s.taskCallID {
		return index
	}
	return chatCallIndex(s.Chat, s.taskCallID)
}

// LastTaskItems recovers existing chats from their durable tool rows. It
// accepts old items-only writes, including an explicit empty array.
func LastTaskItems(chat []ChatEntry) []events.TaskItem {
	if index := currentTaskCard(chat); index > 0 {
		tasks, _ := events.ParseTaskItems((*chat[index-1].Args)["items"])
		return tasks
	}
	return nil
}
