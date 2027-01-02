package web

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/loopback"
)

// signInStand is the account service for the nothing-to-type sign-in: it keeps
// the return fields each start carried, one of them or neither at once is a
// fault of the client, and verify answers as the contract says.
type signInStand struct {
	sync.Mutex
	authorize string
	returned  []string // "return_address verifier_hash" per start
	hashes    []string // verifier_hash per start, for the verify check
	seconds   int
}

func newSignInStand(t *testing.T, identity broker.Identity) (*signInStand, *BrokerClient, *Server) {
	t.Helper()
	stand := &signInStand{authorize: "https://provider.example/authorize?state=s", seconds: 600}
	pc := hex.EncodeToString(identity.KeyID())
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stand.Lock()
		defer stand.Unlock()
		raw, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/account/provider/start":
			var asked struct {
				Provider      string          `json:"provider"`
				Identity      accountIdentity `json:"identity"`
				ReturnAddress string          `json:"return_address"`
				VerifierHash  string          `json:"verifier_hash"`
			}
			_ = json.Unmarshal(raw, &asked)
			if (asked.ReturnAddress == "") != (asked.VerifierHash == "") {
				t.Error("the contract names return_address and verifier_hash together, never apart")
			}
			stand.returned = append(stand.returned, asked.ReturnAddress+" "+asked.VerifierHash)
			stand.hashes = append(stand.hashes, asked.VerifierHash)
			_ = json.NewEncoder(w).Encode(map[string]any{"challenge_id": "by-google", "nonce": "n", "expires_in_s": stand.seconds, "authorize_url": stand.authorize})
		case "POST /v1/account/verify":
			var check map[string]string
			_ = json.Unmarshal(raw, &check)
			sig, _ := base64.RawURLEncoding.DecodeString(check["signature"])
			if !ed25519.Verify(identity.SigningPublic(), accountDigest("agentb/account-verify/v1", check["challenge_id"], "024680", pc), sig) {
				t.Error("the code was not signed for the sign-in it belongs to")
			}
			last := ""
			if len(stand.hashes) > 0 {
				last = stand.hashes[len(stand.hashes)-1]
			}
			if last != "" {
				if verifierHashOf(check["verifier"]) != last {
					w.WriteHeader(401)
					fmt.Fprint(w, `{"error":"invalid_code"}`)
					return
				}
			} else if check["verifier"] != "" {
				t.Error("a plain start got a verifier back")
			}
			fmt.Fprint(w, `{"token":"synthetic-signin-session","expires_at":"2099-01-01T00:00:00Z"}`)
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

const loopbackOrigin = "127.0.0.1:54321"

func accountPostFrom(server *Server, body, remote string) (int, accountView, string) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/broker/account", strings.NewReader(body))
	request.RemoteAddr = remote
	server.accountEndpoint(recorder, request)
	var view accountView
	_ = json.Unmarshal(recorder.Body.Bytes(), &view)
	return recorder.Code, view, recorder.Body.String()
}

func accountGetFrom(server *Server, remote string) accountView {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/broker/account", nil)
	request.RemoteAddr = remote
	server.accountEndpoint(recorder, request)
	var view accountView
	_ = json.Unmarshal(recorder.Body.Bytes(), &view)
	return view
}

func lastStart(t *testing.T, stand *signInStand) string {
	t.Helper()
	stand.Lock()
	defer stand.Unlock()
	if len(stand.returned) == 0 {
		t.Fatal("the service was never asked to start a sign-in")
	}
	return stand.returned[len(stand.returned)-1]
}

func lastReturn(t *testing.T, stand *signInStand) string {
	t.Helper()
	return strings.SplitN(lastStart(t, stand), " ", 2)[0]
}

func portGone(t *testing.T, base string) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second)
		if err != nil {
			return true
		}
		_ = conn.Close()
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

const providerStartBody = `{"action":"provider","provider":"google"}`

// CHECK 1: the whole path with nothing typed, on a stand-in server.
func TestSignInWithNothingTyped(t *testing.T) {
	stand, client, server := newSignInStand(t, providerIdentity())
	code, view, body := accountPostFrom(server, providerStartBody, loopbackOrigin)
	if code != 200 || !view.Challenge || !view.Waiting || view.Provider != "google" || view.CodeNote != "" {
		t.Fatalf("start: %d %s", code, body)
	}
	returned := lastStart(t, stand)
	fields := strings.SplitN(returned, " ", 2)
	if len(fields) != 2 || fields[0] == "" || fields[1] == "" {
		t.Fatalf("the start did not carry the return fields together: %q", returned)
	}
	if !strings.HasPrefix(fields[0], "http://127.0.0.1:") || !strings.HasSuffix(fields[0], signInReturnPath) {
		t.Fatalf("return address %q", fields[0])
	}
	resp, err := http.Get(fields[0] + "?challenge_id=by-google&code=024680")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(page) != "Signed in to agent_b. You can close this tab." {
		t.Fatalf("the tab said: %d %s", resp.StatusCode, page)
	}
	// what the Account section redraws to, on the poll the waiting state runs
	signed := accountGetFrom(server, loopbackOrigin)
	if signed.DeviceState != "approved" || signed.Challenge || signed.Waiting || client.account.session.Token == "" {
		t.Fatalf("signed in: %+v", signed)
	}
	if !portGone(t, fields[0]) {
		t.Fatal("the listener is still open after success")
	}
}

