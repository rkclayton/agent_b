package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"harness/internal/capture"
	"harness/internal/events"
	"harness/internal/tools"
)

func (s *Server) captureRoot() string { return filepath.Join(s.profileRoot(), "captures") }

// A completed direct delivery or an explicit removal leaves only its digest.
// This lets a late retry receive its original success without restoring data.
func captureReceipt(root, id string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "receipts", id))
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(b), err
}
func finishCapture(root, id string) error {
	folder := filepath.Join(root, id)
	digest, err := os.ReadFile(filepath.Join(folder, "digest"))
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "receipts")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, id)
	if err = os.Link(filepath.Join(folder, "digest"), path); err != nil {
		old, readErr := os.ReadFile(path)
		if readErr != nil || !bytes.Equal(old, digest) {
			return err
		}
	}
	return os.RemoveAll(folder)
}

func (s *Server) receiveCapture(device string, req appRequestUnit, id string, destination capture.Destination, src io.Reader, size int64) []byte {
	root := s.captureRoot()
	chat, instruction := destination.Chat, destination.Instruction
	old, err := captureReceipt(root, id)
	if err != nil {
		return s.appProblem(req.ID, 500, "capture receipt unavailable")
	}
	if old != "" {
		hash := sha256.New()
		n, err := io.CopyN(hash, src, size)
		if err != nil || n != size {
			return s.appProblem(req.ID, 400, "incomplete capture")
		}
		if fmt.Sprintf("%x", hash.Sum(nil)) != old {
			return s.appProblem(req.ID, 409, "capture id already holds different content")
		}
		if _, err := os.Lstat(filepath.Join(root, id)); err == nil {
			if err = finishCapture(root, id); err != nil {
				return s.appProblem(req.ID, 500, "capture cleanup pending")
			}
		}
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"})
	}
	if chat != "" {
		if s.registry == nil {
			return s.appProblem(req.ID, 404, "chat not found")
		}
		if _, ok := s.registry.Get(chat); !ok {
			return s.appProblem(req.ID, 404, "chat not found")
		}
	}
	if destination.Flow != "" {
		if _, err := os.Stat(filepath.Join(root, id, "destination.json")); os.IsNotExist(err) && s.captureOffer(destination.Flow) == nil {
			return s.appProblem(req.ID, 400, "capture flow unavailable")
		}
	}
	record, dup, err := capture.Store(root, id, src, size, destination)
	switch {
	case errors.Is(err, capture.ErrConflict):
		return s.appProblem(req.ID, 409, err.Error())
	case errors.Is(err, capture.ErrInvalid), errors.Is(err, io.ErrUnexpectedEOF):
		return s.appProblem(req.ID, 400, "invalid capture transfer")
	case err != nil:
		return s.appProblem(req.ID, 500, "capture could not be stored")
	}
	if dup {
		route, err := os.ReadFile(filepath.Join(root, id, "destination.json"))
		destination = capture.Destination{}
		if err != nil || json.Unmarshal(route, &destination) != nil {
			return s.appProblem(req.ID, 500, "capture destination unavailable")
		}
		chat, instruction = destination.Chat, destination.Instruction
	}
	if chat != "" {
		answer, ok := s.sendCapture(device, req, record, chat, instruction)
		if !ok {
			return answer
		}
		if err := finishCapture(root, id); err != nil {
			return s.appProblem(req.ID, 500, "capture delivered; retry to finish cleanup")
		}
		return answer
	}
	if err := indexCapture(root, record); err != nil {
		return s.appProblem(req.ID, 500, "capture text index unavailable")
	}
	if destination.Flow != "" {
		return s.startCaptureJob(device, req, root, record, destination)
	}
	if dup {
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"})
	}
	s.emitCaptureJob(captureJob{View: captureJobView{ID: id, Status: "received"}, Pairing: device})
	return s.appResponse(req.ID, 200, map[string]string{"outcome": "stored"})
}

