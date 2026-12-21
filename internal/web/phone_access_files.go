package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const phoneAccessPartSize = 512 << 10
const phoneAccessPageSize = 100

type phoneAccessFileRequest struct {
	Folder   string `json:"folder"`
	Path     string `json:"path"`
	Cursor   string `json:"cursor"`
	Transfer string `json:"transfer"`
	Offset   int64  `json:"offset"`
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	Content  string `json:"content"`
	Choice   string `json:"choice"`
	NewName  string `json:"new_name"`
}

type phoneAccessListing struct {
	file                           *os.File
	folder, path, cursor, previous string
	page                           map[string]any
	expires                        time.Time
}

func (l *phoneAccessListing) clear() {
	if l.file != nil {
		l.file.Close()
	}
	*l = phoneAccessListing{}
}

type phoneAccessTransfer struct {
	file                         *os.File
	folder, path, id, name, hash string
	bytes, offset                int64
	expires                      time.Time
	lastID                       string
	lastDigest                   [32]byte
	lastStatus                   int
	lastBody                     map[string]any
	collision                    bool
}

func (t *phoneAccessTransfer) clear() {
	if t.file != nil {
		t.file.Close()
	}
	*t = phoneAccessTransfer{}
}

func phoneRelativePath(raw string) (string, bool) {
	if raw == "" || raw == "." {
		return ".", true
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "\x00\r\n:") || !filepath.IsLocal(raw) {
		return "", false
	}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", false
		}
	}
	return filepath.Clean(raw), true
}

func (s *Server) scopedPhoneFile(req appRequestUnit, a *phoneAccessState) []byte {
	var asked phoneAccessFileRequest
	if len(req.Body) > 800_000 || !decodePhoneFields(req.Body, &asked) {
		return s.appProblem(req.ID, http.StatusBadRequest, "phone_path_refused")
	}
	grant := a.folders[asked.Folder]
	if grant == nil || req.Route == "phone.file.send" && !grant.write {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_access_required")
	}
	now := a.clock()
	if !grant.expires.After(now) {
		a.closeFolder(grant.id)
		return s.appProblem(req.ID, http.StatusForbidden, "phone_scope_expired")
	}
	path, valid := phoneRelativePath(asked.Path)
	if !valid {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_path_refused")
	}
	switch req.Route {
	case "phone.folder.list":
		return s.listPhoneFolder(req.ID, &a.listing, grant, path, asked.Cursor, now)
	case "phone.file.pull":
		return s.pullPhoneFile(req.ID, &a.pull, grant, path, asked, now)
	default:
		return s.sendPhoneFile(req, &a.send, grant, path, asked, now)
	}
}

