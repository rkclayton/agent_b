package config

import (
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

// ResolveImageBackend picks, in order: the provider chosen in Models (ComfyUI or
// a named connection); the chat's own connection when it makes pictures; then
// any configured connection that makes pictures, a local one first. Vision (a
// model that reads pictures) is not generation and never counts.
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
	var remote *Connection
	for index := range cfg.Connections {
		connection := &cfg.Connections[index]
		if !connection.Capabilities.Images {
			continue
		}
		if localAddress(connection.BaseURL) {
			return ImageBackend{Kind: "model", Connection: connection, Edit: true, Source: "configured"}, true
		}
		if remote == nil {
			remote = connection
		}
	}
	if remote != nil {
		return ImageBackend{Kind: "model", Connection: remote, Edit: true, Source: "configured"}, true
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
