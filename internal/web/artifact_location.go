package web

import (
	"os"

	"harness/internal/delivery"
	"harness/internal/session"
)

func (s *Server) openRecordedArtifact(chat, call, path string) (*os.File, os.FileInfo) {
	entry, found := s.retainedToolResult(chat, "tool:"+call)
	if !found || entry.Result["ok"] != true {
		return nil, nil
	}
	files, _ := entry.Result["files"].([]any)
	check := func(raw any) (*os.File, os.FileInfo) {
		record, _ := raw.(map[string]any)
		if record["path"] != path {
			return nil, nil
		}
		location, _ := record["location"].(string)
		digest, _ := record["sha256"].(string)
		if digest == "" {
			return nil, nil
		}
		root := ""
		switch location {
		case "workspace":
			current, found := s.fileWorkspace(chat)
			if found && entry.ToolWorkspace != "" && session.SamePath(current, entry.ToolWorkspace) {
				root = entry.ToolWorkspace
			}
		case "approved":
			for _, folder := range s.ConfigSnapshot().Shell.TrustedFolders {
				if record["root_id"] == delivery.EvidenceRootID(folder.Path) {
					root = folder.Path
					break
				}
			}
		}
		if root == "" {
			return nil, nil
		}
		file, evidence := delivery.OpenVerifiedOutput(root, path, location)
		if file == nil {
			return nil, nil
		}
		info, err := file.Stat()
		if err != nil || evidence["sha256"] != digest {
			file.Close()
			return nil, nil
		}
		return file, info
	}
	if file, info := check(entry.Result["file"]); file != nil {
		return file, info
	}
	for _, raw := range files {
		if file, info := check(raw); file != nil {
			return file, info
		}
	}
	return nil, nil
}
