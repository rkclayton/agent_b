package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/broker"
	"harness/internal/credential"
	"harness/internal/failure"
	"harness/internal/hostplatform"
	"harness/internal/loopback"
)

const accountPath = "/v1/account"

var accountHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type accountIdentity struct {
	ID        string `json:"key_id"`
	Signing   string `json:"ed25519_public"`
	Agreement string `json:"x25519_public"`
}
type accountDevice struct {
	Identity accountIdentity `json:"identity"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind"`
	Approved string          `json:"approved_at"`
	LastSeen string          `json:"last_seen"`
}
type accountRelay struct {
	MonthBytes uint64 `json:"month_bytes"`
	DayBytes   uint64 `json:"day_bytes"`
	DayLimit   uint64 `json:"day_limit"`
	ResetAt    string `json:"reset_at"`
}
type accountView struct {
	SignedOut   string       `json:"signed_out,omitempty"`
	DeviceState string       `json:"device_state,omitempty"`
	Email       string       `json:"email,omitempty"`
	Relay       accountRelay `json:"relay"`
	// the account service's answer is the only source of the plan (item 3cj)
	Entitlement accountPlan     `json:"entitlement,omitzero"`
	Devices     []accountDevice `json:"devices,omitempty"`
	Challenge   bool            `json:"challenge,omitempty"`
	// the provider page of a sign-in waiting for its code, for the default browser (item 3cu)
	Provider  string   `json:"provider,omitempty"`
	Authorize string   `json:"authorize_url,omitempty"`
	// the nothing-to-type sign-in: waiting for its browser answer, the fixed
	// reason the six-digit box is there when it stays, and one plain line when
	// an answer said the sign-in failed
	Waiting     bool   `json:"waiting,omitempty"`
	CodeNote    string `json:"code_note,omitempty"`
	SigninError string `json:"signin_error,omitempty"`
	SignIn      []string `json:"sign_in,omitempty"`
	PC        string   `json:"pc"`
	Paired    bool     `json:"paired"`
}
type accountPlan struct {
	Plan  string    `json:"plan"`
	Until time.Time `json:"until,omitzero"`
}
type accountSession struct {
	SignedOut string `json:"signed_out,omitempty"`
	Token     string `json:"token"`
	Expires   string `json:"expires_at"`
	Sequence  uint64 `json:"sequence"`
	Origin    string `json:"origin"`
	Replaced  string `json:"replaced,omitempty"` // a phone a newer pairing took (item 3cy)
}
type accountClient struct {
	sync.Mutex
	base        string
	store       *credential.Store
	desktop     desktopTrust
	links       desktopLinks
	session     accountSession
	challenge   string
	provider    string
	authorize   string
	expires     time.Time
	attempted   string
	stopPolling context.CancelFunc
	pollDone    chan struct{}
	plan        atomic.Pointer[accountPlan] // last answered; nil until then, and when signed out
	// the nothing-to-type sign-in (JOB 7): one listener for one challenge, the
	// verifier the contract keeps for it in memory only, the fixed reason the
	// six-digit box stays, and one plain line when an answer said it failed
	listener    *loopback.Listener
	verifier    string
	codeNote    string
	signinError string
}

// paidPlan never waits for the network: it is the plan the account service last answered.
func (c *BrokerClient) paidPlan() bool {
	plan := c.account.plan.Load()
	return plan != nil && plan.Plan == "paid" && (plan.Until.IsZero() || time.Now().Before(plan.Until))
}

// learnPlan asks once when nothing has been answered since start, and says whether this PC
// is signed in.
func (c *BrokerClient) learnPlan(ctx context.Context) bool {
	a := &c.account
	if a.plan.Load() != nil {
		return true
	}
	a.Lock()
	defer a.Unlock()
	if a.session.Token != "" && a.plan.Load() == nil {
		_, _ = c.accountState(ctx)
	}
	return a.session.Token != ""
}

func (c *BrokerClient) signedIn() bool {
	c.account.Lock()
	defer c.account.Unlock()
	return c.account.session.Token != ""
}

