package web

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"harness/internal/chatstore"
)

func (s *Server) phoneFolderRoute(req appRequestUnit) reply {
	switch req.Route {
	case "chat.folder.browse":
		var in struct{ Path, Cursor string }
		if !decodePhoneFields(req.Body, &in) {
			return problem(400, "invalid_body")
		}
		return s.browsePhoneFolders(in.Path, in.Cursor)
	case "chat.folder.add":
		var in struct{ Path, Parent, Name string }
		if !decodePhoneFields(req.Body, &in) || (in.Path != "" && (in.Parent != "" || in.Name != "")) || (in.Path == "" && in.Parent == "") {
			return problem(400, "invalid_body")
		}
		if s.replay != nil {
			return replayReply()
		}
		return s.chatAnswer(s.chats.PhoneHeading(in.Path, in.Parent, in.Name, ""))
	default:
		var in struct{ Folder string }
		if !decodePhoneFields(req.Body, &in) || in.Folder == "" {
			return problem(400, "chat_folder_invalid")
		}
		if s.replay != nil {
			return replayReply()
		}
		return s.chatAnswer(s.chats.PhoneHeading("", "", "", in.Folder))
	}
}

func (s *Server) browsePhoneFolders(path, cursor string) reply {
	const size = 100
	offset := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return problem(400, "invalid_cursor")
		}
		offset = n
	}
	rows := make([]map[string]string, 0, size)
	var next any
	index := 0
	add := func(name, child string) bool {
		if index < offset {
			index++
			return true
		}
		if len(rows) == size {
			next = strconv.Itoa(index)
			return false
		}
		rows = append(rows, map[string]string{"name": name, "path": child})
		index++
		return true
	}
	failed := func(err error) reply {
		if errors.Is(err, os.ErrNotExist) {
			return problem(404, "folder_missing")
		}
		return jsonReply(409, map[string]string{"error": "folder_browse_failed", "reason": err.Error()})
	}
	if path == "" {
		seen := map[string]bool{}
		root := func(name, dir string) bool {
			key := chatstore.WorkspaceKey(dir)
			if seen[key] {
				return true
			}
			seen[key] = true
			return add(name, dir)
		}
		if runtime.GOOS == "windows" {
			for letter := 'A'; letter <= 'Z'; letter++ {
				drive := string(letter) + ":" + string(os.PathSeparator)
				if info, err := os.Stat(drive); err == nil && info.IsDir() {
					root(drive, drive)
				}
			}
		} else {
			root("/", "/")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return failed(err)
		}
		root("Home", home)
		f, err := s.chats.PhoneCatalog()
		if err != nil {
			return failed(err)
		}
		for _, label := range f.Names {
			if !root(label, f.Paths[label]) {
				break
			}
		}
	} else {
		if !filepath.IsAbs(path) {
			return problem(400, "chat_folder_invalid")
		}
		dir, err := os.Open(path)
		if err != nil {
			return failed(err)
		}
		defer dir.Close()
		for next == nil {
			entries, err := dir.ReadDir(size)
			if err != nil && !errors.Is(err, io.EOF) {
				return failed(err)
			}
			for _, entry := range entries {
				child := filepath.Join(path, entry.Name())
				isDir := entry.IsDir()
				if entry.Type()&os.ModeSymlink != 0 {
					info, e := os.Stat(child)
					isDir = e == nil && info.IsDir()
				}
				if isDir && !add(entry.Name(), child) {
					break
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
		}
	}
	return jsonReply(200, map[string]any{"folders": rows, "next": next})
}
