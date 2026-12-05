package web

import (
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"

	"harness/internal/events"
	"harness/internal/tools"
)

func (s *Server) operatorAttachments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	if s.operatorFiles == nil {
		writeError(w, http.StatusNotImplemented, "the files folder is unavailable", "operator_files")
		return
	}
	root := s.operatorFiles.AttachmentsPath()
	if selected := r.URL.Query().Get("path"); selected != "" {
		s.exchangeFile(w, r, root, selected)
		return
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		writeJSON(w, http.StatusOK, map[string]any{"files": []events.Attachment{}})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "attachments")
		return
	}
	files := []events.Attachment{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		resolved, resolveErr := tools.Resolve(root, entry.Name())
		if resolveErr != nil {
			continue
		}
		info, statErr := os.Stat(resolved)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		digest, hashErr := fileSHA256(resolved)
		if hashErr == nil {
			files = append(files, events.Attachment{Path: entry.Name(), Bytes: info.Size(), SHA256: digest})
		}
	}
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].Path) < strings.ToLower(files[j].Path) })
	writeJSON(w, http.StatusOK, map[string]any{"folder": root, "files": files})
}

func (s *Server) storageUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	if pairedDeviceAuthenticated(r) {
		writeError(w, http.StatusForbidden, "storage usage is available in local Settings", "storage")
		return
	}
	if s.operatorFiles == nil {
		writeError(w, http.StatusNotImplemented, "storage usage is unavailable", "storage")
		return
	}
	chats, logs, err := s.operatorFiles.StorageUsage(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Chat or log sizes could not be read", "storage")
		return
	}
	response := struct {
		ChatBytes int64 `json:"chat_bytes"`
		LogBytes  int64 `json:"log_bytes"`
		*events.RetainedUsage
	}{ChatBytes: chats, LogBytes: logs}
	if results := s.retainedResults.Load(); results != nil {
		usage, usageErr := results.Usage()
		if usageErr != nil {
			writeError(w, http.StatusInternalServerError, "Retained result usage could not be read", "storage")
			return
		}
		response.RetainedUsage = &usage
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) operatorFileState(w http.ResponseWriter, r *http.Request) {
	if s.operatorFiles == nil {
		writeError(w, http.StatusNotImplemented, "the files folder is unavailable", "operator_files")
		return
	}
	switch r.Method {
	case http.MethodGet:
		status, err := s.operatorFiles.Status(r.URL.Query().Get("dir"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "dir")
			return
		}
		writeJSON(w, http.StatusOK, status)
	case http.MethodPost:
		var body struct {
			Action         string `json:"action"`
			Dir            string `json:"dir"`
			Confirm        bool   `json:"confirm"`
			Cleanup        bool   `json:"cleanup"`
			ConfirmCleanup bool   `json:"confirm_cleanup"`
		}
		if !decode(w, r, &body) {
			return
		}
		switch body.Action {
		case "empty_attachments":
			if !body.Confirm {
				writeError(w, http.StatusBadRequest, "empty attachments requires confirmation", "confirm")
				return
			}
			files, bytes, err := s.operatorFiles.EmptyAttachments()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "attachments")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"files_removed": files, "bytes_removed": bytes})
		case "adopt_instructions":
			if body.Cleanup && !body.ConfirmCleanup {
				writeError(w, http.StatusBadRequest, "removing AGENTS.md / CLAUDE.md requires the cleanup checkbox", "confirm_cleanup")
				return
			}
			path, removed, err := s.operatorFiles.Adopt(body.Dir, body.Cleanup)
			if err != nil {
				writeError(w, http.StatusConflict, err.Error(), "dir")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"path": path, "removed": removed})
		default:
			writeError(w, http.StatusBadRequest, "action must be empty_attachments or adopt_instructions", "action")
		}
	default:
		method(w)
	}
}

func (s *Server) uiError(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID   string `json:"session_id"`
		Kind        string `json:"kind"`
		Message     string `json:"message"`
		Stack       string `json:"stack"`
		Location    string `json:"location"`
		RepeatCount int    `json:"repeat_count"`
		Capped      bool   `json:"capped"`
		// the error's name and our own file:line, checked below.
		Name string `json:"name"`
		File string `json:"file"`
		Line int    `json:"line"`
	}
	if !decode(w, r, &body) {
		return
	}
	switch body.Kind {
	case "console.error", "unhandled exception", "unhandled rejection":
	default:
		writeError(w, http.StatusBadRequest, "kind must be console.error, unhandled exception, or unhandled rejection", "kind")
		return
	}
	if len(body.Message) > 4096 {
		body.Message = body.Message[:4096]
	}
	if len(body.Stack) > 8192 {
		body.Stack = body.Stack[:8192]
	}
	if len(body.Location) > 4096 {
		body.Location = body.Location[:4096]
	}
	if body.SessionID != "" && s.registry != nil {
		if _, ok := s.registry.Get(body.SessionID); !ok {
			body.SessionID = ""
		}
	}
	if body.RepeatCount < 1 {
		body.RepeatCount = 1
	}
	data := map[string]any{"kind": body.Kind, "message": body.Message, "stack": body.Stack, "location": body.Location, "repeat_count": body.RepeatCount, "capped": body.Capped}
	if uiErrorName.MatchString(body.Name) {
		data["name"] = body.Name
	}
	if uiErrorFile.MatchString(body.File) && body.Line > 0 {
		data["file"], data["line"] = body.File, body.Line
	}
	s.bus.Publish(events.New(events.UIError, body.SessionID, "", data))
	w.WriteHeader(http.StatusNoContent)
}

var (
	uiErrorName = regexp.MustCompile(`^[A-Za-z]{1,40}$`)
	uiErrorFile = regexp.MustCompile(`^[a-z0-9-]{1,40}\.m?js$`)
)