func (c *BrokerClient) startAccountPollingLocked() {
	a := &c.account
	if a.stopPolling != nil || a.session.Token == "" {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.stopPolling, a.pollDone = stop, done
	changed := make(chan struct{}, 1)
	a.links.lifetime, a.links.changed = ctx, changed
	go func() {
		defer close(done)
		clock := time.NewTicker(15 * time.Second)
		defer clock.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-clock.C:
			case <-changed:
			}
			a.Lock()
			if ctx.Err() == nil && a.session.Token != "" {
				if view, err := c.accountState(ctx); err == nil {
					c.reconcileAccountPairing(ctx, &view, true)
					c.reconcileDesktopTrustLocked(ctx)
					c.enrollDesktopLocked(ctx, view.DeviceState == "pending")
					c.refreshDesktopLinksLocked(ctx)
				}
			}
			a.Unlock()
		}
	}()
}

func (a *accountClient) stopPollingLocked() <-chan struct{} {
	a.endDesktopLinksLocked()
	if a.stopPolling != nil {
		a.stopPolling()
	}
	done := a.pollDone
	a.stopPolling, a.pollDone = nil, nil
	return done
}

func accountInstallIdentity() (kind, name string) {
	kind, _ = hostplatform.Identity()
	switch kind {
	case "linux":
		return kind, "agent_b Linux"
	case "darwin":
		return "macos", "agent_b Mac"
	default:
		return kind, "agent_b PC"
	}
}

func accountBase(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	switch u.Scheme {
	case "wss", "https":
		return "https://" + u.Host
	case "ws", "http":
		ip := net.ParseIP(u.Hostname())
		if ip != nil && ip.IsLoopback() {
			return "http://" + u.Host
		}
	}
	return ""
}

func accountDigest(parts ...string) []byte {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return digest[:]
}

func (c *BrokerClient) accountSignature(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(c.identity.SigningSeed), accountDigest(parts...)))
}

func (a *accountClient) save() error {
	if a.store == nil {
		return nil
	}
	if a.session.Token == "" && a.session.SignedOut == "" {
		return a.store.Clear()
	}
	raw, err := json.Marshal(a.session)
	if err != nil {
		return err
	}
	return a.store.Write(raw)
}

// Only local sentences and fixed cause words can reach Settings and the log.
var signOutReasons = map[string]string{
	"token_shape":       "The saved sign-in was invalid.",
	"session_unknown":   "The account service no longer recognizes this sign-in.",
	"session_expired":   "Your session expired.",
	"account_gone":      "The account no longer exists.",
	"account_disabled":  "The account was disabled.",
	"device_removed":    "This PC was removed from the account.",
	"signature":         "The account service could not verify this PC.",
	"replayed_sequence": "The account service already received this request.",
	"invalid_session":   "The account service rejected this session.",
}

func signedOutView(session accountSession) accountView {
	var view accountView
	if reason := signOutReasons[session.SignedOut]; reason != "" && session.Token == "" {
		view.SignedOut = "Signed out. " + reason + " Sign in again."
	}
	return view
}

type accountProblem struct {
	Code string `json:"error"`
}

func (e accountProblem) Error() string { return e.Code }