func (s *Server) captureAction(device string, req appRequestUnit) []byte {
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	root := s.captureRoot()
	if req.Route == "capture.list" {
		var q struct {
			After string `json:"after"`
		}
		if !decodePhoneFields(req.Body, &q) || (q.After != "" && !capture.ValidID(q.After)) {
			return s.appProblem(req.ID, 400, "invalid inbox cursor")
		}
		ids, more, err := listCaptures(root, q.After)
		if err != nil {
			return s.appProblem(req.ID, 500, "capture inbox unavailable")
		}
		return s.appResponse(req.ID, 200, map[string]any{"ids": ids, "more": more})
	}
	var q struct {
		ID          string `json:"id"`
		Chat        string `json:"session_id"`
		Instruction string `json:"instruction"`
	}
	if !decodePhoneFields(req.Body, &q) || !capture.ValidID(q.ID) || len(q.Instruction) > 65536 {
		return s.appProblem(req.ID, 400, "invalid capture request")
	}
	dir := filepath.Join(root, q.ID)
	if _, err := os.Stat(filepath.Join(dir, "inbox")); err != nil {
		if os.IsNotExist(err) {
			return s.appProblem(req.ID, 404, "capture not in inbox")
		}
		return s.appProblem(req.ID, 500, "capture inbox unavailable")
	}
	if req.Route == "capture.remove" {
		if q.Chat != "" || q.Instruction != "" {
			return s.appProblem(req.ID, 400, "remove takes a capture id")
		}
		if s.captureJobs.contains(filepath.Join(root, q.ID)) {
			return s.appProblem(req.ID, 409, "capture job running")
		}
		if err := removeCaptureIndex(root, q.ID); err != nil {
			return s.appProblem(req.ID, 500, "capture index cleanup pending")
		}
		if err := finishCapture(root, q.ID); err != nil {
			return s.appProblem(req.ID, 500, "capture could not be removed")
		}
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "removed"})
	}
	if !phoneChatID(q.Chat) {
		return s.appProblem(req.ID, 400, "chat is required")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "capture.json"))
	if err != nil {
		return s.appProblem(req.ID, 500, "capture record unavailable")
	}
	record, err := capture.Decode(raw)
	if err != nil {
		return s.appProblem(req.ID, 500, "invalid stored capture")
	}
	result, _ := s.sendCapture(device, req, record, q.Chat, q.Instruction)
	return result
}

func listCaptures(root, after string) ([]string, bool, error) {
	const limit = 50
	result := make([]string, 0, limit+1)
	d, err := os.Open(root)
	if os.IsNotExist(err) {
		return result, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	for {
		entries, err := d.ReadDir(64)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
		for _, entry := range entries {
			id := entry.Name()
			if !entry.IsDir() || !capture.ValidID(id) || id <= after {
				continue
			}
			pos := sort.SearchStrings(result, id)
			if pos > limit {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, id, "inbox")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, false, err
			}
			result = append(result, "")
			copy(result[pos+1:], result[pos:])
			result[pos] = id
			if len(result) > limit+1 {
				result = result[:limit+1]
			}
		}
	}
	return result[:min(len(result), limit)], len(result) > limit, nil
}

func (s *Server) sendCapture(device string, req appRequestUnit, r capture.Record, chat, instruction string) ([]byte, bool) {
	return s.sendCaptureFrom(device, req, r, chat, instruction, filepath.Join(s.captureRoot(), r.ID), "capture.v1/send/"+r.ID)
}

func (s *Server) sendCaptureFrom(device string, req appRequestUnit, r capture.Record, chat, instruction, folder, identity string) ([]byte, bool) {
	s.chatDeleteMu.Lock()
	defer s.chatDeleteMu.Unlock()
	if s.registry == nil || s.scheduler == nil {
		return s.appProblem(req.ID, 503, "chat runtime unavailable"), false
	}
	item, ok := s.registry.Get(chat)
	if !ok {
		return s.appProblem(req.ID, 404, "chat not found"), false
	}
	// Use a separate namespace from the phone's message submission identifiers.
	sum := sha256.Sum256([]byte(identity))
	key := fmt.Sprintf("%x", sum[:16])
	done, err := s.registry.SubmittedRequest(chat, key)
	if err != nil {
		return s.appProblem(req.ID, 500, "submission history unavailable"), false
	}
	if done {
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"}), true
	}
	workspace, _ := item.WorkspaceLocation()
	owner := captureCopyOwner(chat, item.CreatedAt.UTC().Format(time.RFC3339Nano))
	files, err := chatCaptureCopies(workspace, folder, r, owner)
	if err != nil {
		return s.appProblem(req.ID, 500, "capture files could not be attached"), false
	}
	if device == "" {
		files, err = s.validateMessageAttachments(chat, files)
		if err != nil {
			return s.appProblem(req.ID, 400, "invalid capture attachments"), false
		}
		result, err := s.scheduler.SubmitAttachmentsFromReopening(context.Background(), chat, instruction, files, "folder", key)
		if err != nil {
			return s.appProblem(req.ID, 409, "capture could not be submitted"), false
		}
		return s.appResponse(req.ID, 202, result), true
	}
	body, err := json.Marshal(map[string]any{"session_id": chat, "text": instruction, "attachments": files})
	if err != nil {
		return s.appProblem(req.ID, 500, "capture submission unavailable"), false
	}
	message := appRequestUnit{V: 1, Kind: "request", ID: key, Route: "message", Body: body}
	answer := s.serveAsPhone(device, message, http.MethodPost, "/api/message", body)
	var parsed appResponseUnit
	if json.Unmarshal(answer, &parsed) != nil {
		return s.appProblem(req.ID, 500, "capture submission unavailable"), false
	}
	parsed.ID = req.ID
	answer, _ = json.Marshal(parsed)
	return answer, parsed.Status >= 200 && parsed.Status < 300
}

