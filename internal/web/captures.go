package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"harness/internal/capture"
	"harness/internal/capturing"
)

func (s *Server) captureRoot() string { return s.captures.Root() }

func (s *Server) receiveCapture(device string, req appRequestUnit, id string, destination capture.Destination, src io.Reader, size int64) []byte {
	root := s.captureRoot()
	chat, instruction := destination.Chat, destination.Instruction
	old, err := capturing.Receipt(root, id)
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
			if err = capturing.Finish(root, id); err != nil {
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
		if _, err := os.Stat(filepath.Join(root, id, "destination.json")); os.IsNotExist(err) && s.captures.Offer(destination.Flow) == nil {
			return s.appProblem(req.ID, 400, "capture flow unavailable")
		}
	}
	if chat == "" && destination.Flow == "" && s.captures.AutoRouteEnabled() {
		destination.Automatic = true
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
		if err := capturing.Finish(root, id); err != nil {
			return s.appProblem(req.ID, 500, "capture delivered; retry to finish cleanup")
		}
		return answer
	}
	if err := capturing.Index(root, record); err != nil {
		return s.appProblem(req.ID, 500, "capture text index unavailable")
	}
	if destination.Flow != "" {
		return responseUnit(req.ID)(s.captures.StartJob(device, record, destination))
	}
	if destination.Automatic && len(record.Images) > 0 {
		if err := s.captures.EnqueueCapture(root, id); err != nil {
			return s.appProblem(req.ID, 500, "capture is saved; the routing queue is unavailable")
		}
	}
	if dup {
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"})
	}
	s.captures.Emit(capturing.Job{View: capturing.JobView{ID: id, Status: "received"}, Pairing: device})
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
		ids, more, err := capturing.List(root, q.After)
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
		if s.captures.Jobs.Contains(filepath.Join(root, q.ID)) {
			return s.appProblem(req.ID, 409, "capture job running")
		}
		if err := capturing.RemoveIndex(root, q.ID); err != nil {
			return s.appProblem(req.ID, 500, "capture index cleanup pending")
		}
		if err := capturing.Finish(root, q.ID); err != nil {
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

func (s *Server) sendCapture(device string, req appRequestUnit, r capture.Record, chat, instruction string) ([]byte, bool) {
	return s.sendCaptureFrom(device, req, r, chat, instruction, filepath.Join(s.captureRoot(), r.ID), "capture.v1/send/"+r.ID)
}

func (s *Server) sendCaptureFrom(device string, req appRequestUnit, r capture.Record, chat, instruction, folder, identity string) ([]byte, bool) {
	defer s.chats.LockDeletion()()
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
	owner := capturing.CopyOwner(chat, item.CreatedAt.UTC().Format(time.RFC3339Nano))
	files, err := capturing.ChatCopies(workspace, folder, r, owner)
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
	out := s.phoneMessage(device, key, body)
	return s.phoneReply(req.ID, out), out.status >= 200 && out.status < 300
}
