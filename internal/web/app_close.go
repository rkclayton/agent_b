package web

import (
	"net/http"
	"time"

	"harness/internal/events"
)

// Item 36r: the app does not close under a run in session without asking. Every way the app
// can ask first when it ends a run -- the tray Exit, a native close without a tray or an update --
// comes here; the page shows the question and answers through appCloseEndpoint.

// SetAppQuit names what closes the app once the guard allows it.
func (s *Server) SetAppQuit(quit func()) { s.appQuit = quit }

type appCloseRun struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
	WorkingMS int64  `json:"working_ms"`
}

func (s *Server) runsInSession() []appCloseRun {
	if s.scheduler == nil {
		return nil
	}
	runs := []appCloseRun{}
	for _, run := range s.scheduler.RunsInSession() {
		runs = append(runs, appCloseRun{SessionID: run.SessionID, Label: run.Label, WorkingMS: run.Working.Milliseconds()})
	}
	return runs
}

// AppCloseRequested reports whether the app may close now. With a run in session it does not
// close: every open page is asked. A tray request also survives opening a page from the tray.
func (s *Server) AppCloseRequested(source string) bool {
	runs := s.runsInSession()
	if len(runs) == 0 {
		return true
	}
	if source == "tray" {
		s.trayClosePending.Store(true)
	}
	s.bus.Publish(events.New(events.AppCloseAsked, "", "", map[string]any{"source": source, "runs": runs, "asked_at": time.Now().UTC().Format(time.RFC3339Nano)}))
	return false
}

// HoldRunsForUpdate reserves the idle scheduler after download and verification.
func (s *Server) HoldRunsForUpdate() (func(), bool) {
	if s.scheduler == nil {
		return func() {}, true
	}
	release, idle := s.scheduler.HoldForRestart()
	if !idle {
		s.AppCloseRequested("update")
	}
	return release, idle
}

// EndRunsForAppClose ends every run with reason app_closed and returns once each is recorded.
func (s *Server) EndRunsForAppClose() int {
	if s.scheduler == nil {
		return 0
	}
	return len(s.scheduler.EndForAppClose())
}

func (s *Server) appCloseEndpoint(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"runs": s.runsInSession(), "tray_pending": s.trayClosePending.Load()})
	case http.MethodPost:
		var body struct {
			Action string `json:"action"`
		}
		if !decode(w, r, &body) {
			return
		}
		switch body.Action {
		case "request":
			if !s.AppCloseRequested("window") {
				writeJSON(w, http.StatusOK, map[string]any{"closing": false, "runs": s.runsInSession()})
				return
			}
		case "end":
			s.trayClosePending.Store(false)
			s.EndRunsForAppClose()
		case "keep-working":
			s.trayClosePending.Store(false)
			writeJSON(w, http.StatusOK, map[string]any{"closing": false})
			return
		default:
			writeError(w, http.StatusBadRequest, "action must be request, end or keep-working", "action")
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"closing": true})
		if s.appQuit != nil {
			go s.appQuit()
		}
	default:
		method(w)
	}
}
