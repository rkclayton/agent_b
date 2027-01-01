package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/broker"
	"harness/internal/capture"
	"harness/internal/capturing"
	"harness/internal/phoneaccess"
)

func (s *Server) localPhoneAccess(w http.ResponseWriter, r *http.Request) {
	if pairedDeviceAuthenticated(r) || !s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil {
		writeError(w, http.StatusForbidden, "manage capture routes in local Settings", "phone_access")
		return
	}
	status, body, write := s.phone.Access.Local(r.Method, func(in *phoneaccess.LocalInput) bool { return decode(w, r, in) })
	if write {
		writeJSON(w, status, body)
	}
}

func (s *Server) photoPairing() string {
	host := s.brokerHost()
	if host == nil {
		return ""
	}
	route := host.Status().Route
	if route != broker.RouteLAN && route != broker.RouteDirect && route != broker.RouteRelay {
		return ""
	}
	return s.phone.Access.Peer()
}

func (s *Server) answerPhonePhoto(device string, req appRequestUnit) []byte {
	var asked struct {
		Chat   string `json:"session_id"`
		ID     string `json:"call_id"`
		Answer string `json:"answer"`
	}
	if !decodePhoneFields(req.Body, &asked) || !phoneChatID(asked.Chat) || !phoneaccess.ValidPhotoID(asked.ID) ||
		(asked.Answer != "declined" && asked.Answer != "queued") {
		return s.appProblem(req.ID, 400, "invalid photo answer")
	}
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	if s.runner == nil {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	gate := s.runner.Gate()
	pending, ok := gate.PendingPhoto(device, asked.Chat, asked.ID)
	if !ok {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	if asked.Answer == "queued" {
		now := time.Now()
		for id, item := range s.phone.Photos.Queued {
			if !item.Until.After(now) {
				delete(s.phone.Photos.Queued, id)
			}
		}
		if len(s.phone.Photos.Queued) >= phoneaccess.PhotoQueueLimit {
			return s.appProblem(req.ID, 429, "photo queue full")
		}
		if s.phone.Photos.Queued == nil {
			s.phone.Photos.Queued = make(map[string]phoneaccess.QueuedPhoto)
		}
		s.phone.Photos.Queued[asked.ID] = phoneaccess.QueuedPhoto{Request: pending, Profile: s.profileRoot(), Until: now.Add(phoneaccess.PhotoQueueLife)}
	}
	if err := gate.AnswerPhoto(device, asked.Chat, asked.ID, asked.Answer, nil); err != nil {
		delete(s.phone.Photos.Queued, asked.ID)
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	return s.appResponse(req.ID, 200, map[string]string{"outcome": asked.Answer})
}

func (s *Server) receivePhonePhoto(device string, req appRequestUnit, chat, id, captureID string, src io.Reader, size int64) []byte {
	profile := s.profileRoot()
	now := time.Now()
	matches := func(item phoneaccess.QueuedPhoto) bool {
		return item.Request.Pairing == device && item.Request.SessionID == chat && item.Profile == profile && item.Until.After(now)
	}
	if receipt, ok := s.phone.Photos.Receipts[id]; ok && matches(receipt.QueuedPhoto) {
		hash := sha256.New()
		if receipt.CaptureID != captureID {
			return s.appProblem(req.ID, 409, "photo request already holds a different capture")
		}
		if _, err := io.CopyN(hash, src, size); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != receipt.Digest {
			return s.appProblem(req.ID, 409, "photo request already holds different bytes")
		}
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"})
	}
	if s.runner == nil || s.registry == nil {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	gate := s.runner.Gate()
	pending, waiting := gate.PendingPhoto(device, chat, id)
	item, queued := s.phone.Photos.Queued[id]
	if waiting {
		item = phoneaccess.QueuedPhoto{Request: pending, Profile: profile, Until: now.Add(phoneaccess.PhotoQueueLife)}
	} else if !queued || !matches(item) {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}

	temp, err := os.MkdirTemp(s.roots.Data, ".photo-transfer-")
	if err != nil {
		return s.appProblem(req.ID, 500, "photo could not be staged")
	}
	defer os.RemoveAll(temp)
	record, _, err := capture.Store(temp, captureID, src, size, capture.Destination{Chat: chat})
	if errors.Is(err, capture.ErrInvalid) {
		return s.appProblem(req.ID, 400, "invalid photo capture")
	}
	if err != nil {
		return s.appProblem(req.ID, 500, "photo could not be staged")
	}
	hasPhoto := false
	for _, image := range record.Images {
		hasPhoto = hasPhoto || strings.HasPrefix(image.MediaType, "image/")
	}
	if !hasPhoto {
		return s.appProblem(req.ID, 400, "photo capture needs an image")
	}
	folder := filepath.Join(temp, captureID)
	digest, err := os.ReadFile(filepath.Join(folder, "digest"))
	if err != nil {
		return s.appProblem(req.ID, 500, "photo digest unavailable")
	}
	old, err := s.knownCaptureDigest(captureID)
	if err != nil {
		return s.appProblem(req.ID, 500, "capture receipt unavailable")
	}
	if old != "" && old != string(digest) {
		return s.appProblem(req.ID, 409, "capture id already holds different content")
	}
	if waiting {
		if answer := s.attachWaitingPhoto(device, req, chat, id, folder, record); answer != nil {
			return answer
		}
	} else {
		answer, accepted := s.sendCaptureFrom(device, req, record, chat, "Photo received from the phone.", folder, "photo.v1/send/"+id)
		if !accepted {
			return answer
		}
	}
	delete(s.phone.Photos.Queued, id)
	s.phone.Photos.Remember(id, phoneaccess.PhotoReceipt{QueuedPhoto: item, CaptureID: captureID, Digest: string(digest)})
	return s.appResponse(req.ID, 200, map[string]string{"outcome": "attached"})
}

func (s *Server) knownCaptureDigest(id string) (string, error) {
	root := s.captureRoot()
	raw, err := os.ReadFile(filepath.Join(root, id, "digest"))
	if os.IsNotExist(err) {
		return capturing.Receipt(root, id)
	}
	return string(raw), err
}

func (s *Server) attachWaitingPhoto(device string, req appRequestUnit, chatID, photoID, folder string, record capture.Record) []byte {
	defer s.chats.LockDeletion()()
	chat, found := s.registry.Get(chatID)
	if !found {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	gate := s.runner.Gate()
	if _, ok := gate.PendingPhoto(device, chatID, photoID); !ok {
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	workspace, _ := chat.WorkspaceLocation()
	owner := capturing.CopyOwner(chat.ID, chat.CreatedAt.UTC().Format(time.RFC3339Nano))
	files, err := capturing.ChatCopies(workspace, folder, record, owner)
	if err != nil {
		return s.appProblem(req.ID, 500, "photo could not be attached")
	}
	if err := gate.AnswerPhoto(device, chatID, photoID, "answered", files); err != nil {
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	return nil
}
