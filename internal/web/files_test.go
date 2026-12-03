package web

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/projection"
	"harness/internal/session"
)

func TestDeliveredSVGRequiresItsRetainedChatAndImageDestination(t *testing.T) {
	root := t.TempDir()
	const name = "Overview café.svg"
	original := bytes.Repeat([]byte("x"), (1<<20)+1)
	if err := os.WriteFile(filepath.Join(root, name), original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), t.TempDir(), RuntimeRoots{Workspace: root}, events.NewBus())
	server.SetReplay(&projection.Replay{Sessions: map[string]projection.Snapshot{
		"source": {Workspace: root, Chat: []projection.ChatEntry{{
			Key: "tool:draw", Type: "tool", Name: "write_file", ToolWorkspace: root,
			Result: map[string]any{"ok": true, "file": map[string]any{"path": name}},
		}}},
		"other": {Workspace: root},
	}})
	handler := server.Handler()
	request := func(verb, chat, path, preview, dest string, browser bool) *httptest.ResponseRecorder {
		query := url.Values{"session": {chat}, "path": {path}, "call": {"draw"}, "preview": {preview}}
		req := httptest.NewRequest(verb, "/api/delivered-svg?"+query.Encode(), nil)
		req.Header.Set("Sec-Fetch-Dest", dest)
		if browser {
			req.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	for _, check := range []struct {
		verb, chat, path, preview, dest string
		browser                         bool
		status                          int
	}{
		{"HEAD", "source", name, "", "", false, http.StatusUnauthorized},
		{"GET", "other", name, "", "", true, http.StatusNotFound},
		{"GET", "source", "../outside.svg", "", "", true, http.StatusNotFound},
		{"GET", "source", name, "1", "document", true, http.StatusNotFound},
		{"GET", "source", name, "1", "image", true, http.StatusRequestEntityTooLarge},
	} {
		res := request(check.verb, check.chat, check.path, check.preview, check.dest, check.browser)
		if res.Code != check.status {
			t.Errorf("%+v returned %d", check, res.Code)
		}
	}
	raw := request("GET", "source", name, "", "document", true)
	disposition, params, err := mime.ParseMediaType(raw.Header().Get("Content-Disposition"))
	if raw.Code != http.StatusOK || err != nil || disposition != "attachment" || params["filename"] != name ||
		raw.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(raw.Body.Bytes(), original) {
		t.Fatalf("oversized preview changed the authorized download: status=%d disposition=%q filename=%q", raw.Code, disposition, params["filename"])
	}
	t.Logf("preview refused at %d bytes while its original download returned all bytes", len(original))
}

func TestFilesRouteDownloadsWorkspaceBytesAndRefusesJailEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	want := []byte("finished artifact\n")
	if err := os.MkdirAll(filepath.Join(workspace, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "reports", "final.txt"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), t.TempDir(), RuntimeRoots{Workspace: workspace}, events.NewBus())

	request := httptest.NewRequest(http.MethodGet, "/api/files/reports/final.txt", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	body, _ := io.ReadAll(response.Result().Body)
	if response.Code != http.StatusOK || string(body) != string(want) {
		t.Fatalf("status=%d body=%q", response.Code, body)
	}
	if disposition := response.Header().Get("Content-Disposition"); !strings.Contains(disposition, "attachment") || !strings.Contains(disposition, "final.txt") {
		t.Fatalf("Content-Disposition=%q", disposition)
	}

	escape := httptest.NewRequest(http.MethodGet, "/api/files/"+url.PathEscape(outside), nil)
	escape.URL.Path = "/api/files/" + outside
	refused := httptest.NewRecorder()
	server.file(refused, escape)
	if refused.Code != http.StatusNotFound || strings.Contains(refused.Body.String(), "secret") {
		t.Fatalf("jail escape status=%d body=%q", refused.Code, refused.Body.String())
	}

	directory := httptest.NewRequest(http.MethodGet, "/api/files/reports", nil)
	listed := httptest.NewRecorder()
	server.Handler().ServeHTTP(listed, directory)
	if listed.Code != http.StatusNotFound || strings.Contains(listed.Body.String(), "final.txt") {
		t.Fatalf("directory status=%d body=%q", listed.Code, listed.Body.String())
	}
}

func TestOpenFolderUsesJailResolvedWorkspaceFile(t *testing.T) {
	workspace := t.TempDir()
	path := filepath.Join(workspace, "result.txt")
	if err := os.WriteFile(path, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(workspace)
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), t.TempDir(), RuntimeRoots{Workspace: workspace}, events.NewBus())
	opened := ""
	server.openFolder = func(value string) error { opened = value; return nil }
	request := httptest.NewRequest(http.MethodPost, "/api/open-folder", strings.NewReader(`{"path":"result.txt"}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !session.SamePath(opened, path) {
		t.Fatalf("status=%d opened=%q body=%s", response.Code, opened, response.Body)
	}
}

// Item 2ep: the chip opens a delivered document with the operator's default
// application, never a file type whose default action runs it.
func TestOpenFileOpensDocumentsOnlyInsideTheWorkspace(t *testing.T) {
	workspace := t.TempDir()
	for name, body := range map[string]string{"report.xlsx": "xlsx", "run.bat": "@echo off"} {
		if err := os.WriteFile(filepath.Join(workspace, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Defaults(workspace)
	server := newTestServer(t, &cfg, filepath.Join(t.TempDir(), "harness.json"), t.TempDir(), RuntimeRoots{Workspace: workspace}, events.NewBus())
	opened := []string{}
	server.openFile = func(value string) error { opened = append(opened, value); return nil }
	call := func(body string) int {
		request := httptest.NewRequest(http.MethodPost, "/api/open-file", strings.NewReader(body))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response.Code
	}
	if code := call(`{"path":"report.xlsx"}`); code != http.StatusOK || len(opened) != 1 || !session.SamePath(opened[0], filepath.Join(workspace, "report.xlsx")) {
		t.Fatalf("xlsx status=%d opened=%v", code, opened)
	}
	if code := call(`{"path":"run.bat"}`); code != http.StatusUnsupportedMediaType || len(opened) != 1 {
		t.Fatalf("bat status=%d opened=%v", code, opened)
	}
	if code := call(`{"path":"../outside.xlsx"}`); code != http.StatusNotFound || len(opened) != 1 {
		t.Fatalf("escape status=%d opened=%v", code, opened)
	}
}
