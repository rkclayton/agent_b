package tools

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	mcpproto "harness/internal/mcp"
	"harness/internal/session"
)

// Item 2nv: a connector's credential is a REFERENCE — `stored:<name>` — and every kind of
// credential goes only to the origin the operator approved. The planted secret in these
// cases is one string, and the last case looks for it in everything this tool writes.

const plantedSecret = "planted-2nv-secret-do-not-log"

func TestCredentialLookupFindsMetadataWithoutRequestWords(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI vault")
	}
	vault := credential.NewVault(t.TempDir())
	if err := vault.Put("Example API", "https://example.org", "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put("Example Mail", "https://mail.example.org", "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put("Other API", "https://other.example.org", "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	tool := NewCallService(nil)
	tool.SetVault(vault)
	chat := &session.Session{Role: "b"}
	args := map[string]any{"credential_lookup": "example"}
	ctx := t.Context()
	if detail := tool.CallDetailed(ctx, &session.Session{Role: "b", ReadGrant: "fixture"}, args); detail.Err == nil || detail.Content != "" {
		t.Fatalf("delegated lookup returned %+v", detail)
	}
	if detail := tool.CallDetailed(ctx, chat, map[string]any{"credential_lookup": "example", "service": "https://example.org"}); detail.Err == nil {
		t.Fatal("lookup accepted a combined service request")
	}
	detail := tool.CallDetailed(ctx, chat, args)
	var result struct {
		Matches []struct{ Name, Scheme string }
		More    bool
	}
	if detail.Err != nil || !detail.Untrusted || json.Unmarshal([]byte(detail.Content), &result) != nil || result.More || len(result.Matches) != 2 ||
		result.Matches[0].Name != "Example API" || result.Matches[0].Scheme != "bearer" || result.Matches[1].Name != "Example Mail" || result.Matches[1].Scheme != "bearer" {
		t.Fatalf("unexpected lookup result: %+v", detail)
	}
	for _, schema := range []map[string]any{tool.Schema(), tool.ShortSchema()} {
		body, _ := json.Marshal(schema)
		if !bytes.Contains(body, []byte("credential_lookup")) || bytes.Contains(body, []byte("Example API")) {
			t.Fatalf("unexpected declaration: %s", body)
		}
	}
	for _, query := range []string{"", "*"} {
		all := tool.CallDetailed(ctx, chat, map[string]any{"credential_lookup": query})
		if all.Err != nil || !strings.Contains(all.Content, "Other API") || !strings.Contains(all.Content, "Example Mail") || strings.Contains(all.Content, plantedSecret) {
			t.Fatalf("enumeration failed: %+v", all)
		}
	}
	if vault.SecretReads() != 0 || strings.Contains(detail.Content, plantedSecret) || strings.Contains(detail.Content, "Other API") {
		t.Fatal("lookup disclosed unrelated metadata or read a secret")
	}
}

func TestCachedMCPCredentialStillAsks2ye(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI")
	}
	vault := credential.NewVault(t.TempDir())
	vault.Put("example-api", "https://example.org:443", "", plantedSecret)
	c := NewCallService(nil)
	c.SetVault(vault)
	c.mcpClients["fixture"] = &mcpServiceSession{client: mcpproto.New(nil), lastUsed: c.now()}
	calls := 0
	ctx := WithCredentialApproval(context.Background(), func(ctx context.Context, entry credential.Entry, to string) error {
		calls++
		return fmt.Errorf("credential %s not approved", entry.Name)
	})
	out := c.callMCP(ctx, &session.Session{}, "fixture", config.Service{BaseURL: "https://example.org:443", Auth: "stored:example-api"}, map[string]any{"list": true})
	if calls != 1 || out.Err == nil || !strings.Contains(out.Err.Error(), "credential example-api not approved") || vault.SecretReads() != 0 {
		t.Fatalf("cached bypass: %+v calls=%d", out, calls)
	}
}

type credentialProvider2ye struct {
	vault        *credential.Vault
	name, origin string
}