func (c *BrokerClient) accountRequest(ctx context.Context, method, path string, body any, result any, signed bool) error {
	started := time.Now()
	a := &c.account
	if a.base == "" {
		return accountRequestFailure("configure", "invalid", failure.Lookup("invalid"), nil)
	}
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, a.base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if signed {
		a.session.Sequence++
		if err := a.save(); err != nil {
			return accountRequestFailure("save session", failure.Code(err), failure.Lookup(failure.Code(err)), err)
		}
		sequence := strconv.FormatUint(a.session.Sequence, 10)
		sum := sha256.Sum256(raw)
		request.Header.Set("Authorization", "Bearer "+a.session.Token)
		request.Header.Set("X-Agentb-Sequence", sequence)
		request.Header.Set("X-Agentb-Signature", c.accountSignature("agentb/account-request/v1", a.session.Token, sequence, method, request.URL.EscapedPath(), hex.EncodeToString(sum[:])))
	}
	response, err := accountHTTP.Do(request)
	if err != nil {
		code := failure.Code(err)
		log.Printf("account broker request: step=transport class=%s type=%T duration_ms=%d", code, err, time.Since(started).Milliseconds())
		return accountRequestFailure("connect", code, failure.Lookup(code), err)
	}
	defer response.Body.Close()
	limit := int64(64 << 10)
	if strings.HasPrefix(path, desktopRosterPath+"/entries/") {
		limit = 100 << 10
	}
	reader := json.NewDecoder(io.LimitReader(response.Body, limit))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		log.Printf("account broker request: step=response class=http status=%d duration_ms=%d", response.StatusCode, time.Since(started).Milliseconds())
		var reply struct {
			Error string `json:"error"`
			Cause string `json:"cause"`
		}
		if reader.Decode(&reply) == nil {
			problem := accountProblem{reply.Error}
			switch problem.Code {
			case "invalid_session":
				if signed && response.StatusCode == http.StatusUnauthorized {
					cause := reply.Cause
					if signOutReasons[cause] == "" {
						cause = "invalid_session"
					}
					log.Printf("account broker request: step=sign_out reason=%s", cause)
					a.plan.Store(nil)
					a.session = accountSession{Origin: a.base, SignedOut: cause}
					a.stopPollingLocked()
					if saveErr := a.save(); saveErr != nil {
						log.Printf("operation=account step=clear_session reason=%s type=%T", failure.Code(saveErr), saveErr)
					}
				}
				return problem
			case "invalid_payload", "invalid_code", "device_pending", "device_missing", "pending_device_missing", "device_already_linked", "device_capacity", "offer_conflict", "rate_limited", "email_unavailable", "not_configured", "identity_conflict":
				return problem
			case "invalid_entry", "roster_moved", "join_missing", "join_taken", "name_taken", "networks_full", "roster_full", "pro_required", "not_in_roster", "tombstoned", "install_missing", "join_ended", "approver_gone":
				return problem
			}
		}
		return accountRequestFailure(fmt.Sprintf("HTTP %d", response.StatusCode), "http", failure.HTTP(response.StatusCode), nil)
	}
	if result != nil {
		if err := reader.Decode(result); err != nil {
			return accountRequestFailure("read response", "parse", failure.Lookup("parse"), err)
		}
	}
	return nil
}

func accountError(err error) string {
	var refused accountProblem
	if !errors.As(err, &refused) {
		return err.Error()
	}
	switch refused.Code {
	case "not_configured":
		return "This way to sign in is not available yet. Use the email code."
	case "identity_conflict":
		return "That sign-in belongs to another account."
	case "email_unavailable":
		return "Sign-in email is temporarily unavailable."
	case "invalid_code":
		return "Check the code or request a new one."
	case "invalid_session":
		return "Your session ended. Sign in again."
	case "rate_limited":
		return "Wait a minute, then try again."
	case "invalid_payload":
		return "Check the email address and code."
	case "device_pending":
		return "Approve this PC on a device already on the account."
	case "device_already_linked":
		return "This PC is already linked to another account."
	case "device_missing", "pending_device_missing", "install_missing", "not_in_roster":
		return "The device is no longer on the account. Refresh the device list and sign in again."
	case "device_capacity", "roster_full":
		return "The account has no room for another device. Review the devices on your plan."
	case "offer_conflict", "roster_moved":
		return "The device list changed. Refresh it and try again."
	case "join_taken", "join_missing":
		return "The joining code is no longer available. Request a new one."
	case "join_ended":
		return "That machine check was ended on the other machine."
	case "approver_gone":
		return "The machine that was to admit this one is gone. Start a new machine check."
	case "name_taken":
		return "That device name is taken. Choose another name."
	case "pro_required":
		return "This account action requires Pro. Check your plan."
	case "tombstoned":
		return "This device was removed. Pair it again."
	case "invalid_entry":
		return "The account rejected the device record. Refresh the device list and try again."
	default:
		return "The account change could not be applied. Refresh and try again."
	}
}

