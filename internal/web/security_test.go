package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/hostplatform"
	"harness/internal/identity"
)

type recordedIdentityProvider struct {
	mu                         sync.Mutex
	origin, account            string
	signIns, devices, signOuts int
	checkSignIn                func(string) error
}

func (p *recordedIdentityProvider) Origin(string) (string, error) { return p.origin, nil }
func (p *recordedIdentityProvider) Token(context.Context, string) (string, error) {
	return "planted-token", nil
}
func (p *recordedIdentityProvider) SignIn(_ context.Context, name string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.signIns++
	if p.checkSignIn != nil {
		if err := p.checkSignIn(name); err != nil {
			return "", err
		}
	}
	p.account = "someone@example.org"
	return p.account, nil
}
func (p *recordedIdentityProvider) DeviceCode(context.Context, string) (identity.DeviceAuthorization, error) {
	p.mu.Lock()
	p.devices++
	p.mu.Unlock()
	return identity.DeviceAuthorization{UserCode: "ABCD-EFGH", VerificationURL: "https://verify.example.test", Message: "Use the code", Wait: func(context.Context) (string, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.account = "someone@example.org"
		return p.account, nil
	}}, nil
}
func (p *recordedIdentityProvider) Account(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.account, nil
}
func (p *recordedIdentityProvider) SignOut(string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.signOuts++
	p.account = ""
	return nil
}

func authorizeMutation(request *http.Request, server *Server) {
	request.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
	request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
}

func TestConfigPOSTRetainsSchemaStamp(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(root)
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"approval":{"mode":"mutating"}}`))
	authorizeMutation(request, server)
	request.Host = "example.com"
	request.Header.Set("Origin", "http://example.com")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var returned config.Config
	if err := json.Unmarshal(response.Body.Bytes(), &returned); err != nil {
		t.Fatal(err)
	}
	if returned.ConfigVersion != config.CurrentConfigVersion || returned.Approval.Mode != config.ApprovalModeMutating {
		t.Fatalf("response version=%d mode=%q", returned.ConfigVersion, returned.Approval.Mode)
	}
	loaded, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ConfigVersion != config.CurrentConfigVersion || loaded.Approval.Mode != config.ApprovalModeMutating {
		t.Fatalf("disk version=%d mode=%q", loaded.ConfigVersion, loaded.Approval.Mode)
	}
}

func TestMutationGuardRequiresLaunchTokenAndSameOrigin(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())

	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"approval":{"mode":"all"}}`))
	request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Body.Len() != 0 {
		t.Fatalf("missing token status=%d body=%s", response.Code, response.Body)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"approval":{"mode":"all"}}`))
	authorizeMutation(request, server)
	request.Header.Set("Origin", "https://example.invalid")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || response.Body.Len() != 0 {
		t.Fatalf("cross-origin status=%d body=%s", response.Code, response.Body)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"approval":{"mode":"all"}}`))
	authorizeMutation(request, server)
	request.Header.Set("Origin", "http://example.com")
	request.Host = "example.com"
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("same-origin status=%d body=%s", response.Code, response.Body)
	}
}

