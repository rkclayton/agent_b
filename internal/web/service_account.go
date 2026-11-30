package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/serviceaccount"
	"harness/internal/tools"
)

const managedServiceAccount = credential.ServiceAccount

func (s *Server) serviceAccount(w http.ResponseWriter, r *http.Request) {
	if s.account == nil || s.credential == nil || s.shell == nil {
		writeError(w, http.StatusConflict, "service-account setup runtime is unavailable", "shell.service_account")
		return
	}
	account := managedServiceAccount

	switch r.Method {
	case http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		status, err := s.account.Status(ctx, account)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account")
			return
		}
		s.accountMu.Lock()
		status = s.serviceAccountState(r.Context(), status)
		s.accountMu.Unlock()
		if connectionID := strings.TrimSpace(r.URL.Query().Get("connection_id")); connectionID != "" {
			if _, requestErr := s.serviceIdentityHardeningRequest(connectionID); requestErr != nil {
				status.SetupUnavailable = requestErr.Error()
			}
		}
		if message, readErr := os.ReadFile(filepath.Join(s.roots.Data, "execution-policy.txt")); readErr == nil {
			status.ExecutionPolicyMessage = strings.TrimSpace(string(message))
		}
		writeJSON(w, http.StatusOK, status)
	case http.MethodPost:
		s.setupServiceAccount(w, r, account)
	default:
		method(w)
	}
}

