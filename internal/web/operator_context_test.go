package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/agent"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/tools"
)

type fakeOperatorTimer struct {
	clock   *fakeOperatorClock
	due     time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (t *fakeOperatorTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

type fakeOperatorClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeOperatorTimer
}

func newFakeOperatorClock() *fakeOperatorClock {
	return &fakeOperatorClock{now: time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeOperatorClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeOperatorClock) After(duration time.Duration, fn func()) operatorTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeOperatorTimer{clock: c, due: c.now.Add(duration), fn: fn}
	c.timers = append(c.timers, timer)
	return timer
}

func (c *fakeOperatorClock) Advance(duration time.Duration) {
	c.mu.Lock()
	target := c.now.Add(duration)
	for {
		var next *fakeOperatorTimer
		for _, timer := range c.timers {
			if timer.stopped || timer.fired || timer.due.After(target) || next != nil && !timer.due.Before(next.due) {
				continue
			}
			next = timer
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		c.now = next.due
		next.fired = true
		fn := next.fn
		c.mu.Unlock()
		fn()
		c.mu.Lock()
	}
}

func (c *fakeOperatorClock) Fire(timer *fakeOperatorTimer) {
	timer.fn()
}

func useFakeOperatorClock(server *Server) *fakeOperatorClock {
	clock := newFakeOperatorClock()
	server.operatorState.now = clock.Now
	server.operatorState.after = clock.After
	return clock
}

func operatorTestServer(t *testing.T) (*Server, *tools.Shell, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "harness.json")
	cfg := config.Defaults(root)
	cfg.Shell.ServiceAccount.Enabled = true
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
	server.SetShellSecurity(nil, shell)
	return server, shell, path
}

func postOperatorContext(t *testing.T, server *Server, enabled bool) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"shell":{"operator_context":false}}`
	if enabled {
		body = `{"shell":{"operator_context":true}}`
	}
	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(body))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func firstSSESnapshotOperatorContext(t *testing.T, server *Server) bool {
	t.Helper()
	host := httptest.NewServer(server.Handler())
	defer host.Close()
	request, err := http.NewRequest(http.MethodGet, host.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
	response, err := host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event events.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		if event.Type != events.Snapshot {
			t.Fatalf("first SSE event type=%q, want snapshot", event.Type)
		}
		data, ok := event.Data.(map[string]any)
		if !ok {
			t.Fatalf("snapshot data=%T", event.Data)
		}
		identity, ok := data["shell_identity"].(map[string]any)
		if !ok {
			t.Fatalf("snapshot shell_identity=%T", data["shell_identity"])
		}
		value, _ := identity["operator_context"].(bool)
		return value
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	t.Fatal("SSE ended before snapshot")
	return false
}

func TestEverySSEConnectionStartsWithCurrentOperatorContext(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	if firstSSESnapshotOperatorContext(t, server) {
		t.Fatal("initial SSE snapshot reported operator context on")
	}
	server.setOperatorContext(true, "test enable", 0)
	if !firstSSESnapshotOperatorContext(t, server) {
		t.Fatal("new SSE connection missed enabled operator context")
	}
	server.setOperatorContext(false, "test disable", 0)
	if firstSSESnapshotOperatorContext(t, server) {
		t.Fatal("new SSE connection missed disabled operator context")
	}
}

func TestOperatorContextEnableRequiresOperatorOwnedHTTPClient(t *testing.T) {
	server, shell, _ := operatorTestServer(t)
	server.operatorState.request = func(*http.Request) error { return errors.New("service identity") }

	response := postOperatorContext(t, server, true)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "service identity") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	if server.ConfigSnapshot().Shell.OperatorContext || shell.IdentityStatus().OperatorContext {
		t.Fatal("refused request enabled operator context")
	}
}

func TestServiceIdentityCanAlwaysDisableItsOwnSplit2qo(t *testing.T) {
	server, shell, _ := operatorTestServer(t)
	server.cfg.Shell.ServiceAccount.Enabled = true
	shell.Configure(server.ConfigSnapshot())
	server.operatorState.request = func(*http.Request) error { return errors.New("service identity") }
	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"shell":{"service_account":{"enabled":false}}}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || server.ConfigSnapshot().Shell.ServiceAccount.Enabled || shell.IdentityStatus().Notice != "" {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestOperatorContextIsRuntimeOnlyAndExpiresAfterIdleTimeout(t *testing.T) {
	server, shell, path := operatorTestServer(t)
	eventStream, unsubscribe := server.bus.Subscribe()
	defer unsubscribe()
	server.operatorState.request = func(*http.Request) error { return nil }
	clock := useFakeOperatorClock(server)

	response := postOperatorContext(t, server, true)
	if response.Code != http.StatusOK {
		t.Fatalf("enable status=%d body=%s", response.Code, response.Body)
	}
	status := shell.IdentityStatus()
	if !status.OperatorContext || status.OperatorContextExpiresAt == "" {
		t.Fatalf("identity after enable=%+v", status)
	}
	loaded, _, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Shell.OperatorContext {
		t.Fatal("operator context persisted to config")
	}
	clock.Advance(20 * time.Minute)
	if shell.IdentityStatus().OperatorContext || server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("operator context did not expire")
	}
	eventsSeen := drainTestEvents(eventStream, "")
	var enabled, disabled bool
	for _, event := range eventsSeen {
		if event.Type != events.OperatorContext {
			continue
		}
		data, _ := event.Data.(map[string]any)
		if data["enabled"] == true {
			enabled = true
		}
		if data["enabled"] == false && data["reason"] == "idle timeout expired" {
			disabled = true
		}
	}
	if !enabled || !disabled {
		t.Fatalf("audit events enabled=%t disabled=%t events=%#v", enabled, disabled, eventsSeen)
	}
}

func TestOperatorActivityKeepsGrantActivePastFormerAbsoluteCeiling(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	clock := useFakeOperatorClock(server)
	server.setOperatorContext(true, "test enable", 0)
	for range 7 {
		clock.Advance(10 * time.Minute)
		server.touchOperatorContext("idle window reset: tool execution completed")
	}
	if !server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("sub-window tool activity did not keep operator context active past 60 minutes")
	}
	clock.Advance(20 * time.Minute)
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("operator context remained active after a full idle window")
	}
}

func TestLongExecutionLapsesAndCompletionDoesNotResurrectGrant(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	clock := useFakeOperatorClock(server)
	server.setOperatorContext(true, "test enable", 0)
	server.touchOperatorContext("idle window reset: tool execution started")
	clock.Advance(21 * time.Minute)
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("long execution held operator context beyond the idle window")
	}
	server.touchOperatorContext("idle window reset: tool execution completed")
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("completion resurrected an expired operator grant")
	}
}

func TestManualRevokeDuringExecutionCannotBeResurrected(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	useFakeOperatorClock(server)
	server.setOperatorContext(true, "test enable", 0)
	server.touchOperatorContext("idle window reset: tool execution started")
	server.setOperatorContext(false, "disabled by operator request", 0)
	server.touchOperatorContext("idle window reset: tool execution completed")
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("completion resurrected a manually revoked operator grant")
	}
}

func TestToolActivityWithoutGrantCreatesNoGrant(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	clock := useFakeOperatorClock(server)
	server.touchOperatorContext("idle window reset: tool execution started")
	server.touchOperatorContext("idle window reset: tool execution completed")
	if server.ConfigSnapshot().Shell.OperatorContext || len(clock.timers) != 0 {
		t.Fatalf("activity created grant=%t timers=%d", server.ConfigSnapshot().Shell.OperatorContext, len(clock.timers))
	}
}

func TestStaleTimerCannotRevokeResetGrant(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	clock := useFakeOperatorClock(server)
	server.setOperatorContext(true, "test enable", 0)
	first := clock.timers[0]
	clock.Advance(10 * time.Minute)
	server.touchOperatorContext("idle window reset: tool execution started")
	clock.Fire(first)
	if !server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("stale pre-reset timer revoked the active grant")
	}
	clock.Advance(20 * time.Minute)
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("current timer did not revoke the idle grant")
	}
}

func TestBrowserAndConfigReadsDoNotResetIdleTimeout(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	clock := useFakeOperatorClock(server)
	server.setOperatorContext(true, "test enable", 0)
	clock.Advance(19 * time.Minute)
	for _, path := range []string{"/api/state", "/api/config"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: server.browserSession})
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d", path, response.Code)
		}
	}
	if !firstSSESnapshotOperatorContext(t, server) {
		t.Fatal("SSE snapshot did not report active operator context")
	}
	clock.Advance(time.Minute)
	if server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatal("browser, SSE, or config read reset the idle timeout")
	}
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

func TestOperatorContextPatchMustBeIsolatedAndTimeoutIsProtected(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	server.operatorState.request = func(*http.Request) error { return nil }

	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"shell":{"operator_context":true,"timeout_s":10}}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatalf("mixed patch status=%d body=%s", response.Code, response.Body)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"shell":{"operator_context_idle_timeout_minutes":1}}`))
	authorizeMutation(request, server)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "protected configuration file") {
		t.Fatalf("timeout patch status=%d body=%s", response.Code, response.Body)
	}
}