func (s *Server) accountEndpoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, ok := s.brokerHost().(*BrokerClient)
	if !ok {
		writeError(w, 503, "Account service unavailable.", "account")
		return
	}
	a := &c.account
	a.Lock()
	defer a.Unlock()
	ctx := r.Context()
	if r.Method == http.MethodGet {
		// A read never pairs or unpairs: the background sync does, within 15 s.
		view, err := c.accountState(ctx)
		if err != nil {
			writeError(w, 502, s.accountFailure(err), "account")
			return
		}
		writeJSON(w, 200, view)
		return
	}
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var input struct {
		Action   string `json:"action"`
		Email    string `json:"email"`
		Provider string `json:"provider"`
		Code     string `json:"code"`
		Device   string `json:"device"`
		Approve  bool   `json:"approve"`
	}
	if !decode(w, r, &input) {
		return
	}
	send := func(method, path string, body any) error { return c.accountRequest(ctx, method, path, body, nil, true) }
	var err error
	switch input.Action {
	case "cancel-code":
		c.endSignInLocked()
		a.challenge, a.provider, a.authorize, a.signinError = "", "", "", ""
	case "provider":
		if !slices.Contains(accountProviders, input.Provider) {
			err = errors.New("Unknown account action.")
			break
		}
		c.endSignInLocked() // a new sign-in ends any listener still open
		a.signinError = ""
		var listener *loopback.Listener
		var verifier, returnAddress, verifierHash string
		if accountFromAnotherMachine(r) {
			a.codeNote = "agent_b is being viewed from another machine."
		} else {
			var listenErr error
			listener, verifier, listenErr = c.beginSignInLocked()
			if listenErr != nil || listener == nil {
				// the six-digit box stays for this case and says what failed
				listener, verifier = nil, ""
				a.codeNote = "The sign-in listener could not start on this PC."
			} else {
				returnAddress, verifierHash = listener.Base()+signInReturnPath, verifierHashOf(verifier)
			}
		}
		var started providerStart
		if err == nil {
			started, err = c.startProviderWithReturn(ctx, input.Provider, c.identity, returnAddress, verifierHash)
		}
		var refused accountProblem
		if errors.As(err, &refused) && refused.Code == "not_configured" {
			c.withdrawProvider(input.Provider)
			c.endSignInLocked()
			a.codeNote = ""
		}
		if err == nil {
			a.challenge, a.provider, a.authorize = started.Challenge, input.Provider, started.Authorize
			a.expires = time.Now().Add(time.Duration(min(started.Seconds, 600)) * time.Second)
			if listener != nil {
				a.listener, a.verifier = listener, verifier
				c.waitSignInLocked(listener, a.expires)
			}
		} else if listener != nil {
			listener.Close()
		}
	case "sign-in":
		c.endSignInLocked() // a new sign-in ends any listener still open
		a.signinError = ""
		var challenge struct {
			ID      string `json:"challenge_id"`
			Seconds int    `json:"expires_in_s"`
		}
		kind, name := accountInstallIdentity()
		err = c.accountRequest(ctx, http.MethodPost, accountPath+"/sign-in", map[string]any{"email": strings.TrimSpace(input.Email), "name": name, "kind": kind, "identity": publicAccountIdentity(c.identity)}, &challenge, false)
		if err == nil {
			a.challenge, a.provider, a.authorize = challenge.ID, "", ""
			a.expires = time.Now().Add(time.Duration(min(challenge.Seconds, 600)) * time.Second)
		}
	case "verify":
		err = c.verifyCodeLocked(ctx, a.challenge, strings.TrimSpace(input.Code))
	case "sign-out", "delete", "remove", "decision", "pair":
		if a.session.Token == "" {
			err = accountProblem{"invalid_session"}
			break
		}
		err = c.accountChange(ctx, input.Action, input.Device, input.Approve, send)
	default:
		err = errors.New("Unknown account action.")
	}
	if err != nil {
		writeError(w, 400, s.accountFailure(err), "account")
		return
	}
	view, err := c.accountState(ctx)
	if err != nil {
		writeError(w, 502, s.accountFailure(err), "account")
		return
	}
	c.reconcileAccountPairing(ctx, &view, true)
	writeJSON(w, 200, view)
}

// signInReturnPath is the one path the contract names for a browser answer on
// this PC; anything else that arrives gets a plain 404 and changes nothing.
const signInReturnPath = "/agentb-signin"