func (s *Server) listPhoneFolder(id string, l *phoneAccessListing, grant *phoneFolderGrant, path, cursor string, now time.Time) []byte {
	info, err := grant.root.Stat(path)
	if err != nil || !info.IsDir() {
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	if !l.expires.After(now) {
		l.clear()
	}
	if cursor == "" {
		l.clear()
		l.file, err = grant.root.Open(path)
		if err != nil {
			return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
		}
		l.folder, l.path = grant.id, path
	} else if l.folder != grant.id || l.path != path {
		return s.appProblem(id, http.StatusConflict, "phone_cursor_invalid")
	} else if cursor == l.previous && l.page != nil {
		return s.appResponse(id, http.StatusOK, l.page)
	} else if cursor != l.cursor || l.file == nil {
		return s.appProblem(id, http.StatusConflict, "phone_cursor_invalid")
	}
	items, err := l.file.ReadDir(phoneAccessPageSize)
	if err != nil && !errors.Is(err, io.EOF) {
		l.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	entries := make([]map[string]any, 0, len(items))
	for _, item := range items {
		info, err := grant.root.Lstat(filepath.Join(path, item.Name()))
		if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
			continue
		}
		kind, size := "file", info.Size()
		if info.IsDir() {
			kind, size = "folder", 0
		}
		entries = append(entries, map[string]any{"name": item.Name(), "kind": kind, "bytes": size, "modified": info.ModTime().UTC()})
	}
	l.previous, l.cursor, l.expires = cursor, "", now.Add(5*time.Minute)
	l.page = map[string]any{"entries": entries}
	if errors.Is(err, io.EOF) || len(items) < phoneAccessPageSize {
		l.file.Close()
		l.file = nil
	} else {
		l.cursor, err = phoneAccessID()
		if err != nil {
			l.clear()
			return s.appProblem(id, http.StatusInternalServerError, "phone_cursor_invalid")
		}
		l.page["next"] = l.cursor
	}
	return s.appResponse(id, http.StatusOK, l.page)
}

func (s *Server) pullPhoneFile(id string, t *phoneAccessTransfer, grant *phoneFolderGrant, path string, asked phoneAccessFileRequest, now time.Time) []byte {
	info, err := grant.root.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	if !t.expires.After(now) {
		t.clear()
	}
	if asked.Transfer == "" && asked.Offset == 0 {
		t.clear()
		if info.Size() > phoneTransferLimit {
			return s.appProblem(id, http.StatusRequestEntityTooLarge, "file_too_large")
		}
		source, err := grant.root.Open(path)
		if err != nil {
			return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
		}
		defer source.Close()
		opened, err := source.Stat()
		if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
			return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
		}
		t.file, err = temporaryPhoneFile()
		if err != nil {
			return s.appProblem(id, http.StatusInternalServerError, "phone_transfer_invalid")
		}
		digest := sha256.New()
		t.bytes, err = io.Copy(io.MultiWriter(t.file, digest), io.LimitReader(source, phoneTransferLimit+1))
		if err != nil || t.bytes > phoneTransferLimit {
			t.clear()
			if err != nil {
				return s.appProblem(id, http.StatusInternalServerError, "phone_transfer_invalid")
			}
			return s.appProblem(id, http.StatusRequestEntityTooLarge, "file_too_large")
		}
		t.id, err = phoneAccessID()
		if err != nil {
			t.clear()
			return s.appProblem(id, http.StatusInternalServerError, "phone_transfer_invalid")
		}
		t.folder, t.path, t.name, t.hash = grant.id, path, filepath.Base(path), hex.EncodeToString(digest.Sum(nil))
	} else if t.file == nil || asked.Transfer != t.id || t.folder != grant.id || t.path != path || asked.Offset < 0 || asked.Offset > t.bytes {
		return s.appProblem(id, http.StatusConflict, "phone_transfer_invalid")
	}
	t.expires = now.Add(5 * time.Minute)
	chunk := make([]byte, min(int64(phoneAccessPartSize), t.bytes-asked.Offset))
	if len(chunk) > 0 {
		n, err := t.file.ReadAt(chunk, asked.Offset)
		if n != len(chunk) || err != nil {
			return s.appProblem(id, http.StatusInternalServerError, "phone_transfer_invalid")
		}
	}
	return s.appResponse(id, http.StatusOK, map[string]any{"name": t.name, "bytes": t.bytes, "sha256": t.hash, "offset": asked.Offset, "next": asked.Offset + int64(len(chunk)), "transfer": t.id, "content": base64.RawURLEncoding.EncodeToString(chunk)})
}