// Item 34w (audit row 4): no card offers operator_mode; a per-call card refuses
// it from anyone, and the global Run as you setting is left as it was.
func TestApprovalOperatorModeIsRefusedOnEveryCard(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	runner := agent.NewRunner(server.bus, tools.New(), nil, server.Connection, server.ConfigSnapshot)
	server.SetRuntime(nil, runner, nil)
	s := &session.Session{ID: "session", Run: session.RunState{Status: "running"}}
	eventCh, unsubscribe := server.bus.Subscribe()
	defer unsubscribe()
	done := make(chan string, 1)
	go func() {
		decision, _ := runner.Gate().WaitPolicyDecision(context.Background(), s, "run", "call", "shell", map[string]any{"command": "git status"})
		done <- decision
	}()
	select {
	case <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatal("approval was not published")
	}

	server.operatorState.request = func(*http.Request) error { return errors.New("not operator") }
	request := httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"session_id":"session","call_id":"call","decision":"operator_mode"}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatalf("unverified status=%d body=%s", response.Code, response.Body)
	}

	server.operatorState.request = func(*http.Request) error { return nil }
	request = httptest.NewRequest(http.MethodPost, "/api/approve", strings.NewReader(`{"session_id":"session","call_id":"call","decision":"operator_mode"}`))
	authorizeMutation(request, server)
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || server.ConfigSnapshot().Shell.OperatorContext {
		t.Fatalf("verified status=%d body=%s", response.Code, response.Body)
	}
	if err := runner.Gate().Decide(s.ID, "call", "deny"); err != nil {
		t.Fatal(err)
	}
	if decision := <-done; decision != "deny" {
		t.Fatalf("decision=%q", decision)
	}
}

func TestOperatorCommandPolicyConfigRequiresVerifiedOperator(t *testing.T) {
	server, _, _ := operatorTestServer(t)
	server.operatorState.request = func(*http.Request) error { return errors.New("not operator") }
	request := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"tools":{"shell":{"operator_commands":["git","hg"]}}}`))
	authorizeMutation(request, server)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "tools.shell.operator_commands") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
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
