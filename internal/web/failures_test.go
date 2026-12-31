package web

import (
	"context"
	"harness/internal/broker"
	"harness/internal/cron"
	"harness/internal/events"
	"harness/internal/telemetry"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOperationCauseProjection(t *testing.T) {
	s := &Server{bus: events.NewBus()}
	ch := s.bus.Listen(t.Context(), "failure-test")
	_, err := os.Open(t.TempDir() + "/missing")
	for _, tc := range []struct {
		op, step, class string
		err             error
	}{
		{"Save attachment", "write file", "not_found", err},
		{"Pair phone", "broker", "timeout", context.DeadlineExceeded},
		{"Receive messages", "read chat", "network", net.ErrClosed},
		{"Save settings", "profile", "denied", os.ErrPermission},
	} {
		message := s.operationFailure("request", tc.op, tc.step, tc.err)
		e := <-ch
		policy, _ := telemetry.Classify(e.Type)
		wire := telemetry.Pick(policy, e.Data.(map[string]any))
		if len(wire) != 2 || wire["class"] != tc.class || !strings.Contains(message, tc.op) || strings.Contains(message, "missing") {
			t.Fatal(message, wire)
		}
		t.Log(message, wire)
	}
}
func TestAccountReplyFailureHasNoServerText(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "private-data", 503) }))
	defer httpServer.Close()
	c := &BrokerClient{}
	c.account.base = httpServer.URL
	err := c.accountRequest(t.Context(), "GET", "/test", nil, nil, false)
	if err == nil {
		t.Fatal("accepted unavailable account")
	}
	s := &Server{bus: events.NewBus()}
	ch := s.bus.Listen(t.Context(), "account")
	message := s.accountFailure(err)
	select {
	case e := <-ch:
		data := e.Data.(map[string]any)
		if data["class"] != "unavailable" || len(data) != 2 || strings.Contains(message, "private-data") || !strings.Contains(message, "HTTP 503") {
			t.Fatal(message, data)
		}
		t.Log(message, data)
	case <-time.After(time.Second):
		t.Fatal("missing failure event")
	}
}

func TestPairingRefusalHasReason(t *testing.T) {
	code, text := pairingEnd(&broker.Problem{Code: "rate_limited"}, broker.PairingOffer{})
	if code != "rate_limited" || !strings.Contains(text, "Too many") || !strings.Contains(text, "Wait") {
		t.Fatal(code, text)
	}
}

func TestReceiveMalformedPhoneMessage(t *testing.T) {
	s := &Server{bus: events.NewBus()}
	ch := s.bus.Listen(t.Context(), "phone")
	reply := s.DispatchAppMessage("fixture", []byte("{"))
	select {
	case e := <-ch:
		if e.Data.(map[string]any)["class"] != "parse" || !strings.Contains(string(reply), "not valid JSON") {
			t.Fatal(string(reply), e.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("no decode failure event")
	}
}
func TestFailurePathsKeepClass(t *testing.T) {
	s := &Server{bus: events.NewBus(), submissions: newIdempotentSubmissions(), schedules: &cron.Manager{}}
	ch := s.bus.Listen(t.Context(), "report")
	check := func(message, want string) {
		t.Helper()
		select {
		case e := <-ch:
			d := e.Data.(map[string]any)
			if e.Type != events.Error || d["class"] != want || message == "" {
				t.Fatal(message, d)
			}
			t.Log(message, d)
		case <-time.After(time.Second):
			t.Fatal("missing", message)
		}
	}
	body := s.submitMessage(caller{}, "", messageInput{SessionID: "fixture"})
	check(body.body.(map[string]string)["error"], "invalid_args")
	attachment := s.attach(caller{}, "fixture", "", "archive.zip", []byte("PK\x03\x04"))
	check(attachment.body.(map[string]string)["error"], "invalid_args")
	w := httptest.NewRecorder()
	s.scheduleRequest(w, httptest.NewRequest("POST", "/api/schedules", strings.NewReader(`{"action":"preview","schedule":"bad"}`)))
	check(w.Body.String(), "invalid_args")
	_, err := os.Open(t.TempDir() + "/missing")
	check(s.chatAnswer(0, nil, err).body.(map[string]string)["error"], "not_found")
	check(s.configWrite("profile", err).Error(), "not_found")
}
func TestAccountRefusalIsSpecific(t *testing.T) {
	for code, want := range map[string]string{"name_taken": "another name", "device_capacity": "no room", "roster_moved": "list changed", "join_missing": "new one"} {
		if got := accountError(accountProblem{code}); !strings.Contains(got, want) {
			t.Fatal(code, got)
		}
	}
}
func TestInstallCountCannotAcknowledgeFailureDetail(t *testing.T) {
	var receipts sync.Map
	count := 0
	receipts.Store("install.result@then", func() { count++ })
	server := &Server{}
	server.updateTelemetryDelivered([]byte(`{"events":[{"type":"install","at":"then"}]}`), &receipts)
	if count != 0 {
		t.Fatal("install count prematurely cleared receipt")
	}
	server.updateTelemetryDelivered([]byte(`{"events":[{"type":"install.result","at":"then"}]}`), &receipts)
	if count != 1 {
		t.Fatal("detail did not clear receipt")
	}
}