// accountFromAnotherMachine says whether the request that starts a sign-in came
// from a browser on another machine: the nothing-to-type listener is on this
// PC's 127.0.0.1 only, so anywhere else keeps the typed code with its reason.
func accountFromAnotherMachine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return true // a call without an address is not this PC's browser
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

// signInListener is the shared one-shot listener (JOB 7). A check replaces it to
// say what happens when this PC cannot open one; nothing else does.
var signInListener = loopback.Listen

// beginSignInLocked opens the one-shot listener for a nothing-to-type sign-in
// and makes the verifier the contract keeps for it. When either fails, the
// caller says what failed and the six-digit box stays, as today.
func (c *BrokerClient) beginSignInLocked() (*loopback.Listener, string, error) {
	verifier, err := signInVerifier()
	if err != nil {
		return nil, "", err
	}
	a := &c.account
	listener, err := signInListener(signInReturnPath, func(values url.Values) bool {
		a.Lock()
		defer a.Unlock()
		return a.challenge != "" && values.Get("challenge_id") == a.challenge
	}, c.accountSigninPage)
	if err != nil {
		return nil, "", err
	}
	return listener, verifier, nil
}

// endSignInLocked ends the nothing-to-type sign-in's listener and forgets what
// it kept: Back, a new sign-in starting and the app quitting end it. The caller
// holds the account lock.
func (c *BrokerClient) endSignInLocked() {
	a := &c.account
	if a.listener != nil {
		a.listener.Close()
		a.listener = nil
	}
	a.verifier, a.codeNote = "", ""
}

// waitSignInLocked ends the listener when the challenge expires with no answer.
// Success, an error and one answer already ending it come from the listener
// itself; the app quitting ends whatever is left in Server.Close.
func (c *BrokerClient) waitSignInLocked(listener *loopback.Listener, until time.Time) {
	ctx, cancel := context.WithDeadline(context.Background(), until)
	go func() {
		defer cancel()
		_, _ = listener.Answer(ctx)
	}()
}

// verifyCodeLocked is the sign-in with a code, whether it was typed or arrived
// at the listener: the signature recipe never changes, and the verifier goes
// with it only when this challenge was started with a return address.
func (c *BrokerClient) verifyCodeLocked(ctx context.Context, challenge, code string) error {
	a := &c.account
	if time.Now().After(a.expires) || len(code) != 6 || strings.ContainsFunc(code, func(ch rune) bool { return ch < '0' || ch > '9' }) {
		return accountProblem{"invalid_code"}
	}
	pc := hex.EncodeToString(c.identity.KeyID())
	body := map[string]string{"challenge_id": challenge, "code": code, "signature": c.accountSignature("agentb/account-verify/v1", challenge, code, pc)}
	if a.verifier != "" {
		body["verifier"] = a.verifier
	}
	var loggedIn accountSession
	if err := c.accountRequest(ctx, http.MethodPost, accountPath+"/verify", body, &loggedIn, false); err != nil {
		return err
	}
	if loggedIn.Token == "" {
		return errors.New("Account service sent an invalid answer.")
	}
	loggedIn.SignedOut = ""
	a.session = loggedIn
	a.session.Origin = a.base
	a.challenge, a.provider, a.authorize = "", "", ""
	a.verifier, a.codeNote = "", ""
	a.attempted = ""
	if a.save() != nil {
		a.session = accountSession{}
		return errors.New("Account session could not be saved.")
	}
	c.mu.Lock()
	attached := c.server != nil
	c.mu.Unlock()
	if attached {
		c.startAccountPollingLocked()
	}
	return nil
}

