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
	backend, ok := defaultImageBackend(cfg)
	if !ok {
		writeError(w, http.StatusConflict, "no image model or ComfyUI workflow is configured", "images")
		return
	}
	started := time.Now()
	var detail string
	results, err := tools.GeneratePictures(r.Context(), cfg, backend,
		llm.ImageRequest{Prompt: "a small blue circle on a white background", Count: 1},
		s.ConfigSnapshot, s.RecordImageSample, &detail)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error(), "images")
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

func defaultImageBackend(cfg config.Config) (tools.ImageBackend, bool) {
	chat := ""
	if connection, ok := cfg.AgentConnection(cfg.DefaultAgentID(), "b"); ok {
		chat = connection.ID
	}
	return tools.ResolveImageBackend(cfg, chat)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.cfg
	backend, ok := defaultImageBackend(next)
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
