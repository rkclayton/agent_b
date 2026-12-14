package web

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/agent"
	"harness/internal/capture"
)

const photoQueueLimit = 64
const photoQueueLife = 24 * time.Hour

type queuedPhoto struct {
	request agent.PhotoRequest
	profile string
	until   time.Time
}

type photoReceipt struct {
	queuedPhoto
	captureID, digest string
}

// Both maps are bounded and used under agentChangeMu.
type phonePhotoState struct {
	queued   map[string]queuedPhoto
	receipts map[string]photoReceipt
}

func validPhotoID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for _, value := range id {
		if (value < 'A' || value > 'Z') && (value < '2' || value > '7') {
			return false
		}
	}
	return true
}

func (s *Server) photoPairing() string {
	host := s.brokerHost()
	if host == nil {
		return ""
	}
	route := host.Status().Route
	if route != "direct" && route != "relay" {
		return ""
	}
	s.phoneAccess.mu.Lock()
	defer s.phoneAccess.mu.Unlock()
	return s.phoneAccess.peer
}

func (s *Server) answerPhonePhoto(device string, req appRequestUnit) []byte {
	var asked struct {
		Chat   string `json:"session_id"`
		ID     string `json:"call_id"`
		Answer string `json:"answer"`
	}
	if !decodePhoneFields(req.Body, &asked) || !phoneChatID(asked.Chat) || !validPhotoID(asked.ID) ||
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
		for id, item := range s.phonePhotos.queued {
			if !item.until.After(now) {
				delete(s.phonePhotos.queued, id)
			}
		}
		if len(s.phonePhotos.queued) >= photoQueueLimit {
			return s.appProblem(req.ID, 429, "photo queue full")
		}
		if s.phonePhotos.queued == nil {
			s.phonePhotos.queued = make(map[string]queuedPhoto)
		}
		s.phonePhotos.queued[asked.ID] = queuedPhoto{request: pending, profile: s.profileRoot(), until: now.Add(photoQueueLife)}
	}
	if err := gate.AnswerPhoto(device, asked.Chat, asked.ID, asked.Answer, nil); err != nil {
		delete(s.phonePhotos.queued, asked.ID)
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	return s.appResponse(req.ID, 200, map[string]string{"outcome": asked.Answer})
}

func (s *Server) receivePhonePhoto(device string, req appRequestUnit, chat, id, captureID string, src io.Reader, size int64) []byte {
	profile := s.profileRoot()
	now := time.Now()
	matches := func(item queuedPhoto) bool {
		return item.request.Pairing == device && item.request.SessionID == chat && item.profile == profile && item.until.After(now)
	}
	if receipt, ok := s.phonePhotos.receipts[id]; ok && matches(receipt.queuedPhoto) {
		hash := sha256.New()
		if receipt.captureID != captureID {
			return s.appProblem(req.ID, 409, "photo request already holds a different capture")
		}
		if _, err := io.CopyN(hash, src, size); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != receipt.digest {
			return s.appProblem(req.ID, 409, "photo request already holds different bytes")
		}
		return s.appResponse(req.ID, 200, map[string]string{"outcome": "duplicate"})
	}
	if s.runner == nil || s.registry == nil {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	gate := s.runner.Gate()
	pending, waiting := gate.PendingPhoto(device, chat, id)
	item, queued := s.phonePhotos.queued[id]
	if waiting {
		item = queuedPhoto{request: pending, profile: profile, until: now.Add(photoQueueLife)}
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
	delete(s.phonePhotos.queued, id)
	s.phonePhotos.remember(id, photoReceipt{queuedPhoto: item, captureID: captureID, digest: string(digest)})
	return s.appResponse(req.ID, 200, map[string]string{"outcome": "attached"})
}

func (s *Server) knownCaptureDigest(id string) (string, error) {
	root := s.captureRoot()
	raw, err := os.ReadFile(filepath.Join(root, id, "digest"))
	if os.IsNotExist(err) {
		return captureReceipt(root, id)
	}
	return string(raw), err
}

func (s *Server) attachWaitingPhoto(device string, req appRequestUnit, chatID, photoID, folder string, record capture.Record) []byte {
	s.chatDeleteMu.Lock()
	defer s.chatDeleteMu.Unlock()
	chat, found := s.registry.Get(chatID)
	if !found {
		return s.appProblem(req.ID, 404, "photo request unavailable")
	}
	gate := s.runner.Gate()
	if _, ok := gate.PendingPhoto(device, chatID, photoID); !ok {
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	workspace, _ := chat.WorkspaceLocation()
	owner := captureCopyOwner(chat.ID, chat.CreatedAt.UTC().Format(time.RFC3339Nano))
	files, err := chatCaptureCopies(workspace, folder, record, owner)
	if err != nil {
		return s.appProblem(req.ID, 500, "photo could not be attached")
	}
	if err := gate.AnswerPhoto(device, chatID, photoID, "answered", files); err != nil {
		return s.appProblem(req.ID, 409, "photo request closed")
	}
	return nil
}

func (p *phonePhotoState) remember(id string, receipt photoReceipt) {
	if p.receipts == nil {
		p.receipts = make(map[string]photoReceipt)
	}
	if len(p.receipts) >= photoQueueLimit {
		var oldest string
		for key, saved := range p.receipts {
			if oldest == "" || saved.until.Before(p.receipts[oldest].until) {
				oldest = key
			}
		}
		delete(p.receipts, oldest)
	}
	p.receipts[id] = receipt
}