// accountSigninPage runs once, on the listener's own goroutine, for the one
// matching answer: it does what the answer says and returns the line the
// browser tab shows. The verifier and the code are never logged and never put
// in the page.
func (c *BrokerClient) accountSigninPage(values url.Values) string {
	a := &c.account
	challenge := values.Get("challenge_id")
	failed := func() bool { return a.challenge != "" && challenge != "" && a.challenge == challenge }
	switch {
	case values.Get("mailed") == "1":
		a.Lock()
		if failed() {
			a.codeNote = "A code was emailed because this address already has an account."
			a.listener = nil // the answer has landed; nothing waits on the browser now
		}
		a.Unlock()
		return "Check your email for the sign-in code and enter it in agent_b."
	case values.Get("error") != "":
		line := accountError(accountProblem{values.Get("error")})
		a.Lock()
		if failed() {
			a.signinError = line
			a.challenge, a.provider, a.authorize = "", "", ""
			a.verifier, a.codeNote = "", ""
			a.listener = nil
		}
		a.Unlock()
		return line
	default:
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		a.Lock()
		err := c.verifyCodeLocked(ctx, challenge, strings.TrimSpace(values.Get("code")))
		line := "The sign-in did not complete. Return to agent_b."
		if err == nil {
			line = "Signed in to agent_b. You can close this tab."
		} else if failed() {
			a.signinError = accountError(err)
			a.challenge, a.provider, a.authorize = "", "", ""
			a.verifier, a.codeNote = "", ""
		}
		a.listener = nil
		a.Unlock()
		return line
	}
}

func (c *BrokerClient) accountChange(ctx context.Context, action, device string, approve bool, send func(string, string, any) error) error {
	a := &c.account
	if action == "sign-out" || action == "delete" {
		path := accountPath
		if action == "sign-out" {
			path += "/session"
		} else {
			c.revokeAccountPairing("")
			c.cancelAccountJoin("")
		}
		if err := send(http.MethodDelete, path, nil); err != nil {
			return err
		}
		a.session = accountSession{}
		a.stopPollingLocked()
		c.cancelAccountJoin("")
		a.attempted = ""
		if action == "delete" {
			if store := a.desktop.rosterStore; store != nil {
				if err := store.Clear(); err != nil {
					_ = a.save()
					return errors.New("Account deleted. This install could not erase its local machine list.")
				}
				a.desktop = desktopTrust{controlStore: a.desktop.controlStore, rosterStore: store}
			}
		}
		return a.save()
	}
	key, err := hex.DecodeString(device)
	if err != nil || len(key) != 16 || strings.ToLower(device) != device {
		return accountProblem{"device_missing"}
	}
	path := accountPath + "/devices/" + device
	switch action {
	case "remove":
		if handled, err := c.removeListedDesktopLocked(ctx, device); handled || err != nil {
			return err
		}
		c.revokeAccountPairing(device)
		c.cancelAccountJoin(device)
		if err := send(http.MethodDelete, path, nil); err != nil {
			return err
		}
	case "decision":
		return send(http.MethodPost, path+"/decision", map[string]bool{"approve": approve})
	case "pair":
		view, err := c.accountState(ctx)
		if err != nil {
			return err
		}
		c.reconcileAccountPairing(ctx, &view, false)
		for _, peer := range view.Devices {
			if peer.Identity.ID == device && peer.Approved != "" && mobileAccountDevice(peer) {
				if a.session.Replaced == device { // his own Pair button
					a.session.Replaced = ""
					_ = a.save()
				}
				return c.offerAccountPairing(ctx, peer)
			}
		}
		return accountProblem{"device_missing"}
	}
	return nil
}

func mobileAccountDevice(device accountDevice) bool {
	return device.Kind == "ios" || device.Kind == "android"
}

func (c *BrokerClient) accountState(ctx context.Context) (accountView, error) {
	a := &c.account
	view := signedOutView(a.session)
	view.PC, view.Challenge = hex.EncodeToString(c.identity.KeyID()), a.challenge != "" && time.Now().Before(a.expires)
	if view.Challenge {
		view.Provider, view.Authorize = a.provider, a.authorize
		view.Waiting, view.CodeNote = a.listener != nil, a.codeNote
	}
	view.SigninError = a.signinError
	c.mu.Lock()
	view.Paired = c.pairing != nil || c.cancel != nil
	c.mu.Unlock()
	if a.session.Token == "" {
		a.plan.Store(nil)
		return view, nil
	}
	if err := c.accountRequest(ctx, http.MethodGet, accountPath, nil, &view, true); err != nil {
		if a.session.Token == "" {
			a.plan.Store(nil)
			return signedOutView(a.session), nil
		}
		return view, err
	}
	view.SignedOut = ""
	if view.DeviceState != "approved" {
		a.plan.Store(nil)
		return view, nil
	}
	a.plan.Store(&view.Entitlement)
	var roster struct {
		Devices []accountDevice `json:"devices"`
	}
	if err := c.accountRequest(ctx, http.MethodGet, accountPath+"/devices", nil, &roster, true); err != nil {
		if a.session.Token == "" {
			return signedOutView(a.session), nil
		}
		return view, err
	}
	view.Devices = roster.Devices
	return view, nil
}

