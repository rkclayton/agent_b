package web

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"harness/internal/buildinfo"
	"harness/internal/events"
	"harness/internal/hardening"
	"harness/internal/signing"
)

type hostProtectionState struct {
	hardening     hardening.Manager
	hardeningMu   sync.RWMutex
	hardeningOp   hardeningOperation
	signing       signing.Manager
	signingMu     sync.Mutex
	signingStatus signing.Status
	signingReady  chan struct{}
}

func (s *Server) hardeningManager() hardening.Manager { return s.protection.hardening }

func (s *Server) setHardeningManager(manager hardening.Manager) { s.protection.hardening = manager }

func (s *Server) setSigningManager(manager signing.Manager) {
	s.protection.signing = manager
	s.protection.signingReady = make(chan struct{})
}

type hardeningOperation struct {
	Action     string `json:"action,omitempty"`
	State      string `json:"state,omitempty"`
	Message    string `json:"message,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type hardeningResponse struct {
	hardening.Status
	Operation hardeningOperation `json:"operation"`
}

func (s *Server) beginHardening(action, message string) {
	s.protection.hardeningMu.Lock()
	s.protection.hardeningOp = hardeningOperation{
		Action: action, State: "running", Message: message,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	s.protection.hardeningMu.Unlock()
}

func (s *Server) progressHardening(message string) {
	s.protection.hardeningMu.Lock()
	s.protection.hardeningOp.Message = message
	s.protection.hardeningMu.Unlock()
}

func (s *Server) finishHardening(state, message string) {
	s.protection.hardeningMu.Lock()
	s.protection.hardeningOp.State = state
	s.protection.hardeningOp.Message = message
	s.protection.hardeningOp.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	s.protection.hardeningMu.Unlock()
	if state == "failed" && s.bus != nil {
		s.bus.Publish(events.New(events.Error, "", "", map[string]any{"where": "hardening", "message": message}))
	}
}

func (s *Server) hardeningOperation() hardeningOperation {
	s.protection.hardeningMu.RLock()
	defer s.protection.hardeningMu.RUnlock()
	return s.protection.hardeningOp
}

func (s *Server) writeHardeningStatus(w http.ResponseWriter, status hardening.Status) {
	writeJSON(w, http.StatusOK, hardeningResponse{Status: status, Operation: s.hardeningOperation()})
}

// signingState is read-only build identity for About. Release signing is an
// offline publisher operation; the running application exposes no signing API.
func (s *Server) signingState() signing.Status {
	s.protection.signingMu.Lock()
	defer s.protection.signingMu.Unlock()
	return s.protection.signingStatus
}

func (s *Server) RefreshSigningState(ctx context.Context) error {
	status, err := s.protection.signing.Status(ctx, signing.Request{ExpectedHash: buildinfo.Current().ExecutableSHA256, ProcessID: os.Getpid()})
	s.protection.signingMu.Lock()
	if err == nil {
		s.protection.signingStatus = status
	}
	if ready := s.protection.signingReady; ready != nil {
		select {
		case <-ready:
		default:
			close(ready)
		}
	}
	s.protection.signingMu.Unlock()
	if err != nil {
		class := "internal"
		if ctx.Err() == context.DeadlineExceeded {
			class = "timeout"
		}
		s.bus.PublishTransient(events.New(events.Error, "", "", map[string]any{"where": "signature_verify", "class": class}))
	}
	return err
}
