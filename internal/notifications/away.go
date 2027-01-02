package notifications

import (
	"context"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/broker"
	"harness/internal/events"
	"harness/internal/telemetry"
)

// THE PHONE IS ALERTED ONLY ABOUT A CHAT THE PERSON HAS LEFT (item 3cm).
//
// A chat is in sight while this PC's window shows it and is in use, or while the phone has it
// open. An alert waits until its chat has been out of sight for awayWait; coming back first ends
// it. One alert is held per chat, the latest.

const (
	awayWait   = 5 * time.Minute
	sightCheck = 10 * time.Second
	lineWait   = 10 * time.Second
	lineRunes  = 80
)

// ChatOpener is a phone that knows which chat it has open, or "".
type ChatOpener interface{ OpenChat() string }

// LineWriter asks the chat's own model for the one line an alert carries.
type LineWriter func(ctx context.Context, chatID, about string) (string, error)

func cardIdentity(data map[string]any) string {
	name, _ := data["agent_name"].(string)
	title := ""
	switch job := data["agent_job"].(type) {
	case *events.AgentJob:
		title = job.FromTitle
	case map[string]any:
		title, _ = job["from_title"].(string)
	default:
		return name
	}
	if title == "" {
		title = "another agent"
	}
	return name + " · job for " + title
}

type heldAlert struct {
	identity                    string
	kind, chatID, runID, callID string
	line                        string               // built from the card
	about                       string               // what the model is told happened; empty keeps the card's line
	approval                    *broker.PushApproval // the card, to answer from the lock screen
	inSight                     bool                 // raised in front of the person, who has not left since
}

type awayState struct {
	viewing string // the chat this PC's window shows
	started time.Time
	now     func() time.Time
	sight   map[string]bool
	left    map[string]time.Time // chats out of sight for less than awayWait
	held    map[string]heldAlert
	outbox  chan heldAlert
	write   LineWriter
}

func (m *Manager) SetLineWriter(write LineWriter) {
	m.mu.Lock()
	m.away.write = write
	m.mu.Unlock()
}

func (m *Manager) startAway(ctx context.Context) {
	outbox := make(chan heldAlert, alertMemory)
	m.mu.Lock()
	m.away.started, m.away.outbox = m.clock(), outbox
	m.mu.Unlock()
	go func() {
		ticker := time.NewTicker(sightCheck)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.look()
				m.releaseHeld(ctx)
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case alert := <-outbox:
				m.push(ctx, alert)
			}
		}
	}()
}

func (m *Manager) clock() time.Time {
	if m.away.now != nil {
		return m.away.now()
	}
	return time.Now()
}

