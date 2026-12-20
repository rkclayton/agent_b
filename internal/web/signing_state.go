package web

import (
	"context"
	"os"
	"sync"

	"harness/internal/buildinfo"
	"harness/internal/events"
	"harness/internal/signing"
)

type hostProtectionState struct {
	signing       signing.Manager
	signingMu     sync.Mutex
	signingStatus signing.Status
	signingReady  chan struct{}
}

func (s *Server) setSigningManager(manager signing.Manager) {
	s.protection.signing = manager
	s.protection.signingReady = make(chan struct{})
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
