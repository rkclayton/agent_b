package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"harness/internal/broker"
	"harness/internal/events"
	"harness/internal/notifications"
)

type targetPhone struct{}

func (targetPhone) NotificationState() string { return "ready" }
func (targetPhone) Notify(context.Context, string, string, string, *broker.PushApproval) (string, error) {
	return "accepted", nil
}

type awayDesktop struct{}

func (awayDesktop) Viewing(string) bool                    { return false }
func (awayDesktop) Select(string)                          {}
func (awayDesktop) Show(notifications.DesktopNotice) error { return nil }

// Item 344 check 3: a tapped phone asks which response its last alert for a chat
// was for; with none, it is told so and opens the chat.
func TestNotificationTargetNamesTheTriggeringResponse344(t *testing.T) {
	manager := notifications.New(events.NewBus(), nil, "http://127.0.0.1:8790")
	manager.SetChannels(awayDesktop{}, targetPhone{}, func(string) bool { return true })
	server := &Server{notifications: manager}
	ask := func(chat string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		server.notificationTarget(response, httptest.NewRequest(http.MethodGet, "/api/notifications/target?chat_id="+chat, nil))
		return response
	}
	if response := ask("s1"); response.Code != http.StatusNotFound {
		t.Fatalf("before any alert: %d %s", response.Code, response.Body)
	}
	// deliver through the manager's own path, as its bus worker does
	notifications.DeliverForTest(manager, events.New(events.RunStopped, "s1", "run-9", map[string]any{"reason": "done"}))
	response := ask("s1")
	var target notifications.Alert
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &target) != nil || target.RunID != "run-9" || target.Kind != "run_stopped" {
		t.Fatalf("target: %d %s", response.Code, response.Body)
	}
	if response := ask("other"); response.Code != http.StatusNotFound {
		t.Fatalf("another chat: %d", response.Code)
	}
}
