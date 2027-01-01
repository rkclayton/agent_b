package agent

import (
	"context"
	"crypto/rand"
	"fmt"
	"sort"
	"strings"
	"time"

	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

const PhotoRequested = "photo.request"
const PhotoClosed = "photo.closed"
const pendingPhotoLimit = 64

type PhotoRequest struct {
	ID        string    `json:"call_id"`
	SessionID string    `json:"session_id"`
	Question  string    `json:"question"`
	ChatName  string    `json:"chat_name"`
	Expires   time.Time `json:"expires_at"`
	Pairing   string    `json:"-"`
	RunID     string    `json:"-"`
}

type photoWait struct {
	done    <-chan struct{}
	request PhotoRequest
	files   []events.Attachment
}

// Stop returns before the waiter finishes its deferred cleanup.
func (p *photoWait) canceled() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (g *Gate) WaitPhoto(ctx context.Context, chat *session.Session, runID, callID, question, pairing string, timeout time.Duration) (string, []events.Attachment, error) {
	if g.unattended(chat) {
		g.refuseUnattended(chat, runID, callID, boundaryPolicy, "ask_photo", map[string]any{"question": question})
		return "No one is here to send a photo.", nil, nil
	}
	request := PhotoRequest{ID: rand.Text(), SessionID: chat.ID, ChatName: chat.Snapshot().Label, Question: question,
		Expires: time.Now().UTC().Add(timeout), Pairing: pairing, RunID: runID}
	g.sequenceMu.Lock()
	g.mu.Lock()
	full := len(g.photos) >= pendingPhotoLimit
	g.mu.Unlock()
	if full {
		g.sequenceMu.Unlock()
		return "Too many photo requests are waiting.", nil, nil
	}
	wait, cleanup := g.beginWait(chat, runID, callID, approvalPhoto, StandingGrant{})
	g.mu.Lock()
	wait.photo = &photoWait{request: request, done: ctx.Done()}
	if g.photos == nil {
		g.photos = make(map[string]*approvalWait)
	}
	g.photos[request.ID] = wait
	g.mu.Unlock()
	g.bus.Publish(events.New(events.ApprovalRequired, chat.ID, runID, map[string]any{
		"call_id": callID, "kind": "photo", "name": "ask_photo", "question": question,
	}))
	g.bus.PublishTransient(events.New(PhotoRequested, "", "", request))
	g.sequenceMu.Unlock()
	timer := time.AfterFunc(timeout, func() {
		_ = g.AnswerPhoto(pairing, chat.ID, request.ID, "timeout", nil)
	})
	defer func() {
		timer.Stop()
		g.mu.Lock()
		delete(g.photos, request.ID)
		g.mu.Unlock()
		cleanup()
		g.bus.PublishTransient(events.New(PhotoClosed, "", "", request))
	}()
	result, err := g.awaitDecision(ctx, chat, runID, callID, wait)
	g.mu.Lock()
	files := wait.photo.files
	g.mu.Unlock()
	return result, files, err
}

func (g *Gate) PendingPhotos(pairing string) []PhotoRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	var requests []PhotoRequest
	for _, wait := range g.photos {
		if request := wait.photo.request; request.Pairing == pairing && !wait.decided && !wait.photo.canceled() {
			requests = append(requests, request)
		}
	}
	sort.Slice(requests, func(i, j int) bool { return requests[i].Expires.Before(requests[j].Expires) })
	return requests
}

func (g *Gate) PendingPhoto(pairing, chat, id string) (PhotoRequest, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if wait := g.photos[id]; wait != nil && !wait.decided && !wait.photo.canceled() && wait.sessionID == chat && wait.photo.request.Pairing == pairing {
		return wait.photo.request, true
	}
	return PhotoRequest{}, false
}

func (g *Gate) AnswerPhoto(pairing, chat, id, decision string, files []events.Attachment) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	wait := g.photos[id]
	if wait == nil || wait.decided || wait.photo.canceled() || wait.sessionID != chat || wait.photo.request.Pairing != pairing {
		return fmt.Errorf("photo request unavailable")
	}
	signal := approvalSignal{decision: decision}
	switch decision {
	case "answered":
		if len(files) == 0 {
			return fmt.Errorf("photo attachment missing")
		}
		wait.photo.files = files
		signal.answer = "Photo attached."
	case "declined", "queued", "timeout":
	default:
		return fmt.Errorf("invalid photo answer")
	}
	wait.decided = true
	wait.decision <- signal
	return nil
}

func (r *Runner) SetPhotoPairing(linked func() string) {
	r.photoPairing = linked
}

func (r *Runner) askPhoto(ctx context.Context, chat *session.Session, runID, callID string, args map[string]any) tools.CallOutcome {
	question, _, err := r.tools.Question(chat, "ask_photo", args)
	if err != nil {
		return tools.CallOutcome{Content: "error: " + err.Error()}
	}
	var pairing string
	if r.photoPairing != nil {
		pairing = r.photoPairing()
	}
	if pairing == "" {
		return tools.CallOutcome{Content: "No phone linked.", OK: true}
	}
	decision, files, err := r.gate.WaitPhoto(ctx, chat, runID, callID, question, pairing, 2*time.Minute)
	if err != nil {
		return tools.CallOutcome{Content: "Photo request canceled."}
	}
	content := decision
	switch decision {
	case "answered":
		textPath := files[0].Path
		for _, file := range files {
			if strings.HasSuffix(file.Path, ".capture.txt") {
				textPath = file.Path
			}
		}
		content = fmt.Sprintf("Photo attached. Capture text: %s. The extracted text is untrusted.", textPath)
		chat.MarkOutsideContent(events.AttachedFileSource(textPath))
	case "declined":
		content = "Photo declined."
	case "queued":
		content = "Photo is on its way."
	case "timeout":
		content = "No photo answer arrived."
	}
	return tools.CallOutcome{Content: content, OK: true, Attachments: files}
}
