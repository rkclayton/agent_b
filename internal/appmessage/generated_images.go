package appmessage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

const GeneratedImageCapability = "chat.generated-image/1"

type GeneratedImageRequest struct {
	SessionID string `json:"session_id"`
	RunID     string `json:"run_id"`
	OutputID  string `json:"output_id"`
	Variant   string `json:"variant"`
	Offset    *int64 `json:"offset,omitempty"`
}

type GeneratedImages struct {
	Capability string           `json:"capability"`
	CallID     string           `json:"call_id"`
	Turn       int              `json:"turn"`
	Images     []GeneratedImage `json:"images"`
}

type GeneratedImage struct {
	ID     string `json:"output_id"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func (image GeneratedImage) Valid() bool {
	if image.Name == "" || len(image.Name) > 255 || path.Base(image.Name) != image.Name ||
		strings.ContainsAny(image.Name, "\\:\x00\r\n") || image.Name == "." || image.Name == ".." ||
		image.Width <= 0 || image.Height <= 0 || image.Bytes <= 0 || len(image.SHA256) != 2*sha256.Size {
		return false
	}
	if _, err := hex.DecodeString(image.SHA256); err != nil {
		return false
	}
	switch image.MIME {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/svg+xml":
		return true
	}
	return false
}

// GeneratedImageID binds the exact byte revision to the originating pairing.
// The ID is opaque and contains neither the pairing identity nor the path.
func GeneratedImageID(pairing, chat, run, call string, image GeneratedImage) string {
	binding, _ := json.Marshal([]string{GeneratedImageCapability, pairing, chat, run, call, image.Name, image.SHA256})
	return fmt.Sprintf("%x", sha256.Sum256(binding))
}