func chatCaptureCopies(workspace, folder string, r capture.Record, owner string) ([]events.Attachment, error) {
	prefix := "capture-" + r.ID + "-" + owner
	dir, err := tools.Resolve(workspace, "attachments")
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	anchorDir, err := tools.Resolve(workspace, filepath.ToSlash(filepath.Join("attachments", ".agentb-index", "capture-"+owner)))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(anchorDir, 0700); err != nil {
		return nil, err
	}
	out := make([]events.Attachment, 0, 2+len(r.Images))
	add := func(name string, reader io.Reader) error {
		tmp, err := os.CreateTemp(dir, ".capture-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(tmp, hash), reader)
		err = errors.Join(err, tmp.Close())
		if err != nil {
			return err
		}
		digest := fmt.Sprintf("%x", hash.Sum(nil))
		dest := filepath.Join(dir, name)
		anchor := filepath.Join(anchorDir, digest+"-"+name)
		if err = os.Link(tmp.Name(), anchor); err != nil {
			if !os.IsExist(err) {
				return err
			}
			info, e := os.Lstat(anchor)
			if e != nil || !info.Mode().IsRegular() {
				return errors.New("invalid capture copy")
			}
			existing, e := fileSHA256(anchor)
			if e != nil || existing != digest {
				return errors.New("capture copy changed")
			}
		}
		if err = os.Link(anchor, dest); err != nil {
			original, e1 := os.Lstat(anchor)
			existing, e2 := os.Lstat(dest)
			if e1 != nil || e2 != nil || !os.SameFile(original, existing) {
				return errors.New("capture attachment name in use")
			}
		}
		out = append(out, events.Attachment{Path: "attachments/" + name, Bytes: n, SHA256: digest})
		return nil
	}
	addFile := func(name, path string) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return add(name, f)
	}
	if err = addFile(prefix+".capture.json", filepath.Join(folder, "capture.json")); err != nil {
		return nil, err
	}
	framed := capture.FrameText(r.Text)
	if err = add(prefix+".capture.txt", strings.NewReader(framed)); err != nil {
		return nil, err
	}
	for i, img := range r.Images {
		if err = addFile(fmt.Sprintf("%s-%d%s", prefix, i+1, filepath.Ext(img.Name)), filepath.Join(folder, "images", img.Name)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func captureCopyOwner(chat, created string) string {
	sum := sha256.Sum256([]byte(chat + "\x00" + created))
	return fmt.Sprintf("%x", sum[:12])
}

// Only remove the specific link created by this chat, after checking both its
// file identity and original bytes. Keep user replacements and edited files.
func removeCaptureCopies(workspace, owner string) error {
	if workspace == "" {
		return nil
	}
	dir, err := tools.Resolve(workspace, "attachments")
	if err != nil {
		if _, e := os.Stat(filepath.Join(workspace, "attachments")); os.IsNotExist(e) {
			return nil
		}
		return err
	}
	root, err := os.OpenRoot(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	anchors := filepath.Join(".agentb-index", "capture-"+owner)
	d, err := root.Open(anchors)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	for {
		entries, err := d.ReadDir(64)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			digest, name, ok := strings.Cut(entry.Name(), "-")
			if !ok || len(digest) != 64 || !capture.ValidName(name) || !strings.HasPrefix(name, "capture-") {
				continue
			}
			link := filepath.Join(anchors, entry.Name())
			original, e := root.Lstat(link)
			if e != nil {
				return e
			}
			dest, e := root.Lstat(name)
			if e != nil && !os.IsNotExist(e) {
				return e
			}
			if e == nil && original.Mode().IsRegular() && os.SameFile(original, dest) {
				f, e := root.Open(name)
				if e != nil {
					return e
				}
				hash := sha256.New()
				_, e = io.Copy(hash, f)
				e = errors.Join(e, f.Close())
				if e != nil {
					return e
				}
				if fmt.Sprintf("%x", hash.Sum(nil)) == digest {
					if e = root.Remove(name); e != nil {
						return e
					}
				}
			}
			if e = root.Remove(link); e != nil {
				return e
			}
		}
	}
	if err = d.Close(); err != nil {
		return err
	}
	return root.Remove(anchors)
}
