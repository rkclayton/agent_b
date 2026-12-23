package config

import (
	"harness/internal/hostplatform"
	"math"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
)

const MaxImageTimings = 128
const MaxImageTimeoutMS = int64(24 * time.Hour / time.Millisecond)
const maxImageSampleNS = math.MaxInt64 / 56

func (images Images) TimingFor(route string) ImageTiming {
	for _, entry := range images.Timings {
		if entry.Route == route {
			return entry
		}
	}
	return ImageTiming{}
}

func (images *Images) SetTiming(entry ImageTiming) bool {
	index := slices.IndexFunc(images.Timings, func(old ImageTiming) bool { return old.Route == entry.Route })
	if index >= 0 {
		images.Timings = slices.Clone(images.Timings)
		images.Timings[index] = entry
		return true
	}
	if len(images.Timings) >= MaxImageTimings {
		return false
	}
	images.Timings = append(slices.Clone(images.Timings), entry)
	return true
}

// ImageBackend is where a picture request goes (item 345): the one answer used
// both to offer the image tool to the model and to run it.
type ImageBackend struct {
	Kind       string // "comfyui" or "model"
	Connection *Connection
	Edit       bool // the backend can change a given picture
	Source     string
}

type ImageDecision struct {
	Enabled      bool
	Provider     ImageBackend
	HasProvider  bool
	Illustration bool
}

func DecideImage(cfg Config, enabled bool, chatConnectionID string) ImageDecision {
	if !enabled {
		return ImageDecision{}
	}
	backend, found := ResolveImageBackend(cfg, chatConnectionID)
	automatic := strings.TrimSpace(cfg.Images.Provider) == "" && strings.TrimSpace(cfg.Images.Connection) == ""
	return ImageDecision{Enabled: true, Provider: backend, HasProvider: found, Illustration: automatic}
}

func (d ImageDecision) Description() string {
	if !d.Enabled {
		return "The image tool is off."
	}
	if !d.HasProvider && d.Illustration {
		if !hostplatform.SVGRenderingAvailable() {
			return "Use image edits to mark up raster images already in the chat. Set an image provider to generate pictures on this host."
		}
		return "For offline SVG illustrations, draw the picture yourself and pass its SVG to image. The tool saves SVG and PNG. Use ab-icon for diagram symbols and edits for raster images already in the chat."
	}
	if !d.HasProvider {
		return "The image tool is enabled. Its selected provider is unavailable; choose Automatic for offline illustration."
	}
	text := "The image tool generates through the selected provider."
	if d.Provider.Kind == "comfyui" && d.Provider.Edit {
		text += " The workflow has an image input for edits."
	} else if d.Provider.Kind == "comfyui" {
		text += " The workflow generates pictures and has no image input for edits."
	} else {
		text += " It submits edits to that provider; edit support depends on the provider."
	}
	if d.Illustration && hostplatform.SVGRenderingAvailable() {
		text += " Automatic can render the model's SVG when no suitable provider is available."
	}
	return text
}

func (c Config) AgentImageEnabled(id string, fallback bool) bool {
	if id == "" {
		return fallback
	}
	if agent, ok := c.Agent(id); ok {
		return slices.Contains(agent.Toolset, "image")
	}
	return fallback
}

// ResolveImageBackend picks, in order: the provider chosen in Models (ComfyUI or
// a named connection); the chat's own connection when it makes pictures; then
// another configured local connection that makes pictures. An unrelated
// external connection must be chosen explicitly. Vision does not count.
func ResolveImageBackend(cfg Config, chatConnectionID string) (ImageBackend, bool) {
	if strings.EqualFold(strings.TrimSpace(cfg.Images.Provider), "comfyui") {
		comfy := cfg.Images.ComfyUI
		if strings.TrimSpace(comfy.URL) == "" || strings.TrimSpace(comfy.Workflow) == "" || comfy.PromptNode == "" || comfy.OutputNode == "" {
			return ImageBackend{}, false
		}
		return ImageBackend{Kind: "comfyui", Edit: comfy.ImageNode != "", Source: "chosen"}, true
	}
	if id := strings.TrimSpace(cfg.Images.Connection); id != "" {
		if connection := findConnection(cfg.Connections, id); connection != nil {
			return ImageBackend{Kind: "model", Connection: connection, Edit: true, Source: "chosen"}, true
		}
		return ImageBackend{}, false
	}
	if connection := findConnection(cfg.Connections, chatConnectionID); connection != nil && connection.Capabilities.Images {
		return ImageBackend{Kind: "model", Connection: connection, Edit: true, Source: "chat"}, true
	}
	for index := range cfg.Connections {
		connection := &cfg.Connections[index]
		if !connection.Capabilities.Images {
			continue
		}
		if localAddress(connection.BaseURL) {
			return ImageBackend{Kind: "model", Connection: connection, Edit: true, Source: "configured"}, true
		}
	}
	return ImageBackend{}, false
}

// localAddress is a loopback or private-network host.
func localAddress(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func findConnection(connections []Connection, id string) *Connection {
	for index := range connections {
		if connections[index].ID == id {
			return &connections[index]
		}
	}
	return nil
}