func TestControlPlaneRequiresBrowserSession2jy(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())

	for _, target := range []string{"/api/state", "/api/events", "/api/broker/desktop"} {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("bare GET %s status=%d body=%s", target, response.Code, response.Body)
		}
	}

	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"approval":{"mode":"all"}}`))
	request.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("token without browser cookie status=%d body=%s", response.Code, response.Body)
	}
	if _, exposed := server.snapshotWithSessions(map[string]any{}, false)["mutation_token"]; exposed {
		t.Fatal("/api/state snapshot still exposes mutation_token")
	}
}

func TestBrowserCredentialBootstrapIsNotIssuedToToolDescendants2jy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<!doctype html><html><head></head><body></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	server.operatorState.request = func(*http.Request) error { return errors.New("agent_b descendant") }

	page := httptest.NewRecorder()
	server.Handler().ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/?setup=skip", nil))
	if strings.Contains(page.Body.String(), server.mutationToken) || len(page.Result().Cookies()) != 0 {
		t.Fatalf("untrusted page received browser credentials: headers=%v body=%s", page.Header(), page.Body)
	}

	bootstrap := httptest.NewRequest(http.MethodPost, "/api/browser-session", nil)
	bootstrap.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, bootstrap)
	if response.Code != http.StatusNoContent || len(response.Result().Cookies()) != 1 || !response.Result().Cookies()[0].HttpOnly {
		t.Fatalf("native bootstrap status=%d cookies=%+v", response.Code, response.Result().Cookies())
	}

	server.operatorState.request = func(*http.Request) error { return nil }
	page = httptest.NewRecorder()
	server.Handler().ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/?setup=skip", nil))
	if !strings.Contains(page.Body.String(), server.mutationToken) || len(page.Result().Cookies()) != 1 || !page.Result().Cookies()[0].HttpOnly {
		t.Fatalf("verified browser did not receive credentials: headers=%v body=%s", page.Header(), page.Body)
	}
}

func TestHostWindowActionsUseTheMutationBoundary(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	var got, title string
	server.SetHostWindowAction(func(action, value string) bool { got, title = action, value; return true })

	request := httptest.NewRequest(http.MethodPost, "/api/host-window", strings.NewReader(`{"action":"maximize"}`))
	authorizeMutation(request, server)
	request.Host = "example.com"
	request.Header.Set("Origin", "http://example.com")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || got != "maximize" {
		t.Fatalf("status=%d action=%q body=%s", response.Code, got, response.Body)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/host-window", strings.NewReader(`{"action":"title","title":"Agent_b - Fixture chat"}`))
	authorizeMutation(request, server)
	request.Host = "example.com"
	request.Header.Set("Origin", "http://example.com")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || got != "title" || title != "agent_b - Fixture chat" {
		t.Fatalf("title status=%d action=%q title=%q body=%s", response.Code, got, title, response.Body)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/host-window", strings.NewReader(`{"action":"open"}`))
	authorizeMutation(request, server)
	request.Host = "example.com"
	request.Header.Set("Origin", "http://example.com")
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid action status=%d body=%s", response.Code, response.Body)
	}
}

func TestARefusedHostWindowPressNamesTheButtonAndMissingWindow2t2(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	request := httptest.NewRequest(http.MethodPost, "/api/host-window", strings.NewReader(`{"action":"close"}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "native host window is unavailable") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	if line := output.String(); !strings.Contains(line, "button=close") || !strings.Contains(line, "no window held") {
		t.Fatalf("refused press log=%q", line)
	}
}

func TestSecurityHeaders(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	for _, name := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options", "X-Frame-Options"} {
		if response.Header().Get(name) == "" {
			t.Errorf("missing %s", name)
		}
	}
}

func TestSnapshotToolInventoryUsesPublicNames(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	raw := server.snapshotWithSessions(map[string]any{}, false)["tools"].([]map[string]string)
	names := make([]string, 0, len(raw))
	for _, item := range raw {
		names = append(names, item["name"])
		if item["description"] == "" {
			t.Errorf("tool %q has no description", item["name"])
		}
		// Item 2gb (v1.0.1): the description names the dialect the command runs
		// in — PowerShell 7 where the host has it, else 5.1 with the two chain
		// operators rewritten.
		if item["name"] == "shell" {
			dialect := strings.Contains(item["description"], "Use sh syntax.")
			if hostplatform.Desktop {
				dialect = strings.Contains(item["description"], "PowerShell 7: `&&` and `||` work.") || strings.Contains(item["description"], "Windows PowerShell 5.1: `&&` and `||` are rewritten")
			}
			if !dialect {
				t.Errorf("shell description = %q", item["description"])
			}
		}
	}
	want := config.FullToolset()
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("tool inventory = %v, want %v", names, want)
	}
}

func TestSnapshotExposesBuildIdentity(t *testing.T) {
	oldCommit, oldDirty := buildinfo.Commit, buildinfo.Dirty
	t.Cleanup(func() { buildinfo.Commit, buildinfo.Dirty = oldCommit, oldDirty })
	buildinfo.Commit, buildinfo.Dirty = "abcdef0123456789", "true"
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	info := server.snapshotWithSessions(map[string]any{}, false)["build"].(buildinfo.Info)
	if info.Commit != buildinfo.Commit || info.Display != "abcdef012345+dirty" || !info.Dirty {
		t.Fatalf("build identity = %+v", info)
	}
}

