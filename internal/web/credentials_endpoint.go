package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"harness/internal/events"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"harness/internal/credential"
	"harness/internal/identity"
)

// TRUSTED MANAGEMENT, and nothing else may touch it.
//
// These endpoints are reachable only with the operator's page session cookie AND the
// mutation token, which the server's own guards enforce for every mutation and, for the
// listing, through the protected-read set — so a tool process, the model, a chat, or a
// broker-paired phone cannot read, list or change a credential. A model may propose a public
// Entra definition published by an MCP resource, but it is written only after the local
// operator approves the connector card; interactive sign-in remains Settings-only. Secret
// values never travel outward: the listing carries name, kind, origin and date.

var (
	credentialMu      sync.RWMutex
	credentialVault   *credential.Vault
	identityMu        sync.RWMutex
	identityProviders = map[string]identity.Provider{}
)

func (s *Server) SetBrowserData(readClear func(bool) (int64, error)) { s.browserData = readClear }

func (s *Server) browserDataEndpoint(w http.ResponseWriter, r *http.Request) {
	if pairedDeviceAuthenticated(r) || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-AgentB-Mutation-Token")), []byte(s.mutationToken)) != 1 {
		writeError(w, http.StatusForbidden, "the page token is required", "browser_data")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.browserData == nil {
		writeError(w, http.StatusServiceUnavailable, "Browser data is unavailable. Try again.", "browser_data")
		return
	}
	size, err := s.browserData(r.Method == http.MethodPost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Browser data could not be read or cleared. Try again.", "browser_data")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"bytes": size})
}

// SetCredentialVault hands the server the store. Nil means the section reports that no
// store is available rather than pretending to have one.
func SetCredentialVault(vault *credential.Vault) {
	credentialMu.Lock()
	credentialVault = vault
	credentialMu.Unlock()
}

func SetIdentityProvider(kind string, provider identity.Provider) {
	identityMu.Lock()
	defer identityMu.Unlock()
	kind = strings.ToLower(strings.TrimSpace(kind))
	if provider == nil {
		delete(identityProviders, kind)
		return
	}
	identityProviders[kind] = provider
}

func identityProvider(kind string) identity.Provider {
	identityMu.RLock()
	defer identityMu.RUnlock()
	return identityProviders[strings.ToLower(strings.TrimSpace(kind))]
}

func vaultOrNil() *credential.Vault {
	credentialMu.RLock()
	defer credentialMu.RUnlock()
	return credentialVault
}

func credentialListing(ctx context.Context, entries []credential.Entry) []map[string]any {
	listed := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		item := map[string]any{"name": entry.Name, "kind": entry.Kind, "origin": entry.Origin, "origins": entry.Destinations(), "header": entry.Header, "scheme": entry.Scheme, "stored_at": entry.StoredAt}
		if entry.Microsoft {
			item["microsoft"] = true
		}
		if provider := identityProvider(entry.Kind); provider != nil {
			account, err := provider.Account(ctx, entry.Name)
			item["account"] = account
			item["sign_in_needed"] = err != nil || account == ""
		}
		listed = append(listed, item)
	}
	return listed
}

func credentialEntry(entries []credential.Entry, name string) (credential.Entry, bool) {
	for _, entry := range entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return credential.Entry{}, false
}

var credentialSetupKinds = map[string]string{"save_key": "key", "add": "key", "sign_in": "sign_in"}

type setupStatus struct {
	http.ResponseWriter
	status int
}

func (w *setupStatus) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// recordCredentialSetup sends fixed words only: never the credential's name, origin or error text.
func (s *Server) recordCredentialSetup(vault *credential.Vault, name, kind string, status int, elapsed time.Duration) {
	microsoft := false
	if kind == "sign_in" && vault != nil {
		if entry, err := vault.Lookup(name); err == nil {
			microsoft = entry.Microsoft
		}
	}
	s.queueRunTelemetry(events.CredentialSetup, credentialSetupRecord(kind, microsoft, status, elapsed))
}

func credentialSetupRecord(kind string, microsoft bool, status int, elapsed time.Duration) map[string]any {
	provider := "none"
	if kind == "sign_in" {
		provider = "google"
		if microsoft {
			provider = "microsoft"
		}
	}
	outcome, class := "completed", "none"
	if status >= 300 {
		outcome = "failed"
		switch {
		case kind == "sign_in" && status == http.StatusBadRequest:
			class = "refused"
		case status == http.StatusBadRequest:
			class = "invalid_input"
		case status >= 500:
			class = "storage"
		default:
			class = "other"
		}
	}
	return map[string]any{"kind": kind, "provider": provider, "outcome": outcome, "failure_class": class,
		"elapsed_seconds": max(0, min(int64(elapsed/time.Second), 2147483647))}
}

