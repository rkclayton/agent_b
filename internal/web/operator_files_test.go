package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/operatorfiles"
)

func operatorFileServer(t *testing.T) (*Server, *operatorfiles.Manager) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults(filepath.Join(root, "workspace"))
	bus := events.NewBus()
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Data: root, Workspace: cfg.Workspace}, bus)
	manager := operatorfiles.New(root, filepath.Join(root, "logs"), server.ConfigSnapshot)
	if err := manager.Ensure(); err != nil {
		t.Fatal(err)
	}
	server.SetOperatorFiles(manager)
	return server, manager
}

func TestReleaseHistoryRedirectsAndOpensOnlyThePublicReleasesPage(t *testing.T) {
	server, _ := operatorFileServer(t)
	handler := server.Handler()
	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/release-history", nil))
	destination := get.Header().Get("Location")
	if get.Code != http.StatusFound || !strings.HasPrefix(destination, "https://github.com/") || !strings.HasSuffix(destination, "/agent_b/releases") {
		t.Fatalf("redirect status=%d location=%q", get.Code, destination)
	}
	var opened []string
	server.openFile = func(path string) error { opened = append(opened, path); return nil }
	for _, authorized := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodPost, "/api/release-history", strings.NewReader(`{"url":"https://example.org/other"}`))
		if authorized {
			authorizeMutation(request, server)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if !authorized && (response.Code != http.StatusUnauthorized || len(opened) != 0) {
			t.Fatal("unauthorized request could launch the browser")
		}
		if authorized && (response.Code != http.StatusNoContent || len(opened) != 1 || opened[0] != destination) {
			t.Fatalf("system browser open status=%d opened=%v", response.Code, opened)
		}
	}
	server.roots.Application = filepath.Join("..", "..")
	rules := httptest.NewRecorder()
	handler.ServeHTTP(rules, httptest.NewRequest(http.MethodGet, "/reference/rules", nil))
	if rules.Code != http.StatusOK || !strings.Contains(rules.Body.String(), "reference-source") {
		t.Fatalf("internal rules route returned %d", rules.Code)
	}
}

func TestStorageUsageReportsPrivateFileSizesOnly(t *testing.T) {
	server, manager := operatorFileServer(t)
	for name, body := range map[string]string{
		"chats/fixture/chat.jsonl": "hello",
		"chats/fixture/notes.txt":  "123",
		"logs/nested/app.log":      "123456789",
		"attachments/note.txt":     "separate area",
	} {
		path := filepath.Join(manager.Root(), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	handler := server.Handler()
	r := httptest.NewRequest(http.MethodGet, "/api/storage-usage", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("without browser session: %d", w.Code)
	}
	authorizeMutation(r, server)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var sizes map[string]int64
	if err := json.Unmarshal(w.Body.Bytes(), &sizes); err != nil || w.Code != http.StatusOK || len(sizes) != 2 || sizes["chat_bytes"] != 8 || sizes["log_bytes"] != 9 {
		t.Fatalf("storage usage: status=%d sizes=%v err=%v", w.Code, sizes, err)
	}
}

func TestOperatorFileStatusAndConfirmedAttachmentEmpty(t *testing.T) {
	server, manager := operatorFileServer(t)
	attachment := filepath.Join(manager.AttachmentsPath(), "note.txt")
	if err := os.WriteFile(attachment, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	status := httptest.NewRecorder()
	server.operatorFileState(status, httptest.NewRequest(http.MethodGet, "/api/operator-files", nil))
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"attachment_files":1`) || !strings.Contains(status.Body.String(), `"attachment_bytes":5`) {
		t.Fatalf("status=%d body=%s", status.Code, status.Body.String())
	}
	refused := httptest.NewRecorder()
	server.operatorFileState(refused, httptest.NewRequest(http.MethodPost, "/api/operator-files", strings.NewReader(`{"action":"empty_attachments"}`)))
	if refused.Code != http.StatusBadRequest {
		t.Fatalf("refused=%d body=%s", refused.Code, refused.Body.String())
	}
	confirmed := httptest.NewRecorder()
	server.operatorFileState(confirmed, httptest.NewRequest(http.MethodPost, "/api/operator-files", strings.NewReader(`{"action":"empty_attachments","confirm":true}`)))
	if confirmed.Code != http.StatusOK {
		t.Fatalf("confirmed=%d body=%s", confirmed.Code, confirmed.Body.String())
	}
	if _, err := os.Stat(attachment); !os.IsNotExist(err) {
		t.Fatalf("attachment retained: %v", err)
	}
}

func TestUIErrorRelayPublishesSessionScopedHarnessEvent(t *testing.T) {
	server, _ := operatorFileServer(t)
	channel, cancel := server.bus.Subscribe()
	defer cancel()
	body := strings.NewReader(`{"session_id":"s1","kind":"unhandled rejection","message":"render failed","stack":"at render","location":"http://127.0.0.1/chat?session=s1","repeat_count":25,"capped":true}`)
	response := httptest.NewRecorder()
	server.uiError(response, httptest.NewRequest(http.MethodPost, "/api/ui-errors", body))
	if response.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	select {
	case event := <-channel:
		data, _ := json.Marshal(event.Data)
		if event.Type != events.UIError || event.SessionID != "s1" || !strings.Contains(string(data), "render failed") || !strings.Contains(string(data), `"location":"http://127.0.0.1/chat?session=s1"`) || !strings.Contains(string(data), `"repeat_count":25`) || !strings.Contains(string(data), `"capped":true`) {
			t.Fatalf("event=%+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("UI error event not published")
	}
}

func TestUIErrorRelayRejectsUnknownKind(t *testing.T) {
	server, _ := operatorFileServer(t)
	response := httptest.NewRecorder()
	server.uiError(response, httptest.NewRequest(http.MethodPost, "/api/ui-errors", strings.NewReader(`{"kind":"other","message":"no"}`)))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

// Item 35e check 2: a failed request's page error carries its family from the fixed list and its
// status; a family outside the list, or a status that is not one, never reaches the record.
func TestUIErrorCarriesRequestFamilyAndStatus35e(t *testing.T) {
	server, _ := operatorFileServer(t)
	channel, cancel := server.bus.Subscribe()
	defer cancel()
	for _, tc := range []struct{ body, family string }{
		{`{"kind":"unhandled rejection","message":"m","name":"Error","file":"bus.js","line":487,"family":"approve","status":409}`, "approve"},
		{`{"kind":"unhandled rejection","message":"m","name":"Error","family":"/api/sessions/s1","status":409}`, ""},
		{`{"kind":"unhandled rejection","message":"m","name":"Error","family":"approve","status":42}`, ""},
	} {
		response := httptest.NewRecorder()
		server.uiError(response, httptest.NewRequest(http.MethodPost, "/api/ui-errors", strings.NewReader(tc.body)))
		if response.Code != http.StatusNoContent {
			t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
		}
		select {
		case event := <-channel:
			data, _ := event.Data.(map[string]any)
			family, hasFamily := data["family"]
			_, hasStatus := data["status"]
			if tc.family == "" && (hasFamily || hasStatus) || tc.family != "" && (family != tc.family || data["status"] != 409) {
				t.Fatalf("body %s gave %v", tc.body, event.Data)
			}
		case <-time.After(time.Second):
			t.Fatal("UI error event not published")
		}
	}
}