// Item 2nv (c): CREDENTIALS ARE THE OPERATOR'S PAGE AND NOTHING ELSE. A caller without
// the page's session and mutation token, and a caller carrying a phone bearer, are both
// refused — for the listing as well as for a change, because the listing names what is
// stored and where it may go.
func TestOnlyTheOperatorsPageTouchesCredentials2nv(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	SetCredentialVault(credential.NewVault(root))
	t.Cleanup(func() { SetCredentialVault(nil) })
	for _, route := range []string{"credentials.list", "credentials.add", "credentials.read", "credentials.remove"} {
		response := server.executeAppMessage("fixture-paired-device", appRequestUnit{V: 1, Kind: "request", ID: route, Route: route, Body: json.RawMessage(`{}`)}, nil)
		if !strings.Contains(string(response), `"status":501`) {
			t.Fatalf("paired device reached %s: %s", route, response)
		}
	}

	add := `{"action":"add","name":"depot","origin":"https://api.example.test:8443","secret":"planted"}`
	for _, test := range []struct {
		name    string
		build   func() *http.Request
		wantNot int
	}{
		{"no token", func() *http.Request {
			request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(add))
			request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
			return request
		}, http.StatusOK},
		{"no session", func() *http.Request {
			request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(add))
			request.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
			return request
		}, http.StatusOK},
		{"listing without the session", func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/credentials", nil)
		}, http.StatusOK},
		{"a phone bearer", func() *http.Request {
			request := httptest.NewRequest(http.MethodGet, "/api/credentials", nil)
			request.Header.Set("Authorization", "Bearer retired-browser-credential")
			return request
		}, http.StatusOK},
		{"a phone bearer changing one", func() *http.Request {
			request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(add))
			request.Header.Set("Authorization", "Bearer retired-browser-credential")
			return request
		}, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, test.build())
			if response.Code == test.wantNot {
				t.Fatalf("the caller was served: %d %s", response.Code, response.Body)
			}
			if strings.Contains(response.Body.String(), "planted") {
				t.Fatal("the refusal echoed the secret")
			}
		})
	}

	// And the operator's own page can, with the listing carrying no value. Storing is
	// DPAPI, so only this half is Windows-only; every refusal above is not.
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED the storing half: credential storage is DPAPI. The refusals above ran.")
	}
	request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(add))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("the operator's page was refused: %d %s", response.Code, response.Body)
	}
	if strings.Contains(response.Body.String(), "planted") {
		t.Fatalf("the answer carries the secret: %s", response.Body)
	}
	if !strings.Contains(response.Body.String(), "https://api.example.test:8443") {
		t.Fatalf("the answer does not list the credential: %s", response.Body)
	}
}

func TestBrowserDataIsPageOnly2ym(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r := httptest.NewRequest(method, "/api/browser-data", nil)
		r.Header.Set("Authorization", "Bearer fixture-phone")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("uncredentialed %s: %d", method, w.Code)
		}
	}
	for _, route := range []string{"browser.data", "browser.data.clear"} {
		response := server.executeAppMessage("fixture-paired-device", appRequestUnit{V: 1, Kind: "request", ID: route, Route: route, Body: json.RawMessage(`{}`)}, nil)
		if !strings.Contains(string(response), `"status":501`) {
			t.Fatal(string(response))
		}
	}
	setter, ok := any(server).(interface {
		SetBrowserData(func(bool) (int64, error))
	})
	if !ok {
		t.Fatal("browser data handler unavailable")
	}
	calls := 0
	setter.SetBrowserData(func(clear bool) (int64, error) {
		calls++
		if clear {
			return 0, nil
		}
		return 4096, nil
	})
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r := httptest.NewRequest(method, "/api/browser-data", nil)
		r.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		want := http.StatusForbidden
		if method == http.MethodPost {
			want = http.StatusUnauthorized
		}
		if w.Code != want || calls != 0 {
			t.Fatal("browser data did not require token", method, w.Code, calls)
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r := httptest.NewRequest(method, "/api/browser-data", nil)
		r.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
		r.Header.Set("X-AgentB-Mutation-Token", server.mutationToken)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		want := `"bytes":4096`
		if method == http.MethodPost {
			want = `"bytes":0`
		}
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Body.String())
		}
	}
}