// Account approval follows verified pairing and binds the exact two keys.
func (c *BrokerClient) approveScannedPhone(ctx context.Context, p broker.Pairing) error {
	c.account.Lock()
	defer c.account.Unlock()
	view, err := c.accountState(ctx)
	if err != nil || view.DeviceState != "approved" {
		return err
	}
	for _, d := range view.Devices {
		if !mobileAccountDevice(d) || d.Identity.ID != hex.EncodeToString(p.DeviceKeyID) {
			continue
		}
		if d.Identity.Signing != base64.RawURLEncoding.EncodeToString(p.DeviceSigning) || d.Identity.Agreement != base64.RawURLEncoding.EncodeToString(p.DeviceAgreement) {
			return errors.New("account phone keys differ")
		}
		c.mu.Lock()
		if c.pairing != nil && bytes.Equal(c.pairing.PairingID, p.PairingID) && d.Name != "" {
			c.device = d.Name
		}
		c.mu.Unlock()
		if d.Approved != "" {
			return nil
		}
		return c.accountRequest(ctx, http.MethodPost, accountPath+"/devices/"+d.Identity.ID+"/decision", map[string]bool{"approve": true}, nil, true)
	}
	return nil
}

// reconcileAccountPairing ends a pairing whose phone left the account and, with
// autoLink, offers one to an approved phone.
func (c *BrokerClient) reconcileAccountPairing(ctx context.Context, view *accountView, autoLink bool) {
	a := &c.account
	if view.DeviceState != "approved" {
		return
	}
	c.mu.Lock()
	paired := c.pairing
	c.mu.Unlock()
	if paired != nil && paired.AccountLinked {
		id := hex.EncodeToString(paired.DeviceKeyID)
		present := false
		for _, peer := range view.Devices {
			present = present || (peer.Approved != "" && peer.Identity.ID == id)
		}
		if !present {
			c.revokeAccountPairing(id)
			view.Paired = false
		}
	}
	if autoLink && !view.Paired {
		for _, peer := range view.Devices {
			if peer.Approved != "" && mobileAccountDevice(peer) && a.attempted != peer.Identity.ID && a.session.Replaced != peer.Identity.ID {
				a.attempted = peer.Identity.ID
				if c.offerAccountPairing(ctx, peer) == nil {
					view.Paired = true
				}
				break
			}
		}
	}
}

func (c *BrokerClient) offerAccountPairing(ctx context.Context, peer accountDevice) error {
	signing, e1 := base64.RawURLEncoding.DecodeString(peer.Identity.Signing)
	agreement, e2 := base64.RawURLEncoding.DecodeString(peer.Identity.Agreement)
	if e1 != nil || e2 != nil || len(signing) != 32 || len(agreement) != 32 || hex.EncodeToString(broker.KeyIDFor(signing, agreement)) != peer.Identity.ID {
		return errors.New("Could not verify the account device keys.")
	}
	raw := make([]byte, 20)
	if _, e := rand.Read(raw); e != nil {
		return e
	}
	id := make([]byte, 16)
	if _, e := rand.Read(id); e != nil {
		return e
	}
	sender := hex.EncodeToString(c.identity.KeyID())
	envelope, e := accountEnvelope(c.identity.Agreement, agreement, id, raw, sender, peer.Identity.ID)
	if e != nil {
		return e
	}
	c.mu.Lock()
	if c.pairing != nil || c.cancel != nil {
		c.mu.Unlock()
		return errors.New("A phone is already paired or pairing.")
	}
	cancel := make(chan struct{})
	c.cancel, c.accountJoin = cancel, cancel
	c.mu.Unlock()
	offerID := hex.EncodeToString(id)
	if err := c.accountRequest(ctx, http.MethodPost, accountPath+"/offers", map[string]string{"id": offerID, "recipient": peer.Identity.ID, "envelope": envelope}, nil, true); err != nil {
		c.mu.Lock()
		if c.cancel == cancel {
			c.cancel, c.accountJoin = nil, nil
		}
		c.mu.Unlock()
		return err
	}
	c.account.attempted = peer.Identity.ID
	go c.joinAccountPhone(raw, broker.KeyIDFor(signing, agreement), offerID, c.account.session.Token, cancel)
	return nil
}

