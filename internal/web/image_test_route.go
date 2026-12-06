package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"harness/internal/config"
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
	chat := ""
	if connection, ok := cfg.AgentConnection(cfg.DefaultAgentID(), "b"); ok {
		chat = connection.ID
	}
	backend, ok := tools.ResolveImageBackend(cfg, chat)
	if !ok {
		writeError(w, http.StatusConflict, "no image model or ComfyUI workflow is configured", "images")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	started := time.Now()
	results, err := makeTestPicture(ctx, cfg, backend)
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": size > 0, "kind": backend.Kind, "source": backend.Source, "where": where, "edit": backend.Edit, "bytes": size, "ms": time.Since(started).Milliseconds()})
}

func makeTestPicture(ctx context.Context, cfg config.Config, backend tools.ImageBackend) ([]llm.ImageResult, error) {
	const prompt = "a small blue circle on a white background"
	if backend.Kind == "comfyui" {
		workflow, err := tools.LoadComfyWorkflow(cfg.Images.ComfyUI.Workflow)
		if err != nil {
			return nil, err
		}
		comfy := cfg.Images.ComfyUI
		return llm.ComfyImages(ctx, llm.ComfyRequest{BaseURL: comfy.URL, Workflow: workflow, PromptNode: comfy.PromptNode, PromptField: comfy.PromptField, OutputNode: comfy.OutputNode, Prompt: prompt, Count: 1})
	}
	return llm.New(backend.Connection).Images(ctx, llm.ImageRequest{Prompt: prompt, Model: strings.TrimSpace(cfg.Images.Model), Count: 1})
}