func TestLoginManagement2yd(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: root}, events.NewBus())
	SetCredentialVault(credential.NewVault(root))
	t.Cleanup(func() { SetCredentialVault(nil) })
	for _, action := range []string{"remove", "list"} {
		for _, mode := range []string{"no-session", "no-token", "phone", "page"} {
			t.Run(action+"/"+mode, func(t *testing.T) {
				body := `{"action":"` + action + `","name":"example-login","user":"someone","host":"example.org","secret":"planted-login-secret"}`
				method := http.MethodPost
				if action == "list" {
					method = http.MethodGet
				}
				r := httptest.NewRequest(method, "/api/credentials", strings.NewReader(body))
				authorizeMutation(r, server)
				if mode == "no-session" {
					r.Header.Del("Cookie")
				}
				if mode == "no-token" {
					r.Header.Del("X-AgentB-Mutation-Token")
				}
				if mode == "phone" {
					r = r.WithContext(context.WithValue(r.Context(), pairedDeviceContextKey{}, "fixture-device"))
				}
				if mode == "page" && runtime.GOOS != "windows" {
					t.Skip("DPAPI")
				}
				w := httptest.NewRecorder()
				server.Handler().ServeHTTP(w, r)
				if (w.Code == 200) != (mode == "page") {
					t.Fatalf("status=%d body=%s", w.Code, w.Body)
				}
				if strings.Contains(w.Body.String(), "planted-login-secret") {
					t.Fatal("secret exposed")
				}
			})
		}
	}
}

func TestOperatorsPageRevealsOneStoredConnectionKey2qn(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI is Windows-only")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Connections[0].Credential = "acme"
	bus := events.NewBus()
	eventStream, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, bus)
	const planted = "planted-key-2qn"
	stored, err := credential.NewNamed(root, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := stored.Write([]byte(planted)); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/connections/local/key", nil)
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), planted) {
		t.Fatalf("reveal status=%d body=%s", response.Code, response.Body)
	}
	eventJSON, err := json.Marshal(drainTestEvents(eventStream, ""))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(eventJSON, []byte(planted)) {
		t.Fatalf("revealed key entered the event/telemetry stream: %s", eventJSON)
	}

	phone := httptest.NewRequest(http.MethodPost, "/api/connections/local/key", nil)
	phone.Header.Set("Authorization", "Bearer retired-browser-credential")
	phoneResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(phoneResponse, phone)
	if phoneResponse.Code == http.StatusOK || strings.Contains(phoneResponse.Body.String(), planted) {
		t.Fatalf("phone reveal status=%d body=%s", phoneResponse.Code, phoneResponse.Body)
	}
}

func TestOperatorsPageManagesEntraSignIn2nw(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the credential store is DPAPI")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	vault := credential.NewVault(root)
	SetCredentialVault(vault)
	t.Cleanup(func() { SetCredentialVault(nil); SetIdentityProvider("entra", nil) })
	provider := &recordedIdentityProvider{origin: "https://api.example.test"}
	SetIdentityProvider("entra", provider)

	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(body))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	added := post(`{"action":"add_entra","name":"work-api","origin":"https://api.example.test","tenant":"tenant-placeholder","client_id":"client-placeholder","scopes":"api.read api.write"}`)
	if added.Code != http.StatusOK || !strings.Contains(added.Body.String(), `"kind":"entra"`) || strings.Contains(added.Body.String(), "tenant-placeholder") {
		t.Fatalf("add response=%d %s", added.Code, added.Body)
	}
	provider.signOuts = 0
	signed := post(`{"action":"sign_in","name":"work-api"}`)
	if signed.Code != http.StatusOK || provider.signIns != 1 || !strings.Contains(signed.Body.String(), "someone@example.org") {
		t.Fatalf("sign-in response=%d %s calls=%d", signed.Code, signed.Body, provider.signIns)
	}
	device := post(`{"action":"device_code","name":"work-api"}`)
	if device.Code != http.StatusOK || provider.devices != 1 || !strings.Contains(device.Body.String(), "ABCD-EFGH") || !strings.Contains(device.Body.String(), "https://verify.example.test") {
		t.Fatalf("device response=%d %s calls=%d", device.Code, device.Body, provider.devices)
	}
	time.Sleep(10 * time.Millisecond)
	signedOut := post(`{"action":"sign_out","name":"work-api"}`)
	if signedOut.Code != http.StatusOK || provider.signOuts != 1 || !strings.Contains(signedOut.Body.String(), `"sign_in_needed":true`) {
		t.Fatalf("sign-out response=%d %s calls=%d", signedOut.Code, signedOut.Body, provider.signOuts)
	}
}