func (s *Server) setupServiceAccount(w http.ResponseWriter, r *http.Request, account string) {
	if s.serviceIdentityChangeBlocked() {
		writeError(w, http.StatusConflict, "service identity cannot change while a chat is running; stop or finish the chat first", "shell.service_account.enabled")
		return
	}
	if !s.accountMu.TryLock() {
		writeError(w, http.StatusConflict, "another service-account setup is already in progress", "shell.service_account")
		return
	}
	defer s.accountMu.Unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var body struct {
		Action            string   `json:"action"`
		ConnectionID      string   `json:"connection_id"`
		AllowLocalNetwork bool     `json:"allow_local_network"`
		LocalSubnets      []string `json:"local_subnets"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Action != "provision" {
		writeError(w, http.StatusBadRequest, "action must be provision", "action")
		return
	}
	setupFinished := false
	defer func() {
		if !setupFinished {
			if _, err := s.disableConfiguredServiceAccount(account); err != nil {
				log.Printf("service identity setup failed and disabling it also failed: %v", err)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	status, err := s.account.Status(ctx, account)
	cancel()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account")
		return
	}
	if !status.Supported {
		writeError(w, http.StatusBadRequest, "local service-account setup is supported only on Windows", "shell.service_account")
		return
	}
	if status.Administrator {
		writeError(w, http.StatusConflict, "refusing to manage an account that belongs to Administrators", "shell.service_account")
		return
	}
	currentState := s.serviceAccountState(r.Context(), status)
	if currentState.State == "ready" {
		setupFinished = true
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"message": "service identity already ready: existing agentb-svc credential works; no account change was needed",
			"account": currentState,
		})
		return
	}
	protectionRequest, err := s.serviceIdentityHardeningRequest(body.ConnectionID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "connection_id")
		return
	}
	protectionRequest.AllowLocalNetwork = body.AllowLocalNetwork
	protectionRequest.LocalSubnets = append([]string(nil), body.LocalSubnets...)
	if status.Exists && s.credential.Status().Stored {
		testConfig := s.ConfigSnapshot()
		testConfig.Shell.ServiceAccount.Account = account
		testConfig.Shell.ServiceAccount.Domain = "."
		testConfig.Shell.ServiceAccount.Enabled = true
		s.shell.Configure(testConfig)
		testContext, testCancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, testErr := s.shellTest(testContext)
		testCancel()
		if testErr == nil {
			masked, enableErr := s.enableConfiguredServiceAccount(account, body.AllowLocalNetwork, body.LocalSubnets)
			if enableErr != nil {
				s.shell.Configure(s.ConfigSnapshot())
				writeError(w, http.StatusInternalServerError, enableErr.Error(), "shell.service_account.enabled")
				return
			}
			setupFinished = true
			status.State, status.Action = "ready", ""
			credentialStatus := s.credential.Status()
			s.bus.Publish(events.New(events.ShellCredential, "", "", credentialStatus))
			s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "message": "service identity ready: the existing credential works; no Windows elevation was needed",
				"account": status, "credential": credentialStatus, "identity": s.shell.IdentityStatus(), "config": masked,
			})
			return
		}
		s.shell.Configure(s.ConfigSnapshot())
	}

	previous, hadPrevious, err := s.previousCredential()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the existing credential could not be preserved before setup", "shell.service_account.password")
		return
	}
	defer clearSecret(previous)
	password, err := generatedServicePassword()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account.password")
		return
	}
	if err := s.credential.Write(password); err != nil {
		clearSecret(password)
		writeError(w, http.StatusInternalServerError, err.Error(), "shell.service_account.password")
		return
	}
	clearSecret(password)

	// The request is deliberately detached while Windows displays UAC. Closing
	// the browser must not strand an account operation halfway through.
	setupContext, setupCancel := context.WithTimeout(context.Background(), 5*time.Minute)
	result, setupErr := s.account.Setup(setupContext, account, s.credential.Path(), status.Exists, &serviceaccount.Protection{
		ApplicationDirectory: protectionRequest.ApplicationDirectory,
		DataDirectory:        protectionRequest.DataDirectory,
		WorkspaceDirectory:   protectionRequest.WorkspaceDirectory,
		ExchangeDirectory:    protectionRequest.ExchangeDirectory,
		AllowLocalNetwork:    protectionRequest.AllowLocalNetwork,
		LocalSubnets:         protectionRequest.LocalSubnets,
		AllowedModelRanges:   protectionRequest.AllowedModelRanges,
	})
	setupCancel()
	if setupErr != nil {
		// what the operator sees is the result the elevated
		// child WROTE, complete, with the log path beside it -- never raw CLIXML
		// and never truncated. A launch that never happened is its own state: no
		// account was touched, so there is nothing to inspect or repair.
		if result.Launch == serviceaccount.LaunchDeclined {
			if restoreErr := s.restoreCredential(previous, hadPrevious); restoreErr != nil {
				writeError(w, http.StatusInternalServerError, setupErr.Error()+"; restoring the prior credential also failed", "shell.service_account")
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":    setupErr.Error(),
				"field":    "shell.service_account",
				"declined": true,
				"log":      result.LogPath,
			})
			return
		}
		if !result.Attempted {
			if restoreErr := s.restoreCredential(previous, hadPrevious); restoreErr != nil {
				writeError(w, http.StatusInternalServerError, setupErr.Error()+"; restoring the prior credential also failed", "shell.service_account")
				return
			}
			writeError(w, http.StatusBadRequest, setupErr.Error()+"; no account change was attempted", "shell.service_account")
			return
		}
		// A FAILED SETUP MUST NOT LEAVE THE STORE WORSE THAN IT FOUND IT.
		//
		// A new password is written to the store BEFORE elevating. Until now the previous
		// one came back only when UAC was declined or the launch never happened — so a child
		// that STARTED and FAILED left the store holding a password the account had never
		// been given. The operator's 2026-09-27 19:44 Repair did exactly that: his store's
		// mtime is that minute, and it is why the credential written on 09-25 has never
		// authenticated. Every press of the designed fix was breaking it further.
		//
		// The discriminator is the RESULT FILE, not the exit code. Every failure inside the
		// script's body writes one; the password change is inside that body. So no result
		// file means the child died above it, the account was never touched, and the old
		// credential is the correct one. A result file means the body ran and may have set
		// the new password, and then restoring the old one would be the wrong answer — so
		// that case is left alone and reported, as it was.
		if result.Result == nil {
			if restoreErr := s.restoreCredential(previous, hadPrevious); restoreErr != nil {
				writeError(w, http.StatusInternalServerError, setupErr.Error()+"; restoring the prior credential also failed", "shell.service_account")
				return
			}
		}
		credentialStatus := s.credential.Status()
		s.bus.Publish(events.New(events.ShellCredential, "", "", credentialStatus))
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			// NO TEXT NAMES A CONTROL THAT DOES NOT EXIST. This said "use
			// Reset password", and there is no such control anywhere in Settings; the
			// operator read it beside a red box and had nothing to press. What is true is
			// that the elevated run started, so the account may have been changed, and
			// the thing to do is the same thing again.
			"error":      setupErr.Error() + "; the elevated setup had started, so switch Service identity on again to finish it",
			"field":      "shell.service_account",
			"credential": credentialStatus,
			"attempted":  true,
			"log":        result.LogPath,
			"steps":      result.Steps,
		})
		return
	}

	testConfig := s.ConfigSnapshot()
	testConfig.Shell.ServiceAccount.Account = account
	testConfig.Shell.ServiceAccount.Domain = "."
	testConfig.Shell.ServiceAccount.Enabled = true
	s.shell.Configure(testConfig)
	testContext, testCancel := context.WithTimeout(context.Background(), 30*time.Second)
	testMessage, testErr := s.shellTest(testContext)
	testCancel()
	if testErr != nil {
		s.shell.Configure(s.ConfigSnapshot())
		writeError(w, http.StatusBadRequest, "service identity not set up: "+testMessage, "shell.service_account")
		return
	}

	masked, err := s.enableConfiguredServiceAccount(account, body.AllowLocalNetwork, body.LocalSubnets)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": "the account and credential were updated, but enabling the identity split failed: " + err.Error(),
			"field": "shell.service_account.enabled",
		})
		return
	}
	setupFinished = true
	credentialStatus := s.credential.Status()
	s.bus.Publish(events.New(events.ShellCredential, "", "", credentialStatus))
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))

	currentStatus := status
	inspectContext, inspectCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if inspected, inspectErr := s.account.Status(inspectContext, account); inspectErr == nil {
		currentStatus = inspected
	}
	inspectCancel()
	message := "service identity set up: account, protections, credential test, and identity split are ready"
	if status.Exists {
		message = "service identity repaired: adopted existing agentb-svc by password reset; protections, credential test, and identity split are ready"
	}
	response := map[string]any{
		"ok":         true,
		"message":    message,
		"account":    currentStatus,
		"credential": credentialStatus,
		"identity":   s.shell.IdentityStatus(),
		"config":     masked,
		"log":        result.LogPath,
		"steps":      result.Steps,
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) serviceIdentityChangeBlocked() bool {
	if s.registry == nil {
		return false
	}
	for _, item := range s.registry.ListEntries() {
		if item.IsRunning() {
			return true
		}
	}
	return false
}

func (s *Server) disableConfiguredServiceAccount(account string) (any, error) {
	s.mu.Lock()
	previous := *s.cfg
	s.cfg.Shell.ServiceAccount.Account = account
	s.cfg.Shell.ServiceAccount.Domain = "."
	s.cfg.Shell.ServiceAccount.Enabled = false
	if err := s.saveMachineConfig(*s.cfg); err != nil {
		*s.cfg = previous
		s.mu.Unlock()
		return nil, err
	}
	next := *s.cfg
	masked := s.cfg.Masked()
	s.mu.Unlock()
	s.shell.Configure(next)
	if s.runner != nil {
		s.runner.Configure(next)
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked}))
	}
	return masked, nil
}

// ReconcileServiceIdentityAtStartup migrates an older enabled configuration only
// when the complete identity is not ready. A working opt-in remains enabled.
func (s *Server) ReconcileServiceIdentityAtStartup(ctx context.Context) error {
	if !s.ConfigSnapshot().Shell.ServiceAccount.Enabled {
		return nil
	}
	ready := false
	reason := "the account or its stored credential is not ready"
	if s.account != nil && s.credential != nil && s.shellTest != nil {
		if status, err := s.account.Status(ctx, managedServiceAccount); err == nil {
			s.accountMu.Lock()
			status = s.serviceAccountState(ctx, status)
			s.accountMu.Unlock()
			ready = status.State == "ready"
			if !ready && status.State != "" {
				reason = strings.ReplaceAll(status.State, "_", " ")
			}
		}
	}
	if ready {
		return nil
	}
	masked, err := s.disableConfiguredServiceAccount(managedServiceAccount)
	if err == nil && s.bus != nil {
		s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": masked, "notice": "Service identity was switched off at start-up: " + reason + "."}))
	}
	return err
}

func (s *Server) serviceAccountState(ctx context.Context, status serviceaccount.Status) serviceaccount.Status {
	status.Account = managedServiceAccount
	credentialStatus := s.credential.Status()
	status.CredentialStored = credentialStatus.Stored
	status.CredentialScope = credentialStatus.Scope
	switch {
	case !status.Supported:
		status.State, status.Action = "unsupported", ""
	case status.Administrator:
		status.State, status.Action = "administrator", "Repair"
	case status.LockedOut:
		status.State, status.Action = "locked_out", "Repair"
	case !status.Exists:
		status.State, status.Action = "missing", "Set up"
	case !status.CredentialStored:
		if s.credentialRejected {
			status.State = "invalid_credential"
		} else {
			status.State = "missing_credential"
		}
		status.Action = "Repair"
	case !s.ConfigSnapshot().Shell.ServiceAccount.Enabled:
		// with the split off there is no identity in use, so nothing
		// tests it and no alarm is raised. This path ran the live test on every
		// Settings render, which is how ten approval alarms appeared in four
		// minutes for an account the product was not using.
		status.State, status.Action = "disabled", ""
	default:
		testContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, err := s.shellTest(testContext); errors.Is(err, tools.ErrServiceCredentialRejected) {
			_ = s.credential.Clear()
			s.credentialRejected = true
			status.State, status.Action = "invalid_credential", "Repair"
		} else if errors.Is(err, tools.ErrServiceAccountLocked) {
			status.LockedOut = true
			status.State, status.Action = "locked_out", "Repair"
		} else if err != nil {
			status.State, status.Action = "credential_check_failed", "Repair"
		} else {
			s.credentialRejected = false
			status.State, status.Action = "ready", ""
		}
	}
	return status
}

func (s *Server) previousCredential() ([]byte, bool, error) {
	if !s.credential.Status().Stored {
		return nil, false, nil
	}
	value, err := s.credential.Read()
	return value, err == nil, err
}

func (s *Server) restoreCredential(previous []byte, stored bool) error {
	if !stored {
		return s.credential.Clear()
	}
	return s.credential.Write(previous)
}

func (s *Server) enableConfiguredServiceAccount(account string, allowLocalNetwork bool, localSubnets []string) (any, error) {
	s.mu.Lock()
	previous := *s.cfg
	s.cfg.Shell.ServiceAccount.Account = account
	s.cfg.Shell.ServiceAccount.Domain = "."
	s.cfg.Shell.ServiceAccount.Enabled = true
	s.cfg.Shell.AllowLocalNetwork = allowLocalNetwork
	s.cfg.Shell.ConfirmedLocalSubnets = append([]string(nil), localSubnets...)
	if err := s.saveMachineConfig(*s.cfg); err != nil {
		*s.cfg = previous
		s.mu.Unlock()
		return nil, err
	}
	next := *s.cfg
	masked := s.cfg.Masked()
	s.mu.Unlock()
	s.shell.Configure(next)
	if s.runner != nil {
		s.runner.Configure(next)
	}
	return masked, nil
}

func generatedServicePassword() ([]byte, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		clearSecret(value)
		return nil, fmt.Errorf("generate service-account password: %w", err)
	}
	encoded := make([]byte, base64.RawURLEncoding.EncodedLen(len(value)))
	base64.RawURLEncoding.Encode(encoded, value)
	clearSecret(value)
	return encoded, nil
}

func clearSecret(value []byte) {
	for index := range value {
		value[index] = 0
	}
}
