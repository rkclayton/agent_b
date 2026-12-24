package web

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"crypto/ed25519"

	"harness/internal/broker"
)

type providerStand struct {
	sync.Mutex
	configured map[string]bool
	authorize  string
	starts     []string // provider and the key id it was asked with
}

func newProviderStand(t *testing.T, identity broker.Identity) (*providerStand, *BrokerClient, *Server) {
	t.Helper()
	stand := &providerStand{configured: map[string]bool{"apple": true, "google": true}, authorize: "https://provider.example/authorize?state=s"}
	pc := hex.EncodeToString(identity.KeyID())
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stand.Lock()
		defer stand.Unlock()
		raw, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/account/sign-in":
			fmt.Fprint(w, `{"challenge_id":"by-email","expires_in_s":600}`)
		case "POST /v1/account/provider/start":
			var asked struct {
				Provider string          `json:"provider"`
				Identity accountIdentity `json:"identity"`
			}
			_ = json.Unmarshal(raw, &asked)
			stand.starts = append(stand.starts, asked.Provider+" "+asked.Identity.ID)
			if !stand.configured[asked.Provider] {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":"not_configured"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"challenge_id": "by-" + asked.Provider, "nonce": "n", "expires_in_s": 600, "authorize_url": stand.authorize})
		case "POST /v1/account/verify":
			var check map[string]string
			_ = json.Unmarshal(raw, &check)
			sig, _ := base64.RawURLEncoding.DecodeString(check["signature"])
			if !ed25519.Verify(identity.SigningPublic(), accountDigest("agentb/account-verify/v1", check["challenge_id"], "024680", pc), sig) {
				t.Error("the code was not signed for the sign-in it belongs to")
			}
			fmt.Fprint(w, `{"token":"synthetic-provider-session","expires_at":"2099-01-01T00:00:00Z"}`)
		case "GET /v1/account":
			fmt.Fprint(w, `{"device_state":"approved","email":"someone@example.org"}`)
		case "GET /v1/account/devices":
			fmt.Fprint(w, `{"devices":[]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(fixture.Close)
	client := &BrokerClient{identity: identity, account: accountClient{base: fixture.URL}}
	return stand, client, &Server{broker: client}
}

func providerIdentity() broker.Identity {
	return broker.Identity{SigningSeed: bytes.Repeat([]byte{31}, 32), Agreement: bytes.Repeat([]byte{32}, 32)}
}

func accountPost(server *Server, body string) (int, accountView, string) {
	recorder := httptest.NewRecorder()
	server.accountEndpoint(recorder, httptest.NewRequest(http.MethodPost, "/api/broker/account", strings.NewReader(body)))
	var view accountView
	_ = json.Unmarshal(recorder.Body.Bytes(), &view)
	return recorder.Code, view, recorder.Body.String()
}

func offeredMethods(server *Server) string {
	recorder := httptest.NewRecorder()
	server.accountMethods(recorder, httptest.NewRequest(http.MethodGet, "/api/broker/account/methods", nil))
	return strings.TrimSpace(recorder.Body.String())
}

func TestAppleGoogleAndEmailReachTheSameSignedInState3cu(t *testing.T) {
	var signedIn []accountView
	for _, way := range []string{"apple", "google", "email"} {
		t.Run(way, func(t *testing.T) {
			_, client, server := newProviderStand(t, providerIdentity())
			start := `{"action":"provider","provider":"` + way + `"}`
			if way == "email" {
				start = `{"action":"sign-in","email":"someone@example.org"}`
			}
			code, view, body := accountPost(server, start)
			if code != 200 || !view.Challenge {
				t.Fatalf("start: %d %s", code, body)
			}
			if way == "email" && view.Authorize != "" || way != "email" && (view.Provider != way || view.Authorize == "") {
				t.Fatalf("the page to open: %+v", view)
			}
			code, view, body = accountPost(server, `{"action":"verify","code":"024680"}`)
			if code != 200 || view.DeviceState != "approved" || view.Challenge || view.Authorize != "" || client.account.session.Token == "" {
				t.Fatalf("signed in: %d %s", code, body)
			}
			signedIn = append(signedIn, view)
		})
	}
	for _, view := range signedIn[1:] {
		if fmt.Sprint(view) != fmt.Sprint(signedIn[0]) {
			t.Fatalf("the ways in end differently: %+v and %+v", signedIn[0], view)
		}
	}
}

func TestOnlyProvidersTheServiceHasAreOffered3cu(t *testing.T) {
	stand, client, server := newProviderStand(t, providerIdentity())
	stand.configured["apple"] = false
	for range 3 {
		if got := offeredMethods(server); got != `{"providers":["google"]}` {
			t.Fatal(got)
		}
	}
	stand.Lock()
	asked := append([]string(nil), stand.starts...)
	stand.Unlock()
	if len(asked) != 2 {
		t.Fatalf("asked %d times, want each provider once an hour", len(asked))
	}
	for _, start := range asked {
		if strings.Contains(start, hex.EncodeToString(client.identity.KeyID())) {
			t.Fatal("looking at the page told the service which PC this is")
		}
	}
	// the operator takes Google away again: the press says so and the button goes
	stand.Lock()
	stand.configured["google"] = false
	stand.Unlock()
	if code, _, body := accountPost(server, `{"action":"provider","provider":"google"}`); code != 400 || !strings.Contains(body, "not available yet") {
		t.Fatal(code, body)
	}
	if got := offeredMethods(server); got != `{"providers":[]}` {
		t.Fatal(got)
	}
	client.providers.asked = time.Now().Add(-providerRecheck)
	stand.Lock()
	stand.configured["apple"] = true
	stand.Unlock()
	if got := offeredMethods(server); got != `{"providers":["apple"]}` {
		t.Fatal(got)
	}
}

func TestAProviderPageMustBeAWebPage3cu(t *testing.T) {
	stand, client, server := newProviderStand(t, providerIdentity())
	for _, address := range []string{"javascript:alert(1)", "file:///c:/x", "http://provider.example/", "https://"} {
		stand.Lock()
		stand.authorize = address
		stand.Unlock()
		if code, view, body := accountPost(server, `{"action":"provider","provider":"apple"}`); code != 400 || view.Authorize != "" || client.account.challenge != "" {
			t.Fatalf("%s: %d %s", address, code, body)
		}
	}
}