func TestMicrosoftSignInCreatesDefaultsOnlyFromTheSettingsPost2zh(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	vault := credential.NewVault(root)
	provider := &recordedIdentityProvider{origin: "https://graph.microsoft.com:443"}
	SetCredentialVault(vault)
	SetIdentityProvider("entra", provider)
	t.Cleanup(func() { SetCredentialVault(nil); SetIdentityProvider("entra", nil) })
	post := func(authorized bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(`{"action":"sign_in","name":"microsoft","origin":"https://graph.microsoft.com:443"}`))
		if authorized {
			authorizeMutation(request, server)
		}
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	if refused := post(false); refused.Code < 400 || provider.signIns != 0 || vault.Has(credential.MicrosoftName) {
		t.Fatalf("unauthorized post code=%d calls=%d", refused.Code, provider.signIns)
	}
	changed, cancel := vault.Changes("entra", credential.MicrosoftName, "https://graph.microsoft.com:443")
	defer cancel()
	if signed := post(true); signed.Code != http.StatusOK || provider.signIns != 1 || !strings.Contains(signed.Body.String(), `"microsoft":true`) || strings.Contains(signed.Body.String(), credential.MicrosoftClient) {
		t.Fatalf("authorized post code=%d calls=%d body=%s", signed.Code, provider.signIns, signed.Body)
	}
	select {
	case <-changed:
	default:
		t.Fatal("completed sign-in did not wake the waiting call")
	}
	definition, _, err := vault.Entra(credential.MicrosoftName)
	if err != nil || definition.Tenant != "organizations" || definition.ClientID != credential.MicrosoftClient || len(definition.Scopes) != 1 || definition.Scopes[0] != "https://graph.microsoft.com/.default" {
		t.Fatalf("built-in definition=%+v err=%v", definition, err)
	}
}

func TestMicrosoftRefusalLeavesTheCallWaitingForAdvancedSignIn2zl(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows protects the fixture credential store")
	}
	const origin = "https://graph.microsoft.com:443"
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	vault := credential.NewVault(root)
	provider := &recordedIdentityProvider{origin: origin, checkSignIn: func(name string) error {
		definition, _, err := vault.Entra(name)
		if err != nil {
			return err
		}
		if definition.ClientID != "client-fixture" {
			return fmt.Errorf("AADSTS65002: fixture tenant refused the built-in client")
		}
		return nil
	}}
	SetCredentialVault(vault)
	SetIdentityProvider("entra", provider)
	t.Cleanup(func() { SetCredentialVault(nil); SetIdentityProvider("entra", nil) })
	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/credentials", strings.NewReader(body))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	changed, cancel := vault.Changes("entra", credential.MicrosoftName, origin)
	defer cancel()
	refused := post(`{"action":"sign_in","name":"microsoft","origin":"https://graph.microsoft.com:443"}`)
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "This tenant refused the Microsoft client. Enter a client ID under Advanced.") {
		t.Fatalf("built-in sign-in: %d %s", refused.Code, refused.Body)
	}
	select {
	case <-changed:
		t.Fatal("refused sign-in woke the waiting call")
	default:
	}
	signed := post(`{"action":"sign_in","name":"microsoft","origin":"https://graph.microsoft.com:443","client_id":"client-fixture","tenant":"tenant-fixture","scopes":"api.read"}`)
	if signed.Code != http.StatusOK || provider.signIns != 2 || !strings.Contains(signed.Body.String(), "someone@example.org") {
		t.Fatalf("override sign-in: %d %s, attempts=%d", signed.Code, signed.Body, provider.signIns)
	}
	select {
	case <-changed:
	default:
		t.Fatal("successful override did not wake the matching call")
	}
}

