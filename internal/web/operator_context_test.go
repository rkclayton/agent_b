package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

func operatorTestServer(t *testing.T) (*Server, *tools.Shell, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(root)
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	server := newTestServer(t, &cfg, path, root, RuntimeRoots{Application: root, Data: root, Workspace: cfg.Workspace}, bus)
	writers, err := events.NewWriters(filepath.Join(root, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writers.Close() })
	server.SetRegistry(session.NewRegistry(bus, writers, server.Connection, 0, server.ConfigSnapshot))
	shell := tools.NewShell(cfg.Shell)
	return server, shell, path
}

func TestCredentialConsentSettingsRequireOperator2ye(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	server.operatorState.request = func(*http.Request) error { return errors.New("not operator") }
	for _, body := range []string{`{"credentials":{"ask_before_use":false}}`, `{"credentials":{"idle_hours":0}}`} {
		request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(body))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "credentials.") {
			t.Fatalf("status=%d body=%s", response.Code, response.Body)
		}
	}
}

func TestUntrustedOperatorConfirmationSettingRequiresVerifiedUser(t *testing.T) {
	server, _, path := operatorTestServer(t)
	for _, verified := range []bool{false, true} {
		server.operatorState.request = func(*http.Request) error {
			if !verified {
				return errors.New("service identity")
			}
			return nil
		}
		request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"shell":{"ask_untrusted_operator":false}}`))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if !verified {
			if response.Code != http.StatusForbidden || !server.ConfigSnapshot().Shell.ConfirmUntrustedOperator() {
				t.Fatalf("unverified update status=%d body=%s", response.Code, response.Body)
			}
			continue
		}
		if response.Code != http.StatusOK || server.ConfigSnapshot().Shell.ConfirmUntrustedOperator() {
			t.Fatalf("verified update status=%d body=%s", response.Code, response.Body)
		}
		restored, _, _, err := config.Load(path)
		if err != nil || restored.Shell.ConfirmUntrustedOperator() {
			t.Fatalf("explicit false did not survive reload: %v", err)
		}
	}
}

func TestRunAsYouRevokeRequiresVerifiedOperator(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	cfg := server.ConfigSnapshot()
	item, err := server.registry.Create("", config.AgentID(cfg.Agents[0].Name), cfg.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)

	server.operatorState.request = func(*http.Request) error { return errors.New("not operator") }
	request := httptest.NewRequest(http.MethodPost, "/api/sessions/"+item.ID+"/grants/revoke", nil)
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("unverified status=%d body=%s", response.Code, response.Body)
	}

	server.operatorState.request = func(*http.Request) error { return nil }
	request = httptest.NewRequest(http.MethodPost, "/api/sessions/"+item.ID+"/grants/revoke", nil)
	authorizeMutation(request, server)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"revoked":true`) {
		t.Fatalf("verified status=%d body=%s", response.Code, response.Body)
	}
}

// Item 30x: grants pressed on the prompt are listed in state at once, Revoke removes one
// from the store so the same call asks again, Revoke all empties the list, and a second
// profile's grants are not listed under the first.
func TestAlwaysAllowedListsRevokesAndStaysPerProfile30x(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	store := filepath.Join(t.TempDir(), "standing-grants.json")
	runner.Gate().SetStandingGrantStore(store)
	s := &session.Session{ID: "session", Run: session.RunState{Status: "running"}}
	eventCh, unsubscribe := server.bus.Subscribe()
	defer unsubscribe()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		authorizeMutation(request, server)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, response.Code, response.Body)
		}
		return response
	}
	listed := func() (rows []string) {
		var state struct {
			StandingGrants []agent.StandingGrant `json:"standing_grants"`
		}
		_ = json.Unmarshal(call(http.MethodGet, "/api/state", "").Body.Bytes(), &state)
		for _, grant := range state.StandingGrants {
			rows = append(rows, grant.Kind+" "+grant.Subject)
		}
		return rows
	}
	n := 0
	// ask runs one call; it reports whether the prompt was raised, answering it with decision.
	ask := func(name string, args map[string]any, decision string) bool {
		n++
		id := "call-" + strings.Repeat("x", n)
		done := make(chan string, 1)
		go func() {
			value, _ := runner.Gate().WaitPolicyDecision(context.Background(), s, "run", id, name, args)
			done <- value
		}()
		select {
		case value := <-done:
			return value != "approve"
		case event := <-eventCh:
			if event.Type != "approval.required" {
				t.Fatalf("event=%s", event.Type)
			}
			t.Logf("journal: %s %s %v", event.Type, name, event.Data.(map[string]any)["standing_grant"])
			call(http.MethodPost, "/api/approve", `{"session_id":"session","call_id":"`+id+`","decision":"`+decision+`"}`)
			<-done
			<-eventCh
			return true
		case <-time.After(2 * time.Second):
			t.Fatal("no decision and no prompt")
		}
		return false
	}
	calls := []struct {
		name string
		args map[string]any
	}{
		{"call_service", map[string]any{"connector": map[string]any{"entry": map[string]any{"name": "tickets"}}}},
		{"write_file", map[string]any{"path": filepath.Join(filepath.Dir(store), "notes")}},
		{"fetch_url", map[string]any{"url": "https://api.example.com/v1/items"}},
	}
	for i, c := range calls {
		if !ask(c.name, c.args, "approve") || len(listed()) != i+1 {
			t.Fatalf("grant %d not listed at once: %v", i, listed())
		}
	}
	if rows := listed(); strings.Join(rows, "|") != "connector tickets|host api.example.com|folder "+filepath.Join(filepath.Dir(store), "notes") {
		t.Fatalf("rows=%v", rows)
	}
	for _, c := range calls {
		if ask(c.name, c.args, "deny") {
			t.Fatal("a granted call asked again")
		}
	}
	call(http.MethodPost, "/api/standing-grants", `{"id":"policy|fetch_url|host:api.example.com"}`) // item 34w: ids name card and tool
	data, _ := os.ReadFile(store)
	if len(listed()) != 2 || strings.Contains(string(data), "api.example.com") || !ask(calls[2].name, calls[2].args, "deny") {
		t.Fatalf("revoke one: rows=%v store=%s", listed(), data)
	}
	server.mu.Lock()
	first := server.cfg.Profiles.Active
	server.cfg.Profiles.Active = "Second"
	server.mu.Unlock()
	if len(listed()) != 0 || !ask(calls[0].name, calls[0].args, "approve") || len(listed()) != 1 {
		t.Fatalf("second profile rows=%v", listed())
	}
	server.mu.Lock()
	server.cfg.Profiles.Active = first
	server.mu.Unlock()
	var body struct {
		StandingGrants []agent.StandingGrant `json:"standing_grants"`
	}
	_ = json.Unmarshal(call(http.MethodGet, "/api/standing-grants", "").Body.Bytes(), &body)
	if len(body.StandingGrants) != 2 || len(listed()) != 2 {
		t.Fatalf("first profile shows another's grants: %v", listed())
	}
	for _, grant := range body.StandingGrants {
		call(http.MethodPost, "/api/standing-grants", `{"id":`+strconvQuote(grant.ID)+`}`)
	}
	if len(listed()) != 0 {
		t.Fatalf("revoke all left %v", listed())
	}
	for _, c := range calls {
		if !ask(c.name, c.args, "deny") {
			t.Fatalf("%s did not ask again after revoke all", c.name)
		}
	}
}

func strconvQuote(value string) string { data, _ := json.Marshal(value); return string(data) }
