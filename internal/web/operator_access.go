package web

import (
	"log"
	"net/http"
	"sync/atomic"
)

// windowBrowser is the process id of the app window's own browser (item 3c1): a request
// from it, or from a process it started, is the person at the window, not the agent.
var windowBrowser atomic.Uint32

// SetWindowBrowserProcess records the app window's browser process id, 0 when it closes.
func SetWindowBrowserProcess(pid uint32) { windowBrowser.Store(pid) }

type operatorState struct{ request func(*http.Request) error }

func newOperatorState() operatorState                        { return operatorState{request: requireOperatorHTTPClient} }
func (s *Server) operatorOwnedRequest(r *http.Request) error { return s.operatorState.request(r) }
func (s *Server) operatorRequestAvailable() bool             { return s.operatorState.request != nil }
func protectedShellConfigField(patch map[string]any) string {
	if raw, ok := patch["credentials"].(map[string]any); ok {
		for _, field := range []string{"ask_before_use", "idle_hours"} {
			if _, present := raw[field]; present {
				return "credentials." + field
			}
		}
	}
	if rawTools, ok := patch["tools"]; ok {
		if toolConfig, ok := rawTools.(map[string]any); ok {
			if _, present := toolConfig["diagnostics"]; present {
				return "tools.diagnostics"
			}
		}
	}
	raw, ok := patch["shell"]
	if !ok {
		return ""
	}
	shell, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	for _, field := range []string{"ask_untrusted_operator"} {
		if _, present := shell[field]; present {
			return "shell." + field
		}
	}
	return ""
}

func (s *Server) requireOperatorConfigRequest(w http.ResponseWriter, r *http.Request, patch map[string]any) bool {
	field := protectedShellConfigField(patch)
	if field == "" {
		return true
	}
	if err := s.operatorState.request(r); err != nil {
		log.Printf("SECURITY: protected config mutation refused field=%s: %v", field, err)
		writeError(w, http.StatusForbidden, "security-sensitive shell settings refused: "+err.Error(), field)
		return false
	}
	return true
}