// Item 2o9 CHECKS 2-4 at the registry: the toggle writes the one Run entry Windows'
// Startup page lists; Windows turning it off reads back Off; on, the entry starts
// the app through the hidden host in background sign-in mode. The keys are
// pointed at a scratch path, so the operator's own Run key is never touched.
func TestSignInStartIsWindowsOwnSwitch2o9(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Run entry is Windows'")
	}
	scratch := fmt.Sprintf(`Software\AgentB-test-2o9-%d`, os.Getpid())
	savedRun, savedApproved := signInRunKey, signInApprovedKey
	signInRunKey, signInApprovedKey = scratch+`\Run`, scratch+`\StartupApproved\Run`
	t.Cleanup(func() {
		signInRunKey, signInApprovedKey = savedRun, savedApproved
		_ = exec.Command("reg.exe", "delete", `HKCU\`+scratch, "/f").Run()
	})
	root := t.TempDir()
	cfg := config.Defaults(root)
	server := newTestServer(t, &cfg, filepath.Join(root, "harness.json"), root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, events.NewBus())
	call := func(method, body string) bool {
		request := httptest.NewRequest(method, "/api/sign-in-start", strings.NewReader(body))
		authorizeMutation(request, server)
		request.Host = "example.com"
		request.Header.Set("Origin", "http://example.com")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		var result struct{ Enabled bool }
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("%s status=%d body=%s", method, response.Code, response.Body)
		}
		return result.Enabled
	}
	if call(http.MethodGet, "") {
		t.Fatal("nothing is registered, yet the switch reads On")
	}
	if !call(http.MethodPost, `{"enabled":true}`) {
		t.Fatal("turning it on did not read back On")
	}
	command, err := exec.Command("reg.exe", "query", `HKCU\`+signInRunKey, "/v", signInValue).Output()
	if err != nil || !strings.Contains(string(command), "Agent_b.exe") || !strings.Contains(string(command), "-at-logon") || !strings.Contains(string(command), "-installed-launch") || strings.Contains(string(command), "-window") || strings.Contains(string(command), "powershell") || strings.Contains(string(command), ".ps1") {
		t.Fatalf("the Run entry does not start the app in hidden sign-in mode: %s (%v)", command, err)
	}
	// Windows' Startup page switching it off writes 03 to StartupApproved.
	if err := exec.Command("reg.exe", "add", `HKCU\`+signInApprovedKey, "/v", signInValue, "/t", "REG_BINARY", "/d", "030000000000000000000000", "/f").Run(); err != nil {
		t.Fatal(err)
	}
	if call(http.MethodGet, "") {
		t.Fatal("Windows turned it off, yet agent_b reads On")
	}
	if call(http.MethodPost, `{"enabled":false}`) {
		t.Fatal("turning it off did not read back Off")
	}
	if exec.Command("reg.exe", "query", `HKCU\`+signInRunKey, "/v", signInValue).Run() == nil {
		t.Fatal("the Run entry survived turning it off")
	}
}

type streamingIdentityFixture struct{ recordedIdentityProvider }

func (p *streamingIdentityFixture) Interactive(ctx context.Context, name string, openURL func(string) error) (string, error) {
	if err := openURL("https://identity.example.test/authorize?redirect_uri=http%3A%2F%2F127.0.0.1%3A43210%2Fcallback"); err != nil {
		return "", err
	}
	return p.SignIn(ctx, name)
}

func TestHeadlessCredentialSignInStreamsLinkAndResult(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("credential storage unavailable")
	}
	vault := credential.NewVault(t.TempDir())
	if err := vault.PutEntra("fixture", "https://identity.example.test", "tenant", "client", []string{"fixture.read"}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/credentials", nil)
	provider := &streamingIdentityFixture{}
	server := &Server{}
	server.headlessCredentialSignIn(response, req, provider, vault, "fixture")
	decoder := json.NewDecoder(response.Body)
	var first map[string]string
	if err := decoder.Decode(&first); err != nil || first["callback_port"] != "43210" || !strings.HasPrefix(first["authorization_url"], "https://identity.example.test/") || !response.Flushed {
		t.Fatalf("missing sign-in URL: %v", err)
	}
	var last map[string]json.RawMessage
	if err := decoder.Decode(&last); err != nil || last["credentials"] == nil || provider.signIns != 1 {
		t.Fatalf("missing completed listing: %v", err)
	}
}
