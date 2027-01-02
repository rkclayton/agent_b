package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"harness/internal/broker"
)

// accountProviders are the ways in beside the email code (item 3cu), in the order shown.
var accountProviders = []string{"apple", "google"}

const providerRecheck = time.Hour

type providerAnswers struct {
	sync.Mutex
	offered []string
	asked   time.Time
}

type providerStart struct {
	Challenge string `json:"challenge_id"`
	Seconds   int    `json:"expires_in_s"`
	Authorize string `json:"authorize_url"`
}

func publicAccountIdentity(identity broker.Identity) accountIdentity {
	return accountIdentity{hex.EncodeToString(identity.KeyID()), base64.RawURLEncoding.EncodeToString(identity.SigningPublic()), base64.RawURLEncoding.EncodeToString(identity.AgreementPublic())}
}

func (c *BrokerClient) startProvider(ctx context.Context, provider string, identity broker.Identity) (providerStart, error) {
	return c.startProviderWithReturn(ctx, provider, identity, "", "")
}

// startProviderWithReturn starts a sign-in whose browser answer comes back to a
// listener on this PC. The contract names return_address and verifier_hash
// together and never apart; without both, the service answers exactly as it
// always has.
func (c *BrokerClient) startProviderWithReturn(ctx context.Context, provider string, identity broker.Identity, returnAddress, verifierHash string) (providerStart, error) {
	var started providerStart
	kind, name := accountInstallIdentity()
	body := map[string]any{"provider": provider, "name": name, "kind": kind, "identity": publicAccountIdentity(identity)}
	if returnAddress != "" && verifierHash != "" {
		body["return_address"] = returnAddress
		body["verifier_hash"] = verifierHash
	}
	err := c.accountRequest(ctx, http.MethodPost, accountPath+"/provider/start", body, &started, false)
	if err != nil {
		return started, err
	}
	if started.Authorize == "" {
		return started, accountProblem{"not_configured"}
	}
	// the page hands this address to the default browser, so nothing but a web page passes
	if target, err := url.Parse(started.Authorize); err != nil || target.Scheme != "https" || target.Host == "" || started.Challenge == "" {
		return started, errors.New("Account service sent an invalid answer.")
	}
	return started, nil
}

// signInVerifier is the text the contract keeps for one challenge: the base64url
// of 32 random bytes. Its SHA-256 goes to the service as verifier_hash with the
// return address, never apart; the text itself is never logged, never saved and
// never put in the page.
func signInVerifier() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func verifierHashOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// offeredProviders asks which providers the account service has set up, at most once an hour. It asks
// with a throwaway identity: opening Settings tells the service nothing about this PC.
func (c *BrokerClient) offeredProviders(ctx context.Context) []string {
	p := &c.providers
	p.Lock()
	defer p.Unlock()
	if !p.asked.IsZero() && time.Since(p.asked) < providerRecheck {
		return p.offered
	}
	stranger := broker.Identity{SigningSeed: make([]byte, 32), Agreement: make([]byte, 32)}
	if _, err := rand.Read(stranger.SigningSeed); err != nil {
		return nil
	}
	if _, err := rand.Read(stranger.Agreement); err != nil {
		return nil
	}
	offered := []string{}
	for _, provider := range accountProviders {
		_, err := c.startProvider(ctx, provider, stranger)
		var refused accountProblem
		if err != nil && !(errors.As(err, &refused) && refused.Code == "not_configured") {
			return nil // no answer is not a no: asked again the next time the page opens
		}
		if err == nil {
			offered = append(offered, provider)
		}
	}
	p.offered, p.asked = offered, time.Now()
	return offered
}

// withdrawProvider hides a button whose provider the service has just said it does not have.
func (c *BrokerClient) withdrawProvider(provider string) {
	p := &c.providers
	p.Lock()
	defer p.Unlock()
	p.offered = slices.DeleteFunc(slices.Clone(p.offered), func(name string) bool { return name == provider })
}

func (s *Server) accountMethods(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	offered := []string{}
	if c, ok := s.brokerHost().(*BrokerClient); ok && c.account.base != "" {
		offered = append(offered, c.offeredProviders(r.Context())...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": offered})
}