func (s *Server) sendPhoneFile(req appRequestUnit, t *phoneAccessTransfer, grant *phoneFolderGrant, path string, asked phoneAccessFileRequest, now time.Time) []byte {
	if !t.expires.After(now) {
		t.clear()
	}
	digest := sha256.Sum256(req.Body)
	if req.ID == t.lastID && digest == t.lastDigest && t.folder == grant.id && t.path == path {
		return s.appResponse(req.ID, t.lastStatus, t.lastBody)
	}
	info, err := grant.root.Stat(path)
	if err != nil || !info.IsDir() {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_path_refused")
	}
	if asked.Choice != "" {
		if t.file == nil || !t.collision || t.folder != grant.id || t.path != path || t.id != asked.Transfer {
			return s.appProblem(req.ID, http.StatusConflict, "phone_transfer_invalid")
		}
		if asked.Choice == "cancel" {
			t.clear()
			return s.appResponse(req.ID, http.StatusOK, map[string]any{"cancelled": true})
		}
		if asked.Choice != "rename" || !phoneFileName(asked.NewName) {
			return s.appProblem(req.ID, http.StatusBadRequest, "phone_path_refused")
		}
		t.name = asked.NewName
		return s.finishPhoneSend(req.ID, digest, t, grant)
	}
	if !phoneFileName(asked.Name) || asked.Bytes < 0 || asked.Offset < 0 {
		return s.appProblem(req.ID, http.StatusBadRequest, "phone_path_refused")
	}
	if asked.Bytes > phoneTransferLimit {
		return s.appProblem(req.ID, http.StatusRequestEntityTooLarge, "file_too_large")
	}
	chunk, err := base64.RawURLEncoding.Strict().DecodeString(asked.Content)
	if err != nil || len(chunk) > phoneAccessPartSize || int64(len(chunk)) > asked.Bytes-asked.Offset || len(chunk) == 0 && asked.Bytes != 0 {
		return s.appProblem(req.ID, http.StatusBadRequest, "phone_transfer_invalid")
	}
	if asked.Transfer == "" && asked.Offset == 0 {
		// item 3bx: a new send replaces this phone's unfinished one (a phone that lost its
		// transfer was refused here for five minutes); one waiting on a name choice is kept
		if t.file != nil && t.collision {
			return s.appProblem(req.ID, http.StatusConflict, "phone_transfer_invalid")
		}
		t.clear()
		t.file, err = temporaryPhoneFile()
		if err == nil {
			t.id, err = phoneAccessID()
		}
		if err != nil {
			t.clear()
			return s.appProblem(req.ID, http.StatusInternalServerError, "phone_transfer_invalid")
		}
		t.folder, t.path, t.name, t.bytes = grant.id, path, asked.Name, asked.Bytes
	} else if t.file == nil || t.collision || t.folder != grant.id || t.path != path || t.id != asked.Transfer || t.name != asked.Name || t.bytes != asked.Bytes {
		return s.appProblem(req.ID, http.StatusConflict, "phone_transfer_invalid")
	} else if t.offset != asked.Offset {
		// item 3bx: the PC holds this transfer at next; the phone resumes there
		return s.appResponse(req.ID, http.StatusConflict, map[string]any{"error": "phone_transfer_invalid", "next": t.offset, "transfer": t.id})
	}
	if _, err = t.file.WriteAt(chunk, t.offset); err != nil {
		t.clear()
		return s.appProblem(req.ID, http.StatusInternalServerError, "phone_transfer_invalid")
	}
	t.offset += int64(len(chunk))
	t.expires = now.Add(5 * time.Minute)
	if t.offset == t.bytes {
		return s.finishPhoneSend(req.ID, digest, t, grant)
	}
	return s.rememberPhoneSend(req.ID, digest, t, http.StatusAccepted, map[string]any{"transfer": t.id, "next": t.offset})
}

func (s *Server) finishPhoneSend(id string, digest [32]byte, t *phoneAccessTransfer, grant *phoneFolderGrant) []byte {
	location, err := grant.root.OpenRoot(t.path)
	if err != nil {
		t.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	defer location.Close()
	collision := func() []byte {
		t.collision = true
		return s.rememberPhoneSend(id, digest, t, http.StatusConflict, map[string]any{"error": "phone_name_in_use", "transfer": t.id, "name": t.name})
	}
	if _, err := location.Lstat(t.name); err == nil {
		return collision()
	} else if !errors.Is(err, os.ErrNotExist) {
		t.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	directory, err := location.Open(".")
	if err != nil {
		t.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	defer directory.Close()
	staging := ".agentb-phone-" + t.id
	out, err := createPhoneStage(location, directory, staging)
	if err != nil {
		t.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	written, statErr := out.Stat()
	defer func() {
		out.Close()
		if current, err := location.Lstat(staging); statErr == nil && err == nil && os.SameFile(written, current) {
			location.Remove(staging)
		}
	}()
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, hash), io.NewSectionReader(t.file, 0, t.bytes))
	if copyErr != nil {
		t.clear()
		return s.appProblem(id, http.StatusInternalServerError, "phone_transfer_invalid")
	}
	err = publishPhoneFile(directory, out, location.Name(), staging, t.name)
	if errors.Is(err, os.ErrExist) {
		return collision()
	}
	if err != nil {
		t.clear()
		return s.appProblem(id, http.StatusForbidden, "phone_path_refused")
	}
	t.file.Close()
	t.file = nil
	return s.rememberPhoneSend(id, digest, t, http.StatusOK, map[string]any{"name": t.name, "bytes": t.bytes, "sha256": hex.EncodeToString(hash.Sum(nil)), "transfer": t.id})
}

func (s *Server) rememberPhoneSend(id string, digest [32]byte, t *phoneAccessTransfer, status int, body map[string]any) []byte {
	t.lastID, t.lastDigest, t.lastStatus, t.lastBody = id, digest, status, body
	return s.appResponse(id, status, body)
}
