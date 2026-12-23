package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// checkBodyLimit is the most of a check's reply handed to the run; a longer one says so.
const checkBodyLimit = 32 << 10

// ServiceReads is what a saved service offers a scheduled job's check (item 3dd): its read
// operations, or a path to type when it has no imported document.
type ServiceReads struct {
	Service    string   `json:"service"`
	Operations []string `json:"operations,omitempty"`
	Path       bool     `json:"path,omitempty"`
}

// CheckOptions lists the saved services a check can read. A service that asks before every
// call is left out: nobody is there to answer.
func (c *CallService) CheckOptions() []ServiceReads {
	c.mu.Lock()
	names := make([]string, 0, len(c.services))
	for name := range c.services {
		names = append(names, name)
	}
	c.mu.Unlock()
	sort.Strings(names)
	options := []ServiceReads{}
	for _, name := range names {
		service, ok := c.service(name)
		if !ok || service.Kind == "mcp" || service.RequireConfirmation || !methodAllowed(http.MethodGet, service.AllowedMethods) {
			continue
		}
		if service.OpenAPI == nil {
			options = append(options, ServiceReads{Service: name, Path: true})
			continue
		}
		operations, err := c.enabledOperations(name, service)
		if err != nil {
			continue
		}
		reads := ServiceReads{Service: name}
		for _, operation := range operations {
			if _, _, _, err := operation.Fill(map[string]any{}); err == nil && strings.EqualFold(operation.Method, http.MethodGet) {
				reads.Operations = append(reads.Operations, operation.ID)
			}
		}
		if len(reads.Operations) > 0 {
			options = append(options, reads)
		}
	}
	return options
}

// CheckArguments is the one read a check makes, as call_service arguments.
func (c *CallService) CheckArguments(name, operation string) (map[string]any, error) {
	for _, option := range c.CheckOptions() {
		if option.Service != name {
			continue
		}
		if option.Path {
			return map[string]any{"service": name, "method": http.MethodGet, "path": operation}, nil
		}
		if containsString(option.Operations, operation) {
			return map[string]any{"service": name, "operation": operation}, nil
		}
		return nil, fmt.Errorf("%s offers no read called %s", name, operation)
	}
	return nil, fmt.Errorf("%s is not a saved service that can be read without asking", name)
}

// CheckService makes a scheduled job's check: one GET of a saved service, no model. body is
// empty when the service answered that there is nothing (204, or 200 without a body).
func (c *CallService) CheckService(ctx context.Context, name, operation string) (body string, err error) {
	args, err := c.CheckArguments(name, operation)
	if err != nil {
		return "", err
	}
	args["limit"] = checkBodyLimit
	detail := c.CallDetailed(ctx, nil, args)
	status, answered := detail.Metadata["status"].(int)
	if !answered {
		if reason, ok := detail.Metadata["service_error"].(string); ok {
			return "", errors.New(reason)
		}
		if detail.Err != nil {
			return "", detail.Err
		}
		return "", errors.New("no answer")
	}
	if status == http.StatusNoContent {
		return "", nil
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", status)
	}
	if detail.Err != nil {
		return "", detail.Err
	}
	var reply struct {
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal([]byte(detail.Content), &reply); err != nil {
		return "", errors.New("the reply could not be read")
	}
	body = string(reply.Body)
	var text string
	if json.Unmarshal(reply.Body, &text) == nil {
		body = text
	}
	if more, _ := detail.Metadata["more"].(bool); more {
		body += fmt.Sprintf("\n[The reply is longer: its first %d bytes are above.]", checkBodyLimit)
	}
	return body, nil
}
