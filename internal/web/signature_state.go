package web

import (
	"log"
	"os"
	"runtime"
	"sync/atomic"

	"harness/internal/events"
	"harness/internal/updater"
)

// signatureCheck is Windows' decision on the running executable, for About's signed word.
type signatureCheck struct {
	ready  chan struct{} // nil when this build is not checked
	status atomic.Pointer[string]
}

// CheckSignature asks once, in the background: nothing at start waits for it.
func (s *Server) CheckSignature() {
	if runtime.GOOS != "windows" {
		return
	}
	s.signature.ready = make(chan struct{})
	go func() {
		defer close(s.signature.ready)
		path, err := os.Executable()
		if err == nil {
			var signature updater.Signature
			if signature, err = updater.InspectSignature(path); err == nil {
				s.signature.status.Store(&signature.Status)
				return
			}
		}
		log.Printf("inspect the installed signature: %v", err)
		s.bus.PublishTransient(events.New(events.Error, "", "", map[string]any{"where": "signature_verify", "class": "internal"}))
	}()
}

func (s *Server) signatureState() map[string]string {
	if status := s.signature.status.Load(); status != nil {
		return map[string]string{"status": *status}
	}
	return map[string]string{}
}
