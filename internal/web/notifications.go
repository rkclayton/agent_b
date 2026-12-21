package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"harness/internal/events"
	"harness/internal/notifications"
)

type notificationManager interface {
	Validate(string) error
	Configure(string) error
	State() notifications.State
	SendTest(context.Context, string) (map[string]string, error)
	SetViewing(string)
}

type chatNotificationManager interface{ SetChatMode(string, string) error }

// alertTargets is the notification manager's record of what each chat's last
// phone alert was for (item 344).
type alertTargets interface {
	AlertTarget(string) (notifications.Alert, bool)
}

// notificationTarget answers a tapped phone: the kind, run and call of the last
// alert sent for a chat, so it opens the response that raised it even after
// newer messages; 404 when this PC sent none, and the phone opens the chat.
func (s *Server) notificationTarget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "notification target is read with GET", "method")
		return
	}
	writeReply(w, s.alertTarget(r.URL.Query().Get("chat_id")))
}

func (s *Server) alertTarget(chatID string) reply {
	targets, ok := s.notifications.(alertTargets)
	chatID = strings.TrimSpace(chatID)
	if !ok || chatID == "" {
		return errorReply(http.StatusNotFound, "no alert was sent for this chat", "chat_id")
	}
	alert, found := targets.AlertTarget(chatID)
	if !found {
		return errorReply(http.StatusNotFound, "no alert was sent for this chat", "chat_id")
	}
	return jsonReply(http.StatusOK, alert)
}

func (s *Server) ChatNoticeStates() (map[string]notifications.ChatNoticeState, error) {
	stored, err := s.chatState.storeSnapshot().NoticeStates()
	states := make(map[string]notifications.ChatNoticeState, len(stored))
	for id, state := range stored {
		states[id] = notifications.ChatNoticeState{Notify: state.Notify, LastUserMessage: state.LastUserMessage}
	}
	return states, err
}

func (s *Server) SetChatNotice(id, mode string, when time.Time) error {
	return s.chatState.storeSnapshot().SetNotice(id, mode, when)
}

func (s *Server) notificationSettings(w http.ResponseWriter, r *http.Request) {
	if s.notifications == nil || s.notificationStore == nil {
		writeError(w, http.StatusConflict, "notification runtime is unavailable", "notifications")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.notifications.State())
	case http.MethodPost:
		if err := s.operatorOwnedRequest(r); err != nil {
			writeError(w, http.StatusForbidden, "notification settings can be changed only by the local Windows account that launched Agent_b", "notifications.discord_url")
			return
		}
		var body struct {
			Action  string `json:"action"`
			URL     string `json:"url"`
			Session string `json:"session"`
			Way     string `json:"way"`
		}
		if !decode(w, r, &body) {
			return
		}
		switch body.Action {
		case "viewing":
			s.notifications.SetViewing(strings.TrimSpace(body.Session))
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		case "save":
			if strings.TrimSpace(body.URL) == "" {
				if s.notifications.State().Configured {
					// A blank write is "keep" for a masked credential. Disabling is
					// explicit so merely opening and saving Settings cannot erase it.
					writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notifications": s.notifications.State()})
					return
				}
				writeError(w, http.StatusBadRequest, "Discord webhook URL is required", "notifications.discord_url")
				return
			}
			if err := s.notifications.Validate(body.URL); err != nil {
				writeError(w, http.StatusBadRequest, err.Error(), "notifications.discord_url")
				return
			}
			if err := s.notificationStore.Write([]byte(strings.TrimSpace(body.URL))); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "notifications.discord_url")
				return
			}
			if err := s.notifications.Configure(body.URL); err != nil {
				writeError(w, http.StatusInternalServerError, "stored Discord URL could not be activated", "notifications.discord_url")
				return
			}
		case "clear":
			if err := s.notificationStore.Clear(); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "notifications.discord_url")
				return
			}
			_ = s.notifications.Configure("")
		case "test":
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			answers, err := s.notifications.SendTest(ctx, strings.TrimSpace(body.Way))
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error(), "notifications.discord_url")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notifications": s.notifications.State(), "answers": answers})
			return
		default:
			writeError(w, http.StatusBadRequest, "action must be save, clear, or test", "action")
			return
		}
		state := s.notifications.State()
		s.bus.Publish(events.New(events.NotificationChanged, "", "", state))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "notifications": state})
	default:
		method(w)
	}
}