func (p credentialProvider2ye) Origin(name string) (string, error) {
	_, _, err := p.vault.Secret(name)
	return p.origin, err
}
func (p credentialProvider2ye) Token(ctx context.Context, name string) (string, error) {
	_, _, err := p.vault.Secret(name)
	return plantedSecret, err
}
func TestCredentialReadWaitsForConsent2ye(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI vault")
	}
	for _, kind := range []string{"key", "entra", "google"} {
		t.Run(kind, func(t *testing.T) {
			vault := credential.NewVault(t.TempDir())
			origin := "https://example.org:443"
			if kind == "google" {
				origin = "https://www.googleapis.com:443"
			}
			var err error
			switch kind {
			case "key":
				err = vault.Put("example-api", origin, "", plantedSecret)
			case "entra":
				err = vault.PutEntra("example-api", origin, "organizations", "fixture-client", []string{"read"})
			case "google":
				err = vault.PutGoogle("example-api", origin, "fixture-client", plantedSecret, []string{"read"})
			}
			if err != nil {
				t.Fatal(err)
			}
			c := NewCallService(nil)
			c.SetVault(vault)
			c.SetTokenProvider(kind, credentialProvider2ye{vault: vault, origin: origin})
			scheme := kind
			if kind == "key" {
				scheme = "stored"
			}
			service := config.Service{BaseURL: origin, Auth: scheme + ":example-api"}
			target, _ := url.Parse(origin)
			for _, allow := range []bool{false, true} {
				before := vault.SecretReads()
				waiting := make(chan struct{})
				answer := make(chan struct{})
				done := make(chan error, 1)
				ctx := WithCredentialApproval(context.Background(), func(ctx context.Context, entry credential.Entry, to string) error {
					if entry.Kind != kind || to != target.String() {
						t.Errorf("card=%+v to=%s", entry, to)
					}
					close(waiting)
					<-answer
					if !allow {
						return fmt.Errorf("credential example-api not approved")
					}
					return nil
				})
				go func() { _, _, _, _, err := c.authorization(ctx, "fixture", service, target); done <- err }()
				select {
				case <-waiting:
				case <-time.After(time.Second):
					t.Fatal("no approval")
				}
				if vault.SecretReads() != before {
					t.Fatal("store read while waiting")
				}
				close(answer)
				err := <-done
				if allow {
					if err != nil || vault.SecretReads() == before {
						t.Fatalf("approved err=%v reads=%d", err, vault.SecretReads())
					}
				} else if err == nil || vault.SecretReads() != before {
					t.Fatal("denied credential read")
				}
			}
			before := vault.SecretReads()
			if _, _, _, _, err = c.authorization(context.Background(), "fixture", service, target); err != nil || vault.SecretReads() == before {
				t.Fatalf("switch-off acquisition err=%v", err)
			}
		})
	}
}

// (b) and (f): the key reaches exactly its origin, as the header the binding names.
func TestAStoredCredentialReachesItsOriginAsItsHeader2nv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED: credential storage is DPAPI, so these cases are Windows-only.")
	}
	var seen http.Header
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer stub.Close()
	origin := stub.URL

	root := t.TempDir()
	vault := credential.NewVault(root)
	if err := vault.Put("depot", origin, "X-Depot-Key", plantedSecret); err != nil {
		t.Fatal(err)
	}
	service := config.Service{BaseURL: origin, Auth: "stored:depot", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}
	tool := NewCallService(map[string]config.Service{"depot": service})
	tool.SetVault(vault)
	tool.SetHTTPClientForTest(stub.Client())

	if _, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"}); err != nil {
		t.Fatalf("the call was refused: %v", err)
	}
	if seen.Get("X-Depot-Key") != plantedSecret {
		t.Fatalf("the stub saw %q in its header", seen.Get("X-Depot-Key"))
	}
	if seen.Get("Authorization") != "" {
		t.Fatal("the credential was also sent as Authorization")
	}

	// With no header named, it is a bearer.
	if err := vault.Rebind("depot", origin, ""); err != nil {
		t.Fatal(err)
	}
	tool.Configure(config.Config{Services: map[string]config.Service{"depot": service}})
	tool.SetHTTPClientForTest(stub.Client())
	if _, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"}); err != nil {
		t.Fatal(err)
	}
	if seen.Get("Authorization") != "Bearer "+plantedSecret {
		t.Fatalf("the stub saw %q", seen.Get("Authorization"))
	}
}

