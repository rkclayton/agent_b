package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"harness/internal/agent"
	"harness/internal/capture"
	"harness/internal/capturing"
	"harness/internal/config"
	"harness/internal/skills"
)

// captureDeps is where capture handling finds the rest of the server, read at each call.
func (s *Server) captureDeps() capturing.Deps {
	operatorRoot := ""
	if s.operatorFiles != nil {
		operatorRoot = s.operatorFiles.Root()
	}
	return capturing.Deps{
		Profile: s.profileRoot(), Protected: []string{s.profileRoot(), s.roots.Data, s.roots.Application},
		Lock: &s.agentChangeMu, Offers: s.captureOffers, Bus: s.bus, Scheduler: s.scheduler, Registry: s.registry,
		Kinds: s.captureKinds, RouteModel: s.captureRouteModel, RouteService: s.captureService, OperatorRoot: operatorRoot,
		DefaultAgent: func() string { return s.ConfigSnapshot().DefaultAgentID() },
		RunDone:      s.captureRunDone,
		Send: func(device string, record capture.Record, chat, instruction string) (agent.SubmitResult, bool) {
			var response appResponseUnit
			var submission agent.SubmitResult
			answer, accepted := s.sendCapture(device, appRequestUnit{ID: record.ID}, record, chat, instruction)
			ok := accepted && json.Unmarshal(answer, &response) == nil && json.Unmarshal(response.Body, &submission) == nil
			return submission, ok
		},
	}
}

func (s *Server) SetCaptureService(service capturing.RouteService) { s.captureService = service }

func (s *Server) captureKindService(skill *skills.Skill) {
	kind := skill.CaptureKind
	if kind == nil || !skill.Valid || kind.Destination.Kind != "api" {
		return
	}
	name := kind.Destination.Service
	if s.captureService != nil {
		if info, ok := s.captureService.CaptureService(name); ok {
			skill.CaptureHost = info.Host
			return
		}
	}
	skill.Valid, skill.Enabled = false, false
	skill.Reason = "Set up " + name + " in Settings to send to this service."
}

func (s *Server) captureRouteModel() *config.Connection {
	cfg := s.ConfigSnapshot()
	connection, _ := cfg.AgentConnection(cfg.DefaultAgentID(), "b")
	return connection
}

func (s *Server) captureKinds() []skills.Skill {
	cfg := s.ConfigSnapshot()
	if cfg.AgentSkillsDisabled(cfg.DefaultAgentID()) {
		return nil
	}
	list, _ := s.skillCatalog(cfg.DefaultAgentID())
	counts := map[string]int{}
	for i := range list {
		s.captureKindService(&list[i])
		skill := list[i]
		if skill.CaptureKind != nil && skill.Enabled && skill.Valid {
			counts[strings.ToLower(skill.CaptureKind.Name)]++
		}
	}
	kinds := make([]skills.Skill, 0, len(counts))
	for _, skill := range list {
		if skill.CaptureKind != nil && skill.Enabled && skill.Valid && counts[strings.ToLower(skill.CaptureKind.Name)] == 1 {
			kinds = append(kinds, skill)
		}
	}
	return kinds
}

func (s *Server) sendCaptureDuplicate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var asked struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&asked) != nil || !capture.ValidID(asked.ID) {
		writeError(w, 400, "invalid capture id", "capture")
		return
	}
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	if err := s.captures.ApproveRoute(s.captureRoot(), asked.ID, time.Now()); err != nil {
		writeError(w, 409, "this capture could not be queued again", "capture")
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

// StartCaptureWatch starts taking files from the capture flows' watched folders.
func (s *Server) StartCaptureWatch() { s.captures.StartWatch() }

// captureRunDone is a capture run's result line when its chat's last run ended done.
func (s *Server) captureRunDone(chat, run string) (string, bool) {
	if s.projector == nil {
		return "", false
	}
	row, found := s.projector.CurrentChat(chat, false)
	if !found || row.Run.LastRunID != run || row.Run.LastStopReason != "done" {
		return "", false
	}
	if view, _, ok := s.openProjectedChat(chat); ok {
		for index := len(view.Chat) - 1; index >= 0; index-- {
			entry := view.Chat[index]
			if entry.RunID == run && entry.Type == "agent" && entry.Done {
				if line := capturing.ResultLine(entry.Text); line != "" {
					return line, true
				}
			}
		}
	}
	return "Capture finished.", true
}

func (s *Server) captureOffers() []skills.Skill {
	cfg := s.ConfigSnapshot()
	if cfg.AgentSkillsDisabled(cfg.DefaultAgentID()) {
		return nil
	}
	catalog, _ := s.skillCatalog(cfg.DefaultAgentID())
	counts := map[string]int{}
	for _, skill := range catalog {
		if skill.Enabled && skill.Capture != nil && skill.Name == filepath.Base(filepath.Dir(skill.Path)) {
			counts[strings.ToLower(skill.Capture.Name)]++
		}
	}
	offers := make([]skills.Skill, 0, min(64, len(counts)))
	for _, skill := range catalog {
		if skill.Enabled && skill.Capture != nil && skill.Name == filepath.Base(filepath.Dir(skill.Path)) && counts[strings.ToLower(skill.Capture.Name)] == 1 {
			offers = append(offers, skill)
			if len(offers) == 64 {
				break
			}
		}
	}
	return offers
}

func (s *Server) captureJobRequest(device string, req appRequestUnit) []byte {
	s.agentChangeMu.Lock()
	defer s.agentChangeMu.Unlock()
	if req.Route == "capture.flows" {
		if !decodePhoneFields(req.Body, &struct{}{}) {
			return s.appProblem(req.ID, 400, "invalid capture flow request")
		}
		options := []skills.CaptureFlow{}
		for _, skill := range s.captureOffers() {
			options = append(options, *skill.Capture)
		}
		return s.appResponse(req.ID, 200, map[string]any{"flows": options})
	}
	var asked struct {
		ID string `json:"id"`
	}
	if !decodePhoneFields(req.Body, &asked) || !capture.ValidID(asked.ID) {
		return s.appProblem(req.ID, 400, "invalid capture id")
	}
	return responseUnit(req.ID)(s.captures.JobStatus(device, asked.ID))
}