// look records which chats are in sight now, and when one left.
func (m *Manager) look() map[string]bool {
	m.mu.RLock()
	desktop, phone, viewing := m.desktop, m.phone, m.away.viewing
	m.mu.RUnlock()
	sight := map[string]bool{}
	if present, ok := desktop.(Attending); ok && viewing != "" && present.Attending(viewing) {
		sight[viewing] = true
	}
	if opener, ok := phone.(ChatOpener); ok {
		if id := opener.OpenChat(); id != "" {
			sight[id] = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	if m.away.left == nil {
		m.away.left = map[string]time.Time{}
	}
	for id, at := range m.away.left {
		if now.Sub(at) >= awayWait {
			delete(m.away.left, id)
		}
	}
	for id := range m.away.sight {
		if !sight[id] {
			m.away.left[id] = now
			if alert, ok := m.away.held[id]; ok {
				alert.inSight = false
				m.away.held[id] = alert
			}
		}
	}
	for id := range sight {
		m.seenLocked(id)
	}
	m.away.sight = sight
	return sight
}

func (m *Manager) seenLocked(id string) {
	delete(m.away.left, id)
	if alert, ok := m.away.held[id]; ok && !alert.inSight {
		delete(m.away.held, id)
	}
}

// PhoneOpened is the phone opening a chat, or leaving one with "". A look shorter than
// sightCheck counts.
func (m *Manager) PhoneOpened(id string) {
	m.look()
	if id == "" {
		return
	}
	m.mu.Lock()
	m.seenLocked(id)
	if m.away.sight != nil {
		m.away.sight[id] = true
	}
	m.mu.Unlock()
}

// answered drops the alert for a card someone has decided.
func (m *Manager) answered(chatID, callID string) {
	m.mu.Lock()
	if alert, ok := m.away.held[chatID]; ok && alert.callID == callID {
		delete(m.away.held, chatID)
	}
	m.mu.Unlock()
}

func (m *Manager) hold(ctx context.Context, alert heldAlert) {
	m.mu.Lock()
	if m.away.held == nil {
		m.away.held = map[string]heldAlert{}
	}
	if _, known := m.away.held[alert.chatID]; !known && len(m.away.held) >= alertMemory {
		for id := range m.away.held {
			delete(m.away.held, id)
			break
		}
	}
	m.away.held[alert.chatID] = alert
	m.mu.Unlock()
	m.releaseHeld(ctx)
}

// releaseHeld sends every held alert whose chat has been out of sight long enough. What was in
// sight before a restart is not known, so the wait also counts from the start.
func (m *Manager) releaseHeld(ctx context.Context) {
	m.mu.Lock()
	now, outbox := m.clock(), m.away.outbox
	var due []heldAlert
	for id, alert := range m.away.held {
		left, recently := m.away.left[id]
		if alert.inSight || recently && now.Sub(left) < awayWait || now.Sub(m.away.started) < awayWait {
			continue
		}
		delete(m.away.held, id)
		due = append(due, alert)
	}
	m.mu.Unlock()
	for _, alert := range due {
		if outbox == nil {
			m.push(ctx, alert)
			continue
		}
		select {
		case outbox <- alert:
		case <-ctx.Done():
			return
		}
	}
}

func (m *Manager) push(ctx context.Context, alert heldAlert) {
	m.mu.RLock()
	phone, write := m.phone, m.away.write
	m.mu.RUnlock()
	if phone == nil {
		return
	}
	line := alert.line
	if write != nil && alert.about != "" {
		lineContext, cancel := context.WithTimeout(ctx, lineWait)
		written, err := write(lineContext, alert.chatID, alert.about)
		cancel()
		if err != nil {
			log.Printf("notification line: the model call failed; the card's line is used")
		} else if written = modelLine(written); written == "" {
			log.Printf("notification line: the model's line was empty, too long or named a path, address or key; the card's line is used")
		} else {
			line = written
		}
	}
	if m.look()[alert.chatID] {
		return // the person came back while the line was written
	}
	if alert.identity != "" {
		prefix := modelLine(alert.identity)
		if prefix != "" {
			joined := []rune(prefix + " · " + line)
			line = string(joined[:min(len(joined), lineRunes)])
		}
	}
	_, _ = phone.Notify(ctx, alert.kind, alert.chatID, line, alert.approval)
}

// modelLine is the model's line when it can be shown: one line, at most lineRunes characters,
// and holding nothing the diagnostics redaction would remove.
func modelLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "`\"'"))
	if line == "" || utf8.RuneCountInString(line) > lineRunes || telemetry.RedactFull(line) != line {
		return ""
	}
	return line
}

// pushApproval is the card as a phone answers it, or nil when it is not an approval.
func pushApproval(eventType string, data map[string]any) *broker.PushApproval {
	callID, _ := data["call_id"].(string)
	choices, _ := data["approval_choices"].([][]string)
	if eventType != events.ApprovalRequired || data["kind"] == "question" || callID == "" || len(choices) == 0 {
		return nil
	}
	confirm, _ := data["confirm"].(bool)
	return &broker.PushApproval{CallID: callID, Choices: choices, Confirm: confirm}
}

func cardLine(eventType string, data map[string]any) string {
	if eventType != events.ApprovalRequired {
		if data["reason"] == "done" {
			return "Run finished"
		}
		return "Run stopped"
	}
	name, _ := data["name"].(string)
	switch {
	case data["kind"] == "question":
		return "The agent asked a question"
	case data["kind"] == "agent_job":
		return "Another agent's job is waiting"
	case name == "" || name == "run.cycle":
		return "The agent needs an answer to go on"
	}
	line := []rune("Approval needed: " + strings.ReplaceAll(name, "_", " "))
	return string(line[:min(len(line), lineRunes)])
}