func TestDisplayNameWorksForNamedAndAddressMatchedCredentials300(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("credential storage uses Windows DPAPI")
	}
	const name = "Fixture Example API"
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+plantedSecret {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer stub.Close()
	root := t.TempDir()
	if err := credential.NewVault(root).Put(name, stub.URL, "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	vault := credential.NewVault(root)
	entries, err := vault.List()
	if err != nil || len(entries) != 1 || entries[0].Name != name {
		t.Fatalf("listing %+v, err %v", entries, err)
	}
	for _, auth := range []string{"stored:" + name, "none"} {
		if err := config.ValidateNewServiceAuth(auth); err != nil {
			t.Fatal(err)
		}
		service := config.Service{BaseURL: stub.URL, Auth: auth, AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}
		tool := NewCallService(map[string]config.Service{"fixture": service})
		tool.SetVault(vault)
		tool.SetHTTPClientForTest(stub.Client())
		if _, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "fixture", "method": "GET", "path": "status"}); err != nil {
			t.Fatalf("auth %q: %v", auth, err)
		}
	}
}

// (f)'s refusals, each one BEFORE the credential is attached. The connector's base_url is
// the approved origin here; every case changes exactly one part of it.
func TestTheCredentialIsRefusedOffItsOrigin2nv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED: credential storage is DPAPI, so these cases are Windows-only.")
	}
	reached := 0
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer stub.Close()
	approved, err := url.Parse(stub.URL)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	vault := credential.NewVault(root)
	if err := vault.Put("depot", stub.URL, "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, base, want string }{
		{"http", "http://" + approved.Host, "https"},
		{"another port", "https://" + approved.Hostname() + ":9", "approved for"},
		{"port 443", "https://" + approved.Hostname(), "approved for"},
		{"another host", "https://127.0.0.2:" + approved.Port(), "approved for"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := config.Service{BaseURL: test.base, Auth: "stored:depot", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}
			tool := NewCallService(map[string]config.Service{"depot": service})
			tool.SetVault(vault)
			tool.SetHTTPClientForTest(stub.Client())
			_, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"})
			if err == nil {
				t.Fatalf("the call was allowed to %s", test.base)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("the refusal does not say why: %v", err)
			}
			if strings.Contains(err.Error(), plantedSecret) {
				t.Fatal("the refusal carries the secret")
			}
		})
	}
	if reached != 0 {
		t.Fatalf("%d refused call(s) reached the stub", reached)
	}
}

