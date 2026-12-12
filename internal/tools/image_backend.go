package tools

import (
	"encoding/json"
	"errors"
	"io"
	"os"

	"harness/internal/config"
)

// ImageBackend and ResolveImageBackend are config's (item 345), named here for
// the image tool and the run that offers it.
type ImageBackend = config.ImageBackend

func ResolveImageBackend(cfg config.Config, chatConnectionID string) (ImageBackend, bool) {
	return config.ResolveImageBackend(cfg, chatConnectionID)
}

// LoadComfyWorkflow reads the API-format workflow file named in the image routing.
func LoadComfyWorkflow(path string) (map[string]any, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const workflowLimit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, workflowLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > workflowLimit {
		return nil, errors.New("the image workflow exceeds 4 MiB")
	}
	var workflow map[string]any
	return workflow, json.Unmarshal(raw, &workflow)
}

func configuredComfyWorkflow(cfg config.Config) (map[string]any, error) {
	workflow, err := LoadComfyWorkflow(cfg.Images.ComfyUI.Workflow)
	if err != nil {
		return nil, err
	}
	comfy := cfg.Images.ComfyUI
	for _, node := range []string{comfy.PromptNode, comfy.OutputNode, comfy.ImageNode} {
		if node == "" {
			continue
		}
		if _, ok := workflow[node].(map[string]any); !ok {
			return nil, errors.New("an image workflow node is missing")
		}
	}
	return workflow, nil
}