func accountEnvelope(private, public, id, code []byte, sender, recipient string) (string, error) {
	curve := ecdh.X25519()
	own, err := curve.NewPrivateKey(private)
	if err != nil {
		return "", err
	}
	peer, err := curve.NewPublicKey(public)
	if err != nil {
		return "", err
	}
	shared, err := own.ECDH(peer)
	if err != nil {
		return "", err
	}
	key, err := hkdf.Key(sha256.New, shared, id, "agentb/account-offer/v1", 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, code, []byte(sender+"\x00"+recipient))), nil
}

func (c *BrokerClient) joinAccountPhone(code, peer []byte, offerID, token string, cancel chan struct{}) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Minute)
	defer stop()
	go func() {
		select {
		case <-cancel:
			stop()
		case <-ctx.Done():
		}
	}()
	defer func() {
		c.mu.Lock()
		if c.cancel == cancel {
			c.cancel, c.accountJoin = nil, nil
		}
		c.mu.Unlock()
		c.account.Lock()
		defer c.account.Unlock()
		if c.account.session.Token == token {
			cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_ = c.accountRequest(cleanup, http.MethodDelete, accountPath+"/offers/"+offerID, nil, nil, true)
		}
	}()
	if c.waitPhoneRemovalDial(ctx) != nil {
		return
	}
	transport, err := c.dial(ctx)
	if err != nil {
		return
	}
	defer transport.Close(1000, "account pairing ended")
	receive := func() (broker.Frame, error) {
		raw, err := transport.Receive(ctx)
		if err != nil {
			return broker.Frame{}, err
		}
		return broker.Decode(raw)
	}
	pairing, err := broker.BeginPairingForDevice(transport, c.identity, code, peer, receive, func(offer broker.PairingOffer) bool {
		return c.askTicket(offer.DeviceKeyID) == nil
	})
	if err != nil {
		return
	}
	pairing.AccountLinked = true
	if c.acceptPairing(pairing) != nil {
		return
	}
	c.mu.Lock()
	if c.cancel != cancel || c.pairing != nil || ctx.Err() != nil {
		_ = c.queuePhoneRemovalLocked(pairing.PairingID)
		c.mu.Unlock()
		return
	}
	if c.lan.rules != nil {
		pairing.LANAdvice = "new"
	}
	if c.savePairing(pairing) != nil {
		_ = c.queuePhoneRemovalLocked(pairing.PairingID)
		c.mu.Unlock()
		return
	}
	c.pairing = &pairing
	c.device = "phone"
	c.status = broker.Status{State: "broker unreachable"}
	c.cancel, c.accountJoin = nil, nil
	c.mu.Unlock()
	c.startSession(pairing)
}

func (c *BrokerClient) cancelAccountJoin(peer string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accountJoin != nil && c.cancel == c.accountJoin && (peer == "" || peer == c.account.attempted) {
		close(c.accountJoin)
		c.cancel, c.accountJoin = nil, nil
	}
}

func (c *BrokerClient) revokeAccountPairing(peer string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pairing := c.pairing
	if pairing == nil || !pairing.AccountLinked || peer != "" && hex.EncodeToString(pairing.DeviceKeyID) != peer {
		return
	}
	_ = c.forgetPhoneLocked(true)
	c.keepUnlinkedLocked(pairing.DeviceKeyID)
}

func (c *BrokerClient) relayAllowance() string {
	c.mu.Lock()
	until := c.accountRelayUntil
	c.mu.Unlock()
	if !time.Now().Before(until) {
		return ""
	}
	return fmt.Sprintf("Relay allowance used. Resets %s UTC. Direct link available.", until.UTC().Format("Jan 2, 15:04"))
}