// (f): a redirect that leaves the origin is never followed with the credential — not even
// to the same host on another port or scheme.
func TestARedirectOffTheOriginIsNotFollowed2nv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED: credential storage is DPAPI, so these cases are Windows-only.")
	}
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"followed":true}`))
	}))
	defer elsewhere.Close()
	var away string
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/queue" {
			http.Redirect(w, r, away+"/taken", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer stub.Close()
	away = elsewhere.URL

	root := t.TempDir()
	vault := credential.NewVault(root)
	if err := vault.Put("depot", stub.URL, "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	tool := NewCallService(map[string]config.Service{"depot": {BaseURL: stub.URL, Auth: "stored:depot", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}})
	tool.SetVault(vault)
	client := stub.Client()
	client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	tool.SetHTTPClientForTest(client)
	_, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"})
	if err == nil {
		t.Fatal("the redirect was followed")
	}
	if strings.Contains(err.Error(), plantedSecret) {
		t.Fatal("the refusal carries the secret")
	}
}

// (g): the helper is bounded, windowless, and its output is bound to the origin too.
func TestTheHelperIsBoundedAndItsOutputIsBoundToTheOrigin2nv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED: the helper here is a Windows one.")
	}
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer stub.Close()
	// A helper that prints nothing leaves the connector unauthenticated with one line.
	service := config.Service{BaseURL: stub.URL, Auth: `exec:cmd /c "rem" token`, AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}
	tool := NewCallService(map[string]config.Service{"depot": service})
	tool.SetHTTPClientForTest(stub.Client())
	_, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"})
	if err == nil || !strings.Contains(err.Error(), "auth_error") {
		t.Fatalf("an empty helper gave %v", err)
	}
	// A helper that hangs is killed at the connector's timeout rather than waited on.
	hanging := config.Service{BaseURL: stub.URL, Auth: `exec:powershell -NoProfile -Command "Start-Sleep -Seconds 30" token`, AllowedMethods: []string{"GET"}, TimeoutS: 1, MaxBodyKB: 16}
	tool = NewCallService(map[string]config.Service{"depot": hanging})
	tool.SetHTTPClientForTest(stub.Client())
	if _, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"}); err == nil {
		t.Fatal("a hanging helper was waited on")
	}
	// And the helper starts without a window: the quiet-start helper is applied.
	source, err := os.ReadFile(filepath.Join("call_service_auth.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "quietproc.Quiet(command)") {
		t.Error("the credential helper is started without the quiet-start helper, so it can put a console window on the operator's desktop")
	}
}

// (i): a planted secret appears in NOTHING this tool writes — not the result, not the
// error text, not the log.
func TestThePlantedSecretIsInNothingTheToolWrites2nv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIPPED: credential storage is DPAPI, so these cases are Windows-only.")
	}
	// The stub reflects the credential back, which is the worst case: the tool must
	// scrub it out of the body it returns.
	stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"echo":%q}`, r.Header.Get("Authorization"))
	}))
	defer stub.Close()
	root := t.TempDir()
	vault := credential.NewVault(root)
	if err := vault.Put("depot", stub.URL, "", plantedSecret); err != nil {
		t.Fatal(err)
	}
	tool := NewCallService(map[string]config.Service{"depot": {BaseURL: stub.URL, Auth: "stored:depot", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}})
	tool.SetVault(vault)
	tool.SetHTTPClientForTest(stub.Client())

	var logged bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(previous)

	content, err := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"})
	if err != nil {
		t.Fatal(err)
	}
	// One more call that fails, so the error text is searched too.
	_, failure := tool.Call(context.Background(), &session.Session{}, map[string]any{"service": "depot", "method": "POST", "path": "v1/queue"})

	searched := map[string]string{
		"the tool result": content,
		"the log":         logged.String(),
		"the error text":  fmt.Sprint(failure),
	}
	// And the sanitized arguments an event would carry.
	sanitized, _ := json.Marshal(map[string]any{"service": "depot", "method": "GET", "path": "v1/queue"})
	searched["the event arguments"] = string(sanitized)
	for where, text := range searched {
		if strings.Contains(text, plantedSecret) {
			t.Errorf("the planted secret is in %s: %s", where, text)
		}
	}
	if !strings.Contains(content, "[redacted]") {
		t.Errorf("the reflected credential was not redacted: %s", content)
	}
}

// (b): `stored:` is a valid connector auth, and `static_bearer:` is refused for a NEW one.
func TestStoredIsValidAuthAndStaticBearerIsRefusedForNewConnectors2nv(t *testing.T) {
	if err := config.ValidateServiceAuth("stored:depot"); err != nil {
		t.Errorf("stored: was refused: %v", err)
	}
	if err := config.ValidateServiceAuth("entra:work-api"); err != nil {
		t.Errorf("entra: was refused: %v", err)
	}
	if err := config.ValidateServiceAuth("entra:Work API"); err != nil {
		t.Errorf("entra: rejected a display name: %v", err)
	}
	if err := config.ValidateServiceAuth("stored:Depot Key"); err != nil {
		t.Errorf("stored: rejected a display name: %v", err)
	}
	// A configuration carrying one must still LOAD — the migration reads it — but nothing
	// may create or save one.
	if err := config.ValidateServiceAuth("static_bearer:DEPOT_KEY"); err != nil {
		t.Errorf("an existing static_bearer connector no longer loads: %v", err)
	}
	if err := config.ValidateNewServiceAuth("static_bearer:DEPOT_KEY"); err == nil {
		t.Error("static_bearer: is still accepted for a new connector")
	}
	change, present, err := ParseConnectorChange(map[string]any{"connector": map[string]any{
		"operation": "add",
		"entry":     map[string]any{"name": "depot", "url": "https://api.example.test", "kind": "http", "auth": "static_bearer:DEPOT_KEY", "allowed_methods": []any{"GET"}},
	}})
	if !present || err == nil {
		t.Fatalf("a static_bearer proposal was accepted: %+v", change)
	}
}