// CHECK 2: the listener is gone after success, error, Back, a second start, quit and expiry.
func TestSignInListenerEndsOnEveryWay(t *testing.T) {
	stand, client, server := newSignInStand(t, providerIdentity())
	if _, view, _ := accountPostFrom(server, providerStartBody, loopbackOrigin); !view.Waiting {
		t.Fatalf("start: %+v", view)
	}
	base := lastReturn(t, stand)
	resp, err := http.Get(base + "?challenge_id=by-google&code=024680")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !portGone(t, base) {
		t.Fatal("success left the listener open")
	}

	// an error answer: one plain line on the Account section, the button back in place
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	base = lastReturn(t, stand)
	resp, err = http.Get(base + "?challenge_id=by-google&error=rate_limited")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	view := accountGetFrom(server, loopbackOrigin)
	if view.SigninError == "" || view.Challenge || view.Waiting {
		t.Fatalf("the error answer left %+v", view)
	}
	if !portGone(t, base) {
		t.Fatal("error left the listener open")
	}

	// Back
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	base = lastReturn(t, stand)
	accountPostFrom(server, `{"action":"cancel-code"}`, loopbackOrigin)
	if !portGone(t, base) {
		t.Fatal("Back left the listener open")
	}

	// a second start ends the first
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	first := lastReturn(t, stand)
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	second := lastReturn(t, stand)
	if first == second || first == "" {
		t.Fatalf("the second start reused the address %q", first)
	}
	if !portGone(t, first) {
		t.Fatal("the new sign-in left the old listener open")
	}

	// quit: the cleanup Server.Close walks
	client.account.Lock()
	client.endSignInLocked()
	client.account.Unlock()
	if !portGone(t, second) {
		t.Fatal("quit left the listener open")
	}

	// expiry
	stand.Lock()
	stand.seconds = 1
	stand.Unlock()
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	base = lastReturn(t, stand)
	time.Sleep(1600 * time.Millisecond)
	if !portGone(t, base) {
		t.Fatal("expiry left the listener open")
	}
	view = accountGetFrom(server, loopbackOrigin)
	if view.Challenge || view.Waiting {
		t.Fatalf("the expired challenge still shows: %+v", view)
	}
}

// CHECK 3: a wrong challenge, a wrong path and a second answer change nothing.
func TestSignInRefusedAnswersChangeNothing(t *testing.T) {
	stand, client, server := newSignInStand(t, providerIdentity())
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	base := lastReturn(t, stand)
	for _, address := range []string{strings.TrimSuffix(base, signInReturnPath) + "/wrong?challenge_id=by-google&code=024680", base + "?challenge_id=other&code=024680"} {
		resp, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("%s: status %d", address, resp.StatusCode)
		}
	}
	view := accountGetFrom(server, loopbackOrigin)
	if !view.Challenge || !view.Waiting || client.account.session.Token != "" {
		t.Fatalf("a refused answer changed something: %+v", view)
	}
	resp, err := http.Get(base + "?challenge_id=by-google&code=024680")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if accountGetFrom(server, loopbackOrigin).DeviceState != "approved" {
		t.Fatal("the matching answer after the refusals did not sign in")
	}
	second, err := http.Get(base + "?challenge_id=by-google&code=111111")
	if err == nil {
		second.Body.Close()
		if second.StatusCode != 404 {
			t.Fatalf("a second answer got %d", second.StatusCode)
		}
	}
	view = accountGetFrom(server, loopbackOrigin)
	if view.DeviceState != "approved" || client.account.session.Token == "" {
		t.Fatalf("the second answer undid the sign-in: %+v", view)
	}
}

// CHECK 4: mailed code, another machine's window and no free port each show the
// six-digit box with their reason.
func TestSignInBoxStaysForTheThreeCasesWithTheirReason(t *testing.T) {
	// a code was mailed because the address already has an account
	stand, client, server := newSignInStand(t, providerIdentity())
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	base := lastReturn(t, stand)
	resp, err := http.Get(base + "?challenge_id=by-google&mailed=1")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(page) != "Check your email for the sign-in code and enter it in agent_b." {
		t.Fatalf("the tab said: %s", page)
	}
	view := accountGetFrom(server, loopbackOrigin)
	if !view.Challenge || view.Waiting || view.CodeNote != "A code was emailed because this address already has an account." {
		t.Fatalf("mailed: %+v", view)
	}
	accountPostFrom(server, `{"action":"verify","code":"024680"}`, loopbackOrigin)
	if signed := accountGetFrom(server, loopbackOrigin); signed.DeviceState != "approved" || client.account.session.Token == "" {
		t.Fatalf("the mailed code did not sign in: %+v", signed)
	}

	// another machine's window: the start goes plain and the box says why
	stand.Lock()
	starts := len(stand.returned)
	stand.Unlock()
	accountPostFrom(server, providerStartBody, "198.51.100.7:5555")
	view = accountGetFrom(server, loopbackOrigin)
	if !view.Challenge || view.Waiting || view.CodeNote != "agent_b is being viewed from another machine." {
		t.Fatalf("another machine: %+v", view)
	}
	stand.Lock()
	last := stand.returned[starts]
	stand.Unlock()
	if last != " " {
		t.Fatalf("another machine's start carried return fields: %q", last)
	}

	// the listener could not start: the box stays and says what failed
	stand.Lock()
	starts = len(stand.returned)
	stand.Unlock()
	signInListener = func(string, func(url.Values) bool, func(url.Values) string) (*loopback.Listener, error) {
		return nil, errors.New("no free port")
	}
	t.Cleanup(func() { signInListener = loopback.Listen })
	accountPostFrom(server, providerStartBody, loopbackOrigin)
	view = accountGetFrom(server, loopbackOrigin)
	if !view.Challenge || view.Waiting || view.CodeNote != "The sign-in listener could not start on this PC." {
		t.Fatalf("no free port: %+v", view)
	}
	stand.Lock()
	last = stand.returned[starts]
	stand.Unlock()
	if last != " " {
		t.Fatalf("the failed-listener start carried return fields: %q", last)
	}
}