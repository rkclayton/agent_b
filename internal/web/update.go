package web

import (
	"context"
	"harness/internal/updater"
	"log"
	"net/http"
	"time"
)

func (s *Server) updateEndpoint(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "update service is unavailable", "update")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("attach") == "1" {
			if s.updater.TriggerIfStale(context.Background(), 15*time.Minute) {
				log.Printf("update check on window attach: started")
			} else {
				log.Printf("update check on window attach: skipped (running or checked within 15 minutes)")
			}
		}
		writeJSON(w, http.StatusOK, s.updater.State())
	case http.MethodPost:
		var body struct {
			Action    string `json:"action"`
			SessionID string `json:"session_id"`
			EndRuns   bool   `json:"end_runs"`
		}
		if !decode(w, r, &body) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		switch body.Action {
		case "check":
			if err := s.updater.CheckNow(ctx); err != nil {
				writeError(w, http.StatusBadGateway, s.operationFailure("request", "Update", "check", err), "update")
				return
			}
			writeJSON(w, http.StatusOK, s.updater.State())
		case "install":
			// item 36r: an update never restarts the app under a run. His Update during one
			// asks, as closing does; "Close and end the run" comes back with end_runs.
			if body.EndRuns {
				s.EndRunsForAppClose()
			} else if !s.AppCloseRequested("update") {
				state := s.updater.State()
				updater.RecordStall(s.roots.Data, state.CurrentVersion, state.Version, "run_in_progress")
				writeError(w, http.StatusConflict, "the update waits for the run to end", "run")
				return
			}
			if body.SessionID != "" {
				session, ok := s.registry.Get(body.SessionID)
				if !ok {
					writeError(w, http.StatusBadRequest, "the selected chat no longer exists", "session_id")
					return
				}
				if session.IsRunning() {
					state := s.updater.State()
					updater.RecordStall(s.roots.Data, state.CurrentVersion, state.Version, "run_in_progress")
					writeError(w, http.StatusConflict, "finish or stop the run first", "session_id")
					return
				}
			}
			path, err := s.updater.Install(ctx, body.SessionID)
			if err != nil {
				writeError(w, http.StatusBadGateway, s.operationFailure("request", "Update", "install", err), "update")
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "path": path, "update": s.updater.State()})
		default:
			writeError(w, http.StatusBadRequest, "action must be check or install", "action")
		}
	default:
		method(w)
	}
}

// Startup opens the telemetry sink before publishing a retained install outcome.
func (s *Server) StartUpdater() {
	if s.updater != nil {
		s.updater.Start(context.Background())
	}
}
