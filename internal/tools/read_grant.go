package tools

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"harness/internal/credential"
)

// Item 347: a helper may be given one read-only service: a registered HTTP
// service by name, or an https origin whose saved key (if any) is attached
// as for any direct call. Only GET and HEAD on that destination run; connector
// changes, MCP services and redirects elsewhere are refused.

// ValidateReadGrant checks a requested grant before any helper model call and
// returns its normal form and a short label for the activity row.
func (c *CallService) ValidateReadGrant(value string) (grant, label string, err error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", errors.New("read_service is empty")
	}
	if service, ok := c.service(value); ok {
		if service.Kind == "mcp" {
			return "", "", fmt.Errorf("read_service %q is an MCP service; a helper can be given only an HTTP service or an https origin to read", value)
		}
		if !methodAllowed("GET", service.AllowedMethods) && !methodAllowed("HEAD", service.AllowedMethods) {
			return "", "", fmt.Errorf("read_service %q does not allow GET or HEAD, so a read-only helper could not use it", value)
		}
		return value, value, nil
	}
	target, err := url.Parse(value)
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil || (target.Path != "" && target.Path != "/") || target.RawQuery != "" || target.Fragment != "" {
		return "", "", fmt.Errorf("read_service must be a registered HTTP service's name or an https origin such as https://api.example.org, not %q", value)
	}
	origin := credential.OriginOf(target)
	return origin, target.Host, nil
}

func (c *CallService) checkReadGrant(grant string, args map[string]any) error {
	if _, present, _ := ParseConnectorChange(args); present {
		return errors.New("refused: a read-only helper cannot add, change or remove connectors")
	}
	name, _ := args["service"].(string)
	name = strings.TrimSpace(name)
	// counting a retained result reaches nothing outside the chat (item 35u)
	if _, counting := args["aggregate"]; counting && name == "" {
		return nil
	}
	if _, registered := c.service(grant); registered {
		if name != grant {
			return fmt.Errorf("refused: this helper may only read the service %s", grant)
		}
		return nil
	}
	target, err := url.Parse(name)
	if err != nil || credential.OriginOf(target) != grant {
		return fmt.Errorf("refused: this helper may only read %s", grant)
	}
	return nil
}

// ReadGrantSchema is call_service as a granted helper sees it: one destination,
// read methods, no connector proposals and no list of stored bindings.
func ReadGrantSchema(grant string) (string, map[string]any) {
	description := fmt.Sprintf("Read %s with GET or HEAD. Nothing else is reachable through this tool. For many targets or pages send reads (one call, a coverage receipt); to count rows send aggregate on a retained result instead of counting by hand.", grant)
	return description, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"service": map[string]any{"type": "string", "description": "Exactly " + grant + " (an https URL on that origin also works)"},
			"method":  map[string]any{"type": "string", "enum": []string{"GET", "HEAD"}, "description": "GET for the response body or HEAD for headers."},
			"path":    map[string]any{"type": "string", "description": "Path relative to the service"},
			"query":   map[string]any{"type": "object", "description": "Query parameters", "additionalProperties": true},
			"offset":  map[string]any{"type": "integer", "description": "One-based response-body byte offset for a repeated request", "default": 1},
			"limit":   map[string]any{"type": "integer", "description": "Maximum response-body bytes"},
			// item 35u: the batch read and the exact count, as the parent has them
			"reads":     readsSchema,
			"aggregate": aggregateSchema,
		},
		"required": []string{},
	}
}