func writeCredentialInputError(w http.ResponseWriter, err error) {
	field := "credentials"
	var input *credential.FieldError
	if errors.As(err, &input) {
		field = input.Field
	}
	writeError(w, http.StatusBadRequest, err.Error(), field)
}

func (s *Server) credentialsEndpoint(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-AgentB-Mutation-Token")), []byte(s.mutationToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "the page token is required", "credentials")
		return
	}
	// secret entry is the OPERATOR'S PAGE and nothing else. A broker-paired phone
	// is a full-authority surface for chatting, deliberately — but it is not where a
	// credential is typed, read or removed, so it is refused here by name rather than
	// left to the guards that admit it everywhere else.
	if pairedDeviceAuthenticated(r) {
		writeError(w, http.StatusForbidden, "credentials are managed in Settings on this machine", "credentials")
		return
	}
	vault := vaultOrNil()
	if vault == nil {
		writeError(w, http.StatusServiceUnavailable, "no credential store is available", "credentials")
		return
	}
	switch r.Method {
	case http.MethodGet:
		entries, err := vault.List()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "credentials")
			return
		}
		if entries == nil {
			entries = []credential.Entry{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"credentials": credentialListing(r.Context(), entries)})
	case http.MethodPost:
		var body struct {
			Action       string   `json:"action"`
			Previous     string   `json:"previous"`
			Scheme       string   `json:"scheme"`
			Password     string   `json:"password"`
			Name         string   `json:"name"`
			Origin       string   `json:"origin"`
			Origins      []string `json:"origins"`
			Header       string   `json:"header"`
			Secret       string   `json:"secret"`
			User         string   `json:"user"`
			Host         string   `json:"host"`
			Port         string   `json:"port"`
			Tenant       string   `json:"tenant"`
			ClientID     string   `json:"client_id"`
			Scopes       string   `json:"scopes"`
			ClientSecret string   `json:"client_secret"`
			// Services are the Google services asked for, each "read" or "full" (item 3co)
			Services map[string]string `json:"services"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "the request is not readable", "credentials")
			return
		}
		name := strings.TrimSpace(body.Name)
		// item 380: one credential.setup record per setup, from its answer's status
		if kind := credentialSetupKinds[strings.TrimSpace(body.Action)]; kind != "" {
			recorder := &setupStatus{ResponseWriter: w, status: http.StatusOK}
			w = recorder
			started := time.Now()
			defer func() { s.recordCredentialSetup(vault, name, kind, recorder.status, time.Since(started)) }()
		}
		switch strings.TrimSpace(body.Action) {
		case "save_key":
			previous := strings.TrimSpace(body.Previous)
			s.mu.Lock()
			next := *s.cfg
			changed := false
			if previous != "" && previous != name {
				next.Services = maps.Clone(next.Services)
				for id, service := range next.Services {
					if service.Auth == "stored:"+previous {
						service.Auth = "stored:" + name
						next.Services[id] = service
						changed = true
					}
				}
			}
			var commit func() error
			if changed {
				commit = func() error { return s.saveMachineConfig(next) }
			}
			err := vault.SaveKey(previous, name, body.Origins, body.Scheme, body.Header, body.Secret, body.Password, commit)
			if err == nil && changed {
				*s.cfg = next
			}
			s.mu.Unlock()
			if err != nil {
				writeCredentialInputError(w, err)
				return
			}
			if changed {
				if s.runner != nil {
					s.runner.Configure(s.ConfigSnapshot())
				}
				if s.bus != nil {
					s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
				}
			}
			vault.NotifyChanged(name)
			if previous != "" && previous != name {
				vault.NotifyChanged(previous)
			}
		case "add":
			origins := body.Origins
			if len(origins) == 0 {
				origins = []string{body.Origin}
			}
			if err := vault.PutKeyOrigins(name, origins, body.Header, body.Secret); err != nil {
				writeCredentialInputError(w, err)
				return
			}
			vault.NotifyChanged(name)
		case "add_entra":
			if err := vault.PutEntra(name, body.Origin, body.Tenant, body.ClientID, strings.Fields(body.Scopes)); err != nil {
				writeCredentialInputError(w, err)
				return
			}
			if provider := identityProvider("entra"); provider != nil {
				_ = provider.SignOut(name)
			}
		case "add_google":
			scopes, origins := strings.Fields(body.Scopes), []string{body.Origin}
			if body.Services != nil {
				var err error
				if scopes, origins, err = credential.GoogleAccess(body.Services, scopes); err != nil {
					body.ClientSecret = ""
					writeCredentialInputError(w, err)
					return
				}
			}
			if err := vault.PutGoogle(name, origins[0], body.ClientID, body.ClientSecret, scopes, origins[1:]...); err != nil {
				body.ClientSecret = ""
				writeCredentialInputError(w, err)
				return
			}
			body.ClientSecret = ""
			if provider := identityProvider("google"); provider != nil {
				_ = provider.SignOut(name)
			}
		case "remove":
			if entries, listErr := vault.List(); listErr == nil {
				if entry, present := credentialEntry(entries, name); present {
					if provider := identityProvider(entry.Kind); provider != nil {
						_ = provider.SignOut(name)
					}
				}
			}
			if err := vault.Delete(name); err != nil {
				writeError(w, http.StatusBadRequest, err.Error(), "credentials")
				return
			}
		case "sign_in", "device_code", "sign_out":
			entries, err := vault.List()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "credentials")
				return
			}
			entry, present := credentialEntry(entries, name)
			if !present && body.Action == "sign_in" && body.Origin != "" {
				origin, err := credential.NormalizeOrigin(body.Origin)
				if err != nil || credential.MicrosoftScope(origin) == "" {
					writeError(w, http.StatusBadRequest, "Choose a Microsoft service address.", "origin")
					return
				}
				if err := vault.PutEntraIfAbsent(name, origin, body.Tenant, body.ClientID, strings.Fields(body.Scopes)); err != nil {
					writeCredentialInputError(w, err)
					return
				}
				entry, err = vault.Lookup(name)
				present = err == nil
			}
			if present && entry.Microsoft && body.Action == "sign_in" && body.Origin != "" && (body.Tenant != "" || body.ClientID != "" || body.Scopes != "") {
				if err := vault.PutEntra(name, entry.Origin, body.Tenant, body.ClientID, strings.Fields(body.Scopes)); err != nil {
					writeCredentialInputError(w, err)
					return
				}
			}
			provider := identityProvider(entry.Kind)
			if !present || provider == nil {
				writeError(w, http.StatusBadRequest, "this credential has no interactive sign-in provider", "credentials")
				return
			}
			switch strings.TrimSpace(body.Action) {
			case "sign_in":
				if s.headless {
					s.headlessCredentialSignIn(w, r, provider, vault, name)
					return
				}
				if _, err := provider.SignIn(r.Context(), name); err != nil {
					message := "sign-in did not complete: " + err.Error()
					if entry.Microsoft && (strings.Contains(message, "AADSTS65002") || strings.Contains(message, "AADSTS53003") || strings.Contains(message, "AADSTS50105")) {
						message = "This tenant refused the Microsoft client. Enter a client ID under Advanced."
					}
					writeError(w, http.StatusBadRequest, message, "credentials")
					return
				}
				vault.NotifyChanged(name)
			case "device_code":
				device, err := provider.DeviceCode(r.Context(), name)
				if err != nil {
					writeError(w, http.StatusBadRequest, "device-code sign-in did not start: "+err.Error(), "credentials")
					return
				}
				go func() {
					if _, err := device.Wait(context.Background()); err == nil {
						vault.NotifyChanged(name)
					}
				}()
				writeJSON(w, http.StatusOK, map[string]any{"user_code": device.UserCode, "verification_url": device.VerificationURL, "message": device.Message})
				return
			case "sign_out":
				if err := provider.SignOut(name); err != nil {
					writeError(w, http.StatusInternalServerError, err.Error(), "credentials")
					return
				}
			}
		default:
			writeError(w, http.StatusBadRequest, "the credential action is not supported", "action")
			return
		}
		entries, err := vault.List()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "credentials")
			return
		}
		// The answer is the listing, so nothing has to ask again — and the listing has
		// never carried a value.
		writeJSON(w, http.StatusOK, map[string]any{"credentials": credentialListing(r.Context(), entries)})
	default:
		method(w)
	}
}

// Keep the request open while the operator signs in in their own browser.
// The callback listener belongs to the provider; the SSH-forwardable port is
// shown to the operator alongside the authorization link.
func (s *Server) headlessCredentialSignIn(w http.ResponseWriter, r *http.Request, provider identity.Provider, vault *credential.Vault, name string) {
	interactive, ok := provider.(interface {
		Interactive(context.Context, string, func(string) error) (string, error)
	})
	if !ok {
		writeError(w, http.StatusBadRequest, "This sign-in provider has no browser flow.", "credentials")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	encoder := json.NewEncoder(w)
	controller := http.NewResponseController(w)
	_, err := interactive.Interactive(r.Context(), name, func(address string) error {
		target, err := url.Parse(address)
		if err != nil {
			return err
		}
		callback, err := url.Parse(target.Query().Get("redirect_uri"))
		if err != nil {
			return err
		}
		if err := encoder.Encode(map[string]string{"authorization_url": address, "callback_port": callback.Port()}); err != nil {
			return err
		}
		return controller.Flush()
	})
	if err != nil {
		_ = encoder.Encode(map[string]string{"error": "Sign-in did not complete: " + err.Error()})
		return
	}
	vault.NotifyChanged(name)
	entries, err := vault.List()
	if err != nil {
		_ = encoder.Encode(map[string]string{"error": "Credentials could not be listed."})
		return
	}
	_ = encoder.Encode(map[string]any{"credentials": credentialListing(r.Context(), entries)})
}
