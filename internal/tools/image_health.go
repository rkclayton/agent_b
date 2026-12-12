package tools

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"

	"harness/internal/config"
	"harness/internal/llm"
)

type imageProviderFailure struct {
	error
	reason    string
	fallback  bool
	uncertain bool
}

func (e imageProviderFailure) Unwrap() error { return e.error }

func (e imageProviderFailure) Error() string {
	message := e.error.Error()
	if e.uncertain {
		message += " · remote outcome unknown"
	}
	return message
}

func ImageTestError(err error) string {
	var failure imageProviderFailure
	if errors.As(err, &failure) {
		word := map[string]string{
			"denied": "Provider denied the request", "unsupported": "Provider does not offer this operation",
			"timeout": "Provider request timed out", "unreachable": "Provider is unreachable",
			"invalid_workflow": "ComfyUI workflow is invalid", "provider_failure": "Provider could not complete the request",
		}[failure.reason]
		if failure.uncertain {
			word += " · remote outcome unknown"
		}
		return word
	}
	if errors.Is(err, context.Canceled) {
		return "Image test cancelled"
	}
	return "The image test could not finish"
}

func imageProviderError(err error) imageProviderFailure {
	failure := imageProviderFailure{error: imageCallError(err), reason: "provider_failure", uncertain: true}
	var op *net.OpError
	var status *llm.ImageHTTPError
	var workflow *llm.ComfyValidationError
	var network net.Error
	switch {
	case errors.As(err, &status):
		switch status.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			failure.reason, failure.uncertain = "denied", false
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			failure.reason, failure.fallback, failure.uncertain = "unsupported", true, false
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			failure.reason = "timeout"
		default:
			failure.uncertain = status.Status >= 500
		}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		failure.reason = "timeout"
	case errors.As(err, &op) && op.Op == "dial":
		failure.reason, failure.fallback, failure.uncertain = "unreachable", true, false
	case errors.As(err, &workflow):
		failure.reason, failure.uncertain = "invalid_workflow", false
	}
	return failure
}

type imageObservation struct {
	serial   uint64
	reason   string
	fallback bool
}

// ImageHealth is the last observed result on each route and operation. It does
// not contact the provider.
type ImageHealth struct {
	mu     sync.Mutex
	serial atomic.Uint64
	routes map[string]imageObservation
}

type ImageReadiness struct {
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Source    string `json:"source,omitempty"`
	Edit      bool   `json:"edit"`
	EditState string `json:"edit_state,omitempty"`
	CanTest   bool   `json:"can_test"`
	Automatic bool   `json:"automatic"`
}

func imageHealthKey(cfg config.Config, backend ImageBackend, workflow map[string]any) string {
	route := ResolveImagePolicy(cfg, backend, workflow).Route
	if backend.Connection == nil {
		return route
	}
	return route + fmt.Sprintf("/%x", sha256.Sum256([]byte(backend.Connection.Credential)))
}

func (h *ImageHealth) observe(key string, serial uint64, err error) {
	if h == nil || errors.Is(err, context.Canceled) {
		return
	}
	value := imageObservation{serial: serial}
	if err != nil {
		var failure imageProviderFailure
		if errors.As(err, &failure) {
			value.reason, value.fallback = failure.reason, failure.fallback
		} else {
			value.reason = "provider_failure"
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.routes == nil {
		h.routes = make(map[string]imageObservation)
	}
	if previous := h.routes[key]; previous.serial > serial {
		return
	}
	if _, found := h.routes[key]; !found && len(h.routes) >= config.MaxImageTimings {
		var oldest string
		stamp := serial
		for route, observation := range h.routes {
			if oldest == "" || observation.serial < stamp {
				oldest, stamp = route, observation.serial
			}
		}
		delete(h.routes, oldest)
	}
	h.routes[key] = value
}

func (h *ImageHealth) Status(cfg config.Config, decision config.ImageDecision) ImageReadiness {
	state := ImageReadiness{State: "off", Automatic: decision.Illustration}
	if !decision.Enabled {
		return state
	}
	if !decision.HasProvider {
		if decision.Illustration {
			state.State, state.Reason, state.Edit = "illustration", "no_provider", true
		} else {
			state.State, state.Reason = "unavailable", "provider_not_configured"
		}
		return state
	}
	backend := decision.Provider
	state.CanTest, state.Edit, state.Source = true, backend.Edit, backend.Source
	state.Provider = "ComfyUI"
	var workflow map[string]any
	if backend.Kind == "comfyui" {
		var err error
		if workflow, err = configuredComfyWorkflow(cfg); err != nil {
			state.State, state.Reason = "unavailable", "invalid_workflow"
			return state
		}
	} else {
		state.Provider = backend.Connection.Label
	}
	key := imageHealthKey(cfg, backend, workflow)
	h.mu.Lock()
	generation, edit := h.routes[key+"/generate"], h.routes[key+"/edit"]
	h.mu.Unlock()
	switch {
	case generation.serial == 0:
		state.State = "untested"
	case generation.reason == "":
		state.State = "ready"
	case generation.fallback && decision.Illustration:
		state.State, state.Edit = "illustration", true
	default:
		state.State = "unavailable"
	}
	state.Reason = generation.reason
	if backend.Edit && backend.Kind == "model" {
		switch {
		case edit.serial == 0:
			state.EditState = "untested"
		case edit.reason == "":
			state.EditState = "ready"
		default:
			state.EditState = edit.reason
		}
	}
	return state
}
