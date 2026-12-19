package projection

// Cache the private file bindings without sending them with chat snapshots.
func collectToolWorkspaces(chat []ChatEntry) map[int]string {
	var result map[int]string
	for i, entry := range chat {
		if entry.ToolWorkspace != "" {
			if result == nil {
				result = make(map[int]string)
			}
			result[i] = entry.ToolWorkspace
		}
	}
	return result
}

func (snapshot Snapshot) RetainedToolWorkspaces() map[int]string {
	return collectToolWorkspaces(snapshot.Chat)
}

func applyToolWorkspaces(chat []ChatEntry, workspaces map[int]string) {
	for i, workspace := range workspaces {
		if i >= 0 && i < len(chat) {
			chat[i].ToolWorkspace = workspace
		}
	}
}
