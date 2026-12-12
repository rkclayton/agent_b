package web

import (
	"net/http"
	"time"

	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/llm"
	"harness/internal/tools"
)

// imageTest is the image routing's Test (item 345): one small picture through the
// same resolver the image tool uses, for the default agent's model; nothing is
// saved to a chat. It answers where the picture was made and its size.
func (s *Server) imageTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "the image test is a POST", "method")
		return
	}
	cfg := s.ConfigSnapshot()
	selection := s.imageSelection(cfg, r)
	decision := selection.decision
	if !decision.Enabled {
		writeError(w, http.StatusConflict, "Image is off for this agent", "images")
		return
	}
	if !decision.HasProvider {
		writeError(w, http.StatusConflict, "No image provider is available to test", "images")
		return
	}
	backend := decision.Provider
	started := time.Now()
	var detail string
	results, err := tools.GeneratePictures(r.Context(), cfg, backend,
		llm.ImageRequest{Prompt: "a small blue circle on a white background", Count: 1},
		s.ConfigSnapshot, s.RecordImageSample, &s.imageHealth, &detail)
	if err != nil {
		writeError(w, http.StatusBadGateway, tools.ImageTestError(err), "images")
		return
	}
	size := 0
	for _, result := range results {
		size += len(result.Data)
	}
	where := backend.Kind
	if backend.Connection != nil {
		where = backend.Connection.Label
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": size > 0, "kind": backend.Kind, "source": backend.Source, "where": where, "edit": backend.Edit, "bytes": size, "ms": time.Since(started).Milliseconds(), "timing": detail})
}

func (s *Server) ImageHealth() *tools.ImageHealth { return &s.imageHealth }

type imageSelection struct {
	decision     config.ImageDecision
	connectionID string
	agent        string
	override     bool
}

func (s *Server) imageSelection(cfg config.Config, r *http.Request) imageSelection {
	query := r.URL.Query()
	agentID := query.Get("agent")
	if agentID == "" {
		agentID = cfg.DefaultAgentID()
	}
	selection := imageSelection{}
	if agent, ok := cfg.Agent(agentID); ok {
		selection.agent = agent.Name
	}
	if connection, ok := cfg.AgentConnection(agentID, "b"); ok {
		selection.connectionID = connection.ID
	}
	if s.registry != nil {
		if item, ok := s.registry.Get(query.Get("session")); ok {
			owner, connection, override, _ := item.ImageScope()
			if owner == agentID && override {
				selection.connectionID, selection.override = connection, true
			}
		}
	}
	selection.decision = config.DecideImage(cfg, cfg.AgentImageEnabled(agentID, false), selection.connectionID)
	return selection
}

func (s *Server) imageReadiness(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	cfg := s.ConfigSnapshot()
	selection := s.imageSelection(cfg, r)
	report := struct {
		tools.ImageReadiness
		Agent        string `json:"agent,omitempty"`
		Model        string `json:"model,omitempty"`
		ChatOverride bool   `json:"chat_override"`
	}{ImageReadiness: s.imageHealth.Status(cfg, selection.decision), Agent: selection.agent, ChatOverride: selection.override}
	if backend := selection.decision.Provider; backend.Connection != nil {
		report.Model = cfg.Images.Model
		if report.Model == "" {
			report.Model = backend.Connection.Model
		}
	}
	writeJSON(w, http.StatusOK, report)
}

func imagePolicy(cfg config.Config, backend tools.ImageBackend) (tools.ImagePolicy, error) {
	var workflow map[string]any
	if backend.Kind == "comfyui" {
		var err error
		workflow, err = tools.LoadComfyWorkflow(cfg.Images.ComfyUI.Workflow)
		if err != nil {
			return tools.ImagePolicy{}, err
		}
	}
	return tools.ResolveImagePolicy(cfg, backend, workflow), nil
}

func (s *Server) imageTiming(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Action    string `json:"action"`
		TimeoutMS int64  `json:"timeout_ms"`
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if !decode(w, r, &request) {
			return
		}
		if request.Action != "learn" && (request.Action != "manual" || request.TimeoutMS <= 0 || request.TimeoutMS > config.MaxImageTimeoutMS) {
			writeError(w, http.StatusBadRequest, "Enter an image timeout from 0.001 to 86400 seconds", "images")
			return
		}
	default:
		method(w)
		return
	}
	selection := s.imageSelection(s.ConfigSnapshot(), r)
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.cfg
	backend, ok := tools.ResolveImageBackend(next, selection.connectionID)
	if !ok {
		writeError(w, http.StatusConflict, "No image provider configured", "images")
		return
	}
	policy, err := imagePolicy(next, backend)
	if err != nil {
		writeError(w, http.StatusBadRequest, "The configured workflow could not be read", "images")
		return
	}
	if r.Method == http.MethodPost {
		timing := config.ImageTiming{Route: policy.Route, Series: policy.Series}
		if request.Action == "learn" {
			timing.Series = max(time.Now().UnixMilli(), policy.Series+1)
		} else {
			timing.ManualMS = request.TimeoutMS
		}
		if !next.Images.SetTiming(timing) {
			writeError(w, http.StatusConflict, "The image timing store is full", "images")
			return
		}
		if err := s.saveMachineConfig(next); err != nil {
			writeError(w, http.StatusInternalServerError, "The image timing could not be saved", "images")
			return
		}
		*s.cfg = next
		policy.TimeoutMS = timing.ManualMS
		policy.Series = timing.Series
		policy.Learning = request.Action == "learn"
		policy.Samples, policy.AverageMS = 0, 0
	}
	writeJSON(w, http.StatusOK, policy)
}

func (s *Server) RecordImageSample(policy tools.ImagePolicy, elapsedNS int64) (tools.ImagePolicy, error) {
	s.mu.Lock()
	next := *s.cfg
	timing := next.Images.TimingFor(policy.Route)
	if !policy.Learning || timing.Route != policy.Route || timing.ManualMS != 0 || timing.Series != policy.Series || timing.Count < 0 || timing.Count >= len(timing.Samples) {
		s.mu.Unlock()
		return tools.ImagePolicy{}, nil
	}
	timing.Samples[timing.Count] = elapsedNS
	timing.Count++
	next.Images.SetTiming(timing)
	if err := s.saveMachineConfig(next); err != nil {
		s.mu.Unlock()
		return tools.ImagePolicy{}, err
	}
	*s.cfg = next
	s.mu.Unlock()
	s.bus.Publish(events.New(events.ConfigChanged, "", "", map[string]any{"config": s.ConfigSnapshot().Masked()}))
	policy.Samples = timing.Count
	return policy, nil
}
