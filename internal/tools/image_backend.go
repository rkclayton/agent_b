package tools

import (
	"encoding/json"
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
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var workflow map[string]any
	return workflow, json.Unmarshal(raw, &workflow)
}
