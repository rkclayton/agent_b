package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"harness/internal/broker"
	"harness/internal/delivery"
	"harness/internal/events"
	"harness/internal/phoneaccess"
	"harness/internal/projection"
	"harness/internal/quietproc"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/tools"
	"harness/internal/updater"
)

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/files/")
	if path == "" || strings.HasSuffix(path, "/") {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	var file *os.File
	var info os.FileInfo
	if query.Get("scope") == "recorded" && !pairedDeviceAuthenticated(r) {
		file, info = s.openRecordedArtifact(query.Get("session"), query.Get("call"), path)
		w.Header().Set("Cache-Control", "no-store")
	} else if query.Get("scope") == "" {
		if workspace, ok := s.fileWorkspace(query.Get("session")); ok {
			file, info, _ = openWorkspaceFile(workspace, path)
		}
	}
	if file == nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	if r.URL.Query().Get("raster") == "1" {
		serveRasterImage(w, r, file, info)
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("preview") == "1" {
		serveArtifactPreview(w, r, file, info)
		return
	}
	name := filepath.Base(file.Name())
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func serveRasterImage(w http.ResponseWriter, r *http.Request, file *os.File, info os.FileInfo) {
	if r.Header.Get("Sec-Fetch-Dest") != "image" || info.Size() > 64<<20 {
		http.NotFound(w, r)
		return
	}
	var prefix [512]byte
	n, _ := file.ReadAt(prefix[:], 0)
	kind := http.DetectContentType(prefix[:n])
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func openWorkspaceFile(root, path string) (*os.File, os.FileInfo, bool) {
	resolved, err := tools.Resolve(root, path)
	if err != nil {
		return nil, nil, false
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, nil, false
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, false
	}
	return file, info, true
}

func (s *Server) fileWorkspace(sessionID string) (string, bool) {
	if sessionID == "" {
		return s.roots.Workspace, s.roots.Workspace != ""
	}
	if s.registry != nil {
		if item, ok := s.registry.Get(sessionID); ok {
			workspace, _ := item.WorkspaceLocation()
			return workspace, workspace != ""
		}
	}
	if s.replay != nil {
		if item, ok := s.replay.Sessions[sessionID]; ok {
			return item.Workspace, item.Workspace != ""
		}
	}
	return "", false
}

func (s *Server) retainedToolResult(id, key string) (projection.ChatEntry, bool) {
	if s.replay != nil {
		return projection.FindToolResult(s.replay.Sessions[id].Chat, key)
	}
	if s.projector != nil {
		return s.projector.ToolResult(id, key)
	}
	return projection.ChatEntry{}, false
}

func (s *Server) deliveredSVG(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		method(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	query := r.URL.Query()
	id, call, path := query.Get("session"), query.Get("call"), query.Get("path")
	preview := query.Get("preview") == "1"
	if id == "" || call == "" || !strings.EqualFold(filepath.Ext(path), ".svg") ||
		(preview && r.Header.Get("Sec-Fetch-Dest") != "image") {
		http.NotFound(w, r)
		return
	}
	var file *os.File
	var info os.FileInfo
	if query.Get("scope") == "recorded" && !pairedDeviceAuthenticated(r) {
		file, info = s.openRecordedArtifact(id, call, path)
	} else if query.Get("scope") == "" {
		root, ok := s.fileWorkspace(id)
		entry, retained := s.retainedToolResult(id, "tool:"+call)
		if ok && retained && entry.ToolWorkspace != "" && session.SamePath(root, entry.ToolWorkspace) && resultContainsFile(entry, path) {
			file, info, _ = openWorkspaceFile(root, path)
		}
	}
	if file == nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	disposition, contentType := "attachment", "application/octet-stream"
	var body io.ReadSeeker = file
	if preview {
		const previewBytes = 1 << 20
		if info.Size() > previewBytes {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		disposition, contentType = "inline", "image/svg+xml"
		body = io.NewSectionReader(file, 0, info.Size())
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	}
	w.Header().Set("Content-Type", contentType)
	name := filepath.Base(path)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	http.ServeContent(w, r, name, info.ModTime(), body)
}

func resultContainsFile(entry projection.ChatEntry, path string) bool {
	if entry.Result["ok"] != true {
		return false
	}
	switch entry.Name {
	case "write_file", "edit_file", "call_service", "image":
	default:
		return false
	}
	matches := func(value any) bool {
		file, _ := value.(map[string]any)
		return file["path"] == path
	}
	if files, ok := entry.Result["files"].([]any); ok {
		for _, file := range files {
			if matches(file) {
				return true
			}
		}
		return false
	}
	if file := entry.Result["file"]; file != nil {
		return matches(file)
	}
	if (entry.Name == "write_file" || entry.Name == "edit_file") && entry.Args != nil {
		requested, _ := (*entry.Args)["path"].(string)
		requested = strings.ReplaceAll(requested, "\\", "/")
		return !filepath.IsAbs(requested) && filepath.VolumeName(requested) == "" && !strings.HasPrefix(requested, "/") &&
			!strings.Contains("/"+requested+"/", "/../") && filepath.ToSlash(filepath.Clean(requested)) == path
	}
	return false
}

func (s *Server) openChatFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var request struct {
		ID           string `json:"session_id"`
		Instructions string `json:"instructions,omitempty"`
	}
	if !decode(w, r, &request) {
		return
	}
	if request.ID == "" || s.registry == nil {
		writeError(w, 400, "Choose a chat.", "session_id")
		return
	}
	item, ok := s.registry.Get(request.ID)
	if !ok {
		writeError(w, 404, "Chat not found.", "session_id")
		return
	}
	if request.Instructions != "" {
		if pairedDeviceAuthenticated(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch request.Instructions {
		case "path":
			writeJSON(w, 200, map[string]string{"path": item.InstructionFile()})
		case "open":
			path := item.InstructionFile()
			if path == "" {
				writeError(w, 404, "Instructions file unavailable. Reopen the menu.", "session_id")
				return
			}
			if err := s.openFile(path); err != nil {
				writeError(w, 500, "Could not open instructions: "+err.Error(), "session_id")
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			writeError(w, 400, "Unknown instructions action.", "instructions")
		}
		return
	}
	path, _ := item.WorkspaceLocation()
	if info, err := os.Stat(path); err != nil || !info.IsDir() || !filepath.IsAbs(path) {
		writeError(w, 404, "Folder not found: "+path, "session_id")
		return
	}
	if err := s.openFile(path); err != nil {
		writeError(w, 500, "Could not open folder: "+path, "session_id")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) openFileFolder(w http.ResponseWriter, r *http.Request) {
	s.openDelivered(w, r, false)
}

func (s *Server) openWorkspaceHeading(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct{ Workspace string }
	if !decode(w, r, &body) {
		return
	}
	path, err := s.chats.WorkspaceHeadingPath(body.Workspace)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "folder")
		return
	}
	if err := s.openFile(path); err != nil {
		writeError(w, http.StatusInternalServerError, "Could not open the folder in Explorer.", "folder")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openDeliveredFile opens a delivered file with the operator's default
// application. The harness runs as the
// operator, so this needs no Run-as-you. A default open runs whatever the file
// type runs, so only document types are opened; anything else answers 415 and
// the chip still offers its folder.
func (s *Server) openDeliveredFile(w http.ResponseWriter, r *http.Request) {
	s.openDelivered(w, r, true)
}

func (s *Server) releaseHistory(w http.ResponseWriter, r *http.Request) {
	destination := updater.ReleaseHistoryURL()
	switch r.Method {
	case http.MethodGet:
		http.Redirect(w, r, destination, http.StatusFound)
	case http.MethodPost:
		if err := s.openFile(destination); err != nil {
			writeError(w, http.StatusInternalServerError, "Could not open GitHub Releases.", "")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		method(w)
	}
}

var openableExtensions = map[string]bool{
	// cold review: .csv, .xls and .doc are left out; a tool can write
	// them byte for byte with formulas or macros that would run as the operator.
	".xlsx": true, ".docx": true, ".pptx": true,
	".pdf": true, ".txt": true, ".md": true, ".json": true, ".log": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

// OpenableExtension reports whether the chip may open a file of this type.
func OpenableExtension(path string) bool {
	return openableExtensions[strings.ToLower(filepath.Ext(path))]
}

func (s *Server) openDelivered(w http.ResponseWriter, r *http.Request, file bool) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
		Scope     string `json:"scope"`
		CallID    string `json:"call_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	root, resolved := "", ""
	if body.Scope == "" || body.Scope == "workspace" {
		var ok bool
		root, ok = s.fileWorkspace(body.SessionID)
		if !ok {
			writeError(w, http.StatusNotFound, "session not found", "session_id")
			return
		}
	} else if body.Scope == "exchange" {
		var err error
		root, err = s.ConfigSnapshot().ResolvedExchangeFolder()
		if err == nil && body.SessionID != "" && s.registry != nil {
			if chat, ok := s.registry.Get(body.SessionID); ok {
				body.Path, err = delivery.ResolveName(root, delivery.ChatKey(chat.ID, chat.CreatedAt), body.Path)
			}
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "deliver.exchange_folder")
			return
		}
	} else if body.Scope == "agent_skill" && !pairedDeviceAuthenticated(r) && s.registry != nil {
		chat, ok := s.registry.Get(body.SessionID)
		if !ok {
			writeError(w, http.StatusNotFound, "session not found", "session_id")
			return
		}
		root := skills.OwnerRoot(s.agentSkillsBase(), chat.OwnerIDCopy())
		verified, err := skills.OpenOwned(root, body.Path)
		if err != nil {
			writeError(w, http.StatusNotFound, "skill not found", "path")
			return
		}
		verified.Close()
		resolved = filepath.Join(root, body.Path, "SKILL.md")
	} else if body.Scope == "recorded" && !pairedDeviceAuthenticated(r) {
		verified, _ := s.openRecordedArtifact(body.SessionID, body.CallID, body.Path)
		if verified == nil {
			writeError(w, http.StatusNotFound, "output location is unverified", "path")
			return
		}
		resolved = verified.Name()
		verified.Close()
	} else {
		writeError(w, http.StatusBadRequest, "scope must be folder or exchange", "scope")
		return
	}
	if resolved == "" {
		var err error
		resolved, err = tools.Resolve(root, body.Path)
		if err != nil {
			writeError(w, http.StatusNotFound, "file not found", "path")
			return
		}
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "file not found", "path")
		return
	}
	if file {
		if !OpenableExtension(resolved) {
			writeError(w, http.StatusUnsupportedMediaType, "this file type is not opened from Chat; open its folder instead", "path")
			return
		}
		if err := s.openFile(resolved); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "path")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"path": body.Path})
		return
	}
	if err := s.openFolder(resolved); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "path")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": body.Path})
}

var openMarkdown func(string) error

func openWithDefaultApplication(path string) error {
	if openMarkdown != nil && filepath.Ext(path) == ".md" {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return openMarkdown(path)
		}
	}
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
	case "darwin":
		command = exec.Command("open", path)
	default:
		command = exec.Command("xdg-open", path)
	}
	if err := quietproc.Quiet(command).Start(); err != nil {
		return fmt.Errorf("open file: %w", err)
	}
	return command.Process.Release()
}

func openContainingFolder(path string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("explorer.exe", "/select,"+path)
	case "darwin":
		command = exec.Command("open", "-R", path)
	default:
		command = exec.Command("xdg-open", filepath.Dir(path))
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("open containing folder: %w", err)
	}
	return command.Process.Release()
}

func (s *Server) readPhoneDelivery(deviceID string, request appRequestUnit) []byte {
	var asked struct {
		broker.GeneratedImageRequest
		Item *int `json:"item"`
	}
	if !decodePhoneFields(request.Body, &asked) || !phoneChatID(asked.SessionID) || !phoneChatID(asked.RunID) {
		return s.appProblem(request.ID, http.StatusBadRequest, "file fetch requires a chat, run and item index")
	}
	if asked.OutputID != "" || asked.Variant != "" {
		if asked.Item != nil {
			return s.appProblem(request.ID, http.StatusBadRequest, "choose a generated image or an exchange item")
		}
		return s.readGeneratedImage(deviceID, request.ID, asked.GeneratedImageRequest)
	}
	if asked.Item == nil || *asked.Item < 0 {
		return s.appProblem(request.ID, http.StatusBadRequest, "file fetch requires a chat, run and item index")
	}
	missing := func() []byte { return s.appProblem(request.ID, http.StatusNotFound, "delivered item is unavailable") }
	if s.registry == nil || s.writers == nil || s.projector == nil {
		return missing()
	}
	chat, found := s.registry.Get(asked.SessionID)
	// A phone can append arbitrary history to its mirrors. Those records
	// carry no authority to read a PC file.
	if !found || chat.Origin == "phone" {
		return missing()
	}
	if asked.Offset != nil && *asked.Offset != 0 {
		t := &s.phone.Download
		t.Mu.Lock()
		defer t.Mu.Unlock()
		exchange, err := s.ConfigSnapshot().ResolvedExchangeFolder()
		if err != nil || t.File == nil || t.Key.Exchange != exchange || t.Key.Device != deviceID || t.Key.Chat != asked.SessionID || t.Key.Run != asked.RunID || t.Key.Index != *asked.Item {
			return s.appProblem(request.ID, 409, "restart file download")
		}
		return responseUnit(request.ID)(t.Chunk(*asked.Offset))
	}
	snapshot, found := s.projector.CurrentChat(asked.SessionID, false)
	if !found {
		snapshot, _, found = s.openProjectedChat(asked.SessionID)
		if !found {
			return missing()
		}
	}
	var result delivery.Result
	for i := len(snapshot.Timeline) - 1; i >= 0; i-- {
		event := snapshot.Timeline[i]
		if event.Type == events.FilesDelivered && event.RunID == asked.RunID {
			raw, err := json.Marshal(event.Data)
			if err != nil || json.Unmarshal(raw, &result) != nil {
				return missing()
			}
			break
		}
	}
	if *asked.Item >= len(result.Items) {
		return missing()
	}
	item := result.Items[*asked.Item]
	name := item.ExchangePath
	exchange, err := s.ConfigSnapshot().ResolvedExchangeFolder()
	if err != nil || result.ExchangeFolder != exchange || !phoneaccess.FileName(name) || (item.Status != "copied" && item.Status != "identical") {
		return missing()
	}
	tooLarge := func() []byte {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "delivered item exceeds the download limit")
	}
	if item.Bytes > phoneaccess.TransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Offset == nil && item.Bytes > phoneFileLimit {
		return tooLarge()
	}
	root, err := os.OpenRoot(exchange)
	if err != nil {
		return missing()
	}
	defer root.Close()
	rel, err := delivery.ResolveName(exchange, delivery.ChatKey(chat.ID, chat.CreatedAt), name, item.SHA256)
	if err != nil {
		return missing()
	}
	file, err := root.Open(rel)
	if err != nil {
		return missing()
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return missing()
	}
	if info.Size() > phoneaccess.TransferLimit {
		return s.appProblem(request.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	if asked.Offset != nil {
		if *asked.Offset < 0 || *asked.Offset > item.Bytes {
			return s.appProblem(request.ID, 400, "invalid file offset")
		}
		if info.Size() != item.Bytes {
			return missing()
		}
		t := &s.phone.Download
		t.Mu.Lock()
		defer t.Mu.Unlock()
		key := phoneaccess.TransferKey{Device: deviceID, Chat: asked.SessionID, Name: name, Run: asked.RunID, Digest: item.SHA256, Exchange: exchange, Size: item.Bytes, Index: *asked.Item}
		if t.File == nil || t.Key != key {
			if t.File != nil && t.Key.Device != deviceID {
				return s.appProblem(request.ID, 409, "file transfer busy")
			}
			if err := t.Begin(key); err != nil {
				return s.appProblem(request.ID, 500, "could not stage file")
			}
			hash := sha256.New()
			n, err := io.Copy(io.MultiWriter(t.File, hash), io.LimitReader(file, item.Bytes+1))
			if err != nil || n != item.Bytes || fmt.Sprintf("%x", hash.Sum(nil)) != item.SHA256 {
				t.Clear()
				return missing()
			}
		}
		return responseUnit(request.ID)(t.Chunk(*asked.Offset))
	}
	if info.Size() > phoneFileLimit {
		return tooLarge()
	}
	content, err := io.ReadAll(io.LimitReader(file, phoneFileLimit+1))
	if err != nil {
		return missing()
	}
	if len(content) > phoneFileLimit {
		return tooLarge()
	}
	if int64(len(content)) != item.Bytes || fmt.Sprintf("%x", sha256.Sum256(content)) != item.SHA256 {
		return missing()
	}
	return s.appResponse(request.ID, http.StatusOK, map[string]any{
		"name": name, "bytes": item.Bytes, "sha256": item.SHA256, "content": base64.RawURLEncoding.EncodeToString(content),
	})
}
