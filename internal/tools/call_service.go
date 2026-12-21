package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/credential"
	mcpproto "harness/internal/mcp"
	"harness/internal/session"
)

var serviceRequestHeaders = map[string]bool{
	"Accept":          true,
	"Content-Type":    true,
	"Idempotency-Key": true,
	"If-Match":        true,
	"If-None-Match":   true,
}

var serviceResponseHeaders = []string{
	"Content-Type", "ETag", "Last-Modified", "Retry-After", "X-Request-Id",
}

type cachedServiceCredential struct {
	authorization string
	token         string
	headers       http.Header
	validUntil    time.Time
}
type mcpServiceSession struct {
	client   *mcpproto.Client
	lastUsed time.Time
	done     <-chan struct{}
}

type CallService struct {
	mu       sync.Mutex
	services map[string]config.Service
	cache    map[string]cachedServiceCredential
	now      func() time.Time
	listener string
	change   func(ConnectorChange) error
	// the named-credential store, and a client a test can hand in so an
	// https stub can be reached without loosening anything in the product path.
	vault      *credential.Vault
	testClient *http.Client
	providers  map[string]TokenProvider
	mcpClients map[string]*mcpServiceSession
	shell      *Shell
	mcpStop    chan struct{}
	mcpOnce    sync.Once
	batches    serviceBatchState // item 348
}

// SetHTTPClientForTest lets a case dial its own TLS stub. Nothing in the product sets it.
func (c *CallService) SetHTTPClientForTest(client *http.Client) {
	c.mu.Lock()
	c.testClient = client
	c.mu.Unlock()
}
func (c *CallService) SetShell(shell *Shell) { c.mu.Lock(); c.shell = shell; c.mu.Unlock() }
func (c *CallService) RunMCPMaintenance() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.closeIdleMCP()
		case <-c.mcpStop:
			return
		}
	}
}

type ConnectorChange struct {
	Operation string
	Name      string
	Service   config.Service
	// Entra is a public-client definition the remote MCP resource published for
	// operator-approved setup. It contains no token or client secret and is never
	// persisted in harness.json; ApplyConnector stores it in the credential vault.
	Entra *credential.EntraDefinition
	// Document is the OpenAPI document this change imported, carried from the approval
	// to the snapshot the server writes. It is never part of the configuration.
	Document []byte
}

func NewCallService(services map[string]config.Service) *CallService {
	tool := &CallService{cache: map[string]cachedServiceCredential{}, providers: map[string]TokenProvider{}, mcpClients: map[string]*mcpServiceSession{}, mcpStop: make(chan struct{}), now: time.Now}
	tool.setServices(services)
	return tool
}

func (*CallService) Name() string { return "call_service" }

func (*CallService) Description() string {
	return "Call a registered service by name with a relative path or its MCP/OpenAPI operation, or pass an absolute HTTP(S) URL as service and omit path. For an unfamiliar system the user named, look up saved credential metadata first. When the user asks, draft a connector add/edit/remove for approval. Never propose a connector unsolicited or ask for a token when an auth helper exists."
}

const connectorDescription = "Connector proposal: operation add, edit, or remove; entry name (remove needs only name), kind mcp or http, url (or command for local MCP), auth none, stored:<name>, entra:<name>, google:<name>, or exec:<argv> ending in token or headers. Stored credentials require HTTPS. HTTP entries require allowed_methods; optional allowed_headers (extra request header names), openapi {document, operations} and published MCP entra {tenant, client_id, scopes}."

// Schema is built from the CONFIGURED CONNECTORS each time it is asked for.
// a connector that has imported a document lists its enabled operations and their
// parameters here, so the model needs no prose note and no second tool. The definition is
// assembled per request (internal/agent/run.go calls Registry.Schemas), so a connector
// approved mid-chat is callable on the next turn; tool order is the registry's and is
// untouched.
func (c *CallService) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"connector":         map[string]any{"type": "object", "description": connectorDescription},
			"operation":         map[string]any{"type": "string", "description": c.operationsDescription()},
			"accept":            map[string]any{"type": "string", "description": "One response content type declared by the chosen imported operation"},
			"params":            map[string]any{"type": "object", "description": "Parameters for operation, by the document's own names", "additionalProperties": true},
			"service":           map[string]any{"type": "string", "description": "Registered service name or absolute HTTP(S) URL"},
			"credential_lookup": map[string]any{"type": "string", "description": "Find SSH aliases and saved credential metadata by system name, or use an empty string or * to list saved metadata. Use this argument alone. Try plain ssh with a matching alias first. Ask the user when multiple matches fit."},
			"list":              map[string]any{"type": "boolean", "description": "MCP services only: list the service's tools"},
			"tool":              map[string]any{"type": "string", "description": "MCP tool name to call or inspect"},
			"arguments":         map[string]any{"type": "object", "description": "Arguments for an MCP tool", "additionalProperties": true},
			"schema":            map[string]any{"type": "boolean", "description": "Return the named MCP tool's input schema instead of calling it"},
			"method":            map[string]any{"type": "string", "description": "HTTP method allowed by the service"},
			"path":              map[string]any{"type": "string", "description": "Relative path or registered service URL. Empty or / means the registered base itself."},
			"query":             map[string]any{"type": "object", "description": "Query parameters", "additionalProperties": true},
			"body":              map[string]any{"description": "JSON request body"},
			"headers":           map[string]any{"type": "object", "description": c.headersDescription(), "additionalProperties": true},
			"offset":            map[string]any{"type": "integer", "description": "One-based response-body byte offset for a repeated request", "default": 1},
			"limit":             map[string]any{"type": "integer", "description": "Maximum response-body bytes, capped by the configured service maximum"},
			"reads":             readsSchema,
			"aggregate":         aggregateSchema,
			"structured_only":   structuredOnlySchema,
		},
	}
}

// aggregateSchema counts retained rows exactly (item 348 check 5).
var aggregateSchema = map[string]any{"type": "object", "description": "Calculate on authorized retained results from read_file, fetch_url or call_service. Send aggregate alone. Inspect paths and schema first, then compute from the retained ID. Use the derived ID for the same figures in prose, charts or exports.", "properties": map[string]any{
	"result_id": map[string]any{"description": "Retained result ID whose rows to count.", "type": "string"},
	"mode":      map[string]any{"type": "string", "enum": []string{"inspect", "compute"}, "description": "Inspect the schema and coverage, optionally paging rows. Compute on all included rows and retain a derived result. Omit for the original count formats."},
	"rows":      map[string]any{"type": "string", "description": "Dotted path to the rows, [] for a list and * for every value of a receipt's results, such as body.items[] or results.*"},
	"select":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Fields to keep when returning individual rows."},
	"filter":    structuredListSchema("{field, op, value}; op eq, ne, lt, lte, gt, gte, present or missing. Multiple filters all apply."),
	"measures":  structuredListSchema("{as, op, field?, other?, ties?, unit_field?, from_unit?, unit?, factor?, offset?, places?}. Operations count, sum, average, min, max, most_common (ties all, first or error), difference and ratio (paired sums). Conversion uses factor and optional offset. Rounding uses places."),
	"sort":      structuredListSchema("{field, desc?}; order by selected field, group or measure."),
	"day":       map[string]any{"type": "string", "description": "Group by the calendar day of this timestamp field; supply timezone."},
	"timezone":  map[string]any{"type": "string", "description": "IANA timezone for day."},
	"offset":    map[string]any{"type": "integer", "description": "Inspect from this one-based row index."},
	"limit":     map[string]any{"type": "integer", "description": "Inspect this many rows, up to 25. Omit to return schema and counts only."},
	"group_by":  map[string]any{"description": "Row fields to count by distinct value; omit for an overall count.", "type": "array", "items": map[string]any{"type": "string"}},
	"repeated":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Fields whose shared values to list, such as target and rule"},
	"window":    map[string]any{"type": "object", "description": "{field, from, to}: rows opened in the window, apart from all rows open at query"},
	"names":     map[string]any{"type": "object", "description": "{id, name?, lookup?: {result_id, rows, id, name}}: names for each distinct id"},
}}

var structuredOnlySchema = map[string]any{"type": "boolean", "description": "Retain bounded JSON in this chat and return its result_id, row paths, schema and coverage without returning all records."}

func structuredListSchema(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}, "description": description}
}

// readsSchema is item 348's keyed batch read.
var readsSchema = map[string]any{"type": "object", "description": "Read many keyed targets of this service in one call (GET only); the result is a coverage receipt with each target's state and data", "properties": map[string]any{
	"path":        map[string]any{"type": "string", "description": "Path with {id}, such as tickets/{id}; or no {id} to read one list to its end with page; or put {id} in a query value instead, such as a day's window {\"from\":\"{id}T00:00:00Z\",\"to\":\"{id}T23:59:59Z\"} with the days as ids"},
	"ids":         map[string]any{"description": "Target identifiers to substitute for {id}; omit when supplied by ids_from.", "type": "array", "items": map[string]any{"type": "string"}},
	"ids_from":    map[string]any{"type": "object", "description": "Take ids from a retained result: {result_id, field} with a dotted field and [] for lists, such as body.items[].id"},
	"query":       map[string]any{"type": "object", "additionalProperties": true, "description": "Query parameters for every target; {id} in a value is replaced by the target's id"},
	"page":        map[string]any{"type": "object", "description": "{param, start, max}: read numbered pages until an empty page; with cursor (the dotted field of a page's body holding the next cursor, such as next_cursor) the cursor is sent in param until a page has none"},
	"concurrency": map[string]any{"description": "Number of simultaneous reads, from one to eight (default four).", "type": "integer", "default": batchDefaultWorkers, "maximum": batchMaxConcurrency},
	"deadline_s":  map[string]any{"description": "Overall read deadline in seconds, up to 300 (default 60).", "type": "integer", "default": 60, "maximum": 300},
	"resume":      map[string]any{"type": "string", "description": "A receipt to continue: completed targets are not read again"},
}}

// The valid shapes of a call, checked in CallDetailed rather than declared as a
// top-level anyOf: a schema-to-grammar converter that reads anyOf before
// properties can steer a constrained model to an empty object (item 343).
const callServiceShapes = `send one of: {"service":"<registered name or https URL>","method":"GET","path":"<relative path>"}; {"service":"<name>","operation":"<operation>"}; {"service":"<MCP name>","list":true} (MCP only); {"service":"<MCP name>","tool":"<tool>","arguments":{}}; {"credential_lookup":"<system name or *>"}; or a connector proposal`

// missingCallFields names what an incomplete call lacked and a minimal call
// that would work, with the registered service names (never a URL or a
// credential) as the safe destinations to choose from.
func (c *CallService) missingCallFields(missing string, hint ...string) error {
	c.mu.Lock()
	names := make([]string, 0, len(c.services))
	for name := range c.services {
		names = append(names, name)
	}
	c.mu.Unlock()
	sort.Strings(names)
	registered := "none registered; use an absolute https URL in service"
	if len(names) > 0 {
		registered = "registered services: " + strings.Join(names, ", ")
	}
	if len(hint) > 0 {
		return fmt.Errorf("%s is required; %s; %s (%s)", missing, hint[0], callServiceShapes, registered)
	}
	return fmt.Errorf("%s is required; %s (%s)", missing, callServiceShapes, registered)
}

func (c *CallService) SetConnectorWriter(change func(ConnectorChange) error) { c.change = change }

func (c *CallService) Configure(cfg config.Config) {
	c.mu.Lock()
	clients := c.mcpClients
	c.mcpClients = map[string]*mcpServiceSession{}
	c.setServicesLocked(cfg.Services)
	c.listener = cfg.Listen
	c.cache = map[string]cachedServiceCredential{}
	c.mu.Unlock()
	for _, client := range clients {
		_ = client.client.Close()
	}
}

func (c *CallService) setServices(services map[string]config.Service) {
	c.mu.Lock()
	c.setServicesLocked(services)
	c.mu.Unlock()
}

func (c *CallService) setServicesLocked(services map[string]config.Service) {
	c.services = make(map[string]config.Service, len(services))
	for name, service := range services {
		service.AllowedMethods = append([]string(nil), service.AllowedMethods...)
		service.AllowedHeaders = append([]string(nil), service.AllowedHeaders...)
		c.services[name] = service
	}
}

func (c *CallService) PolicyApprovalRequired(mode string, args map[string]any) bool {
	name, _ := requiredString(args, "service")
	service, registered := c.service(name)
	if registered && service.RequireConfirmation {
		return true
	}
	if mode != config.ApprovalModeMutating {
		return false
	}
	method := c.approvalMethod(name, service, registered, args)
	return method != "" && !serviceReadMethod(method)
}

func (c *CallService) approvalMethod(name string, service config.Service, registered bool, args map[string]any) string {
	method, _ := requiredString(args, "method")
	if registered && service.OpenAPI != nil {
		if rewritten, err := c.operationArgs(name, service, args); err == nil {
			method, _ = requiredString(rewritten, "method")
		}
	}
	return method
}

func serviceNetworkFailure(err error) (label, class string) {
	var dns *net.DNSError
	var timeout net.Error
	var host x509.HostnameError
	var authority x509.UnknownAuthorityError
	var certificate x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "connection timed out", "timeout"
	case errors.Is(err, syscall.ECONNREFUSED), runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10061)):
		return "connection refused", "not_found"
	case errors.As(err, &dns):
		return "name not resolved", "not_found"
	case errors.As(err, &host):
		return "certificate not valid for this name", "denied"
	case errors.As(err, &authority), errors.As(err, &certificate), errors.As(err, &verification):
		return "certificate not trusted", "denied"
	default:
		return "service request failed", "internal"
	}
}

func (c *CallService) Call(ctx context.Context, item *session.Session, args map[string]any) (string, error) {
	detail := c.CallDetailed(ctx, item, args)
	return detail.Content, detail.Err
}

func (c *CallService) callMCP(ctx context.Context, item *session.Session, name string, service config.Service, args map[string]any) (detail CallDetail) {
	detail.Untrusted = true
	if _, legacy := args["method"]; legacy {
		detail.Err = fmt.Errorf("MCP service %q does not take method/path; change its kind to http for raw HTTP calls", name)
		return detail
	}
	c.mu.Lock()
	c.closeIdleMCPLocked(c.now())
	saved := c.mcpClients[name]
	c.mu.Unlock()
	var client *mcpproto.Client
	type requestHeadersKey struct{}
	if _, stdio := mcpCommand(service.BaseURL); !stdio {
		target, err := parseServiceURL(service.BaseURL)
		if err != nil {
			detail.Err = fmt.Errorf("MCP service %q has an invalid address", name)
			return detail
		}
		authorization, token, headers, operator, err := c.authorization(ctx, name, service, target)
		if err != nil {
			detail.Err = fmt.Errorf("MCP service %q: %w", name, err)
			return detail
		}
		detail.UserContext = operator
		if headers == nil {
			headers = make(http.Header)
		}
		if authorization != "" {
			headers.Set("Authorization", authorization)
		}
		ctx = context.WithValue(ctx, requestHeadersKey{}, headers)
		var wrote atomic.Bool
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }})
		defer func() {
			if r, ok := ctx.Value(serviceAuthReceiptKey{}).(*serviceAuthReceipt); ok {
				r.State = "never_sent"
				if wrote.Load() {
					r.State = "no_match"
					if len(headers) > 0 {
						r.State = "applied"
						r.Attached = true
						if r.Scheme == "" {
							r.Scheme = "header"
							if strings.HasPrefix(authorization, "Bearer ") {
								r.Scheme = "bearer"
							}
						}
					}
				}
			}
			secrets := serviceSecretValues(authorization, token)
			for _, values := range headers {
				secrets = append(secrets, values...)
			}
			for _, secret := range secrets {
				if secret != "" {
					detail.Content = strings.ReplaceAll(detail.Content, secret, "[redacted]")
					if detail.Err != nil && strings.Contains(detail.Err.Error(), secret) {
						detail.Err = errors.New(strings.ReplaceAll(detail.Err.Error(), secret, "[redacted]"))
					}
				}
			}
		}()
	}
	if saved != nil {
		client = saved.client
	}
	if client == nil {
		var done <-chan struct{}
		if command, stdio := mcpCommand(service.BaseURL); stdio {
			c.mu.Lock()
			shell := c.shell
			c.mu.Unlock()
			if shell == nil {
				detail.Err = fmt.Errorf("MCP service %q: command transport is unavailable", name)
				return detail
			}
			workspace := ""
			if item != nil {
				workspace = item.Workspace
			}
			endpoint, err := startStdioMCP(shell, command, workspace, service.MaxBodyKB<<10)
			if err != nil {
				detail.Err = fmt.Errorf("MCP service %q: %w", name, err)
				return detail
			}
			client = mcpproto.New(endpoint)
			done = endpoint.done
			c.mu.Lock()
			if existing := c.mcpClients[name]; existing != nil {
				_ = client.Close()
				client = existing.client
			} else {
				c.mcpClients[name] = &mcpServiceSession{client: client, lastUsed: c.now(), done: done}
			}
			c.mu.Unlock()
		} else {
			target, err := parseServiceURL(service.BaseURL)
			if err != nil {
				detail.Err = fmt.Errorf("MCP service %q has an invalid address", name)
				return detail
			}
			client = mcpproto.New(&mcpproto.HTTP{URL: target.String(), Client: c.serviceClient(service, target.Host, credential.OriginOf(target)), RequestHeaders: func(requestCtx context.Context) http.Header {
				headers, _ := requestCtx.Value(requestHeadersKey{}).(http.Header)
				return headers
			}, Limit: int64(service.MaxBodyKB) << 10})
			c.mu.Lock()
			if existing := c.mcpClients[name]; existing != nil {
				client = existing.client
			} else {
				c.mcpClients[name] = &mcpServiceSession{client: client, lastUsed: c.now()}
			}
			c.mu.Unlock()
		}
	}
	defer func() {
		c.mu.Lock()
		if current := c.mcpClients[name]; current != nil && current.client == client {
			current.lastUsed = c.now()
		}
		c.mu.Unlock()
	}()
	if listed, _ := args["list"].(bool); listed {
		tools, err := client.List(ctx)
		if err != nil {
			c.dropMCP(name, client)
			detail.Err = fmt.Errorf("MCP service %q: %w", name, err)
			return detail
		}
		lines := make([]string, 0, len(tools))
		for _, tool := range tools {
			line := tool.Name
			if tool.Description != "" {
				line += " — " + strings.Join(strings.Fields(tool.Description), " ")
			}
			lines = append(lines, line)
		}
		detail.Content = strings.Join(lines, "\n")
		if detail.Content == "" {
			detail.Content = "no tools"
		}
		return detail
	}
	toolName, ok := requiredString(args, "tool")
	if !ok {
		detail.Err = fmt.Errorf("MCP service %q requires list:true or tool", name)
		return detail
	}
	if schema, _ := args["schema"].(bool); schema {
		listed, err := client.List(ctx)
		if err != nil {
			c.dropMCP(name, client)
			detail.Err = fmt.Errorf("MCP service %q: %w", name, err)
			return detail
		}
		for _, tool := range listed {
			if tool.Name == toolName {
				encoded, _ := json.Marshal(tool.InputSchema)
				detail.Content = string(encoded)
				return detail
			}
		}
		detail.Err = fmt.Errorf("MCP service %q has no tool %q", name, toolName)
		return detail
	}
	arguments, _ := args["arguments"].(map[string]any)
	if arguments == nil {
		arguments = map[string]any{}
	}
	result, err := client.Call(ctx, toolName, arguments)
	if err != nil {
		c.dropMCP(name, client)
		detail.Err = fmt.Errorf("MCP service %q: %w", name, err)
		return detail
	}
	detail.Content = result
	return detail
}

func (c *CallService) dropMCP(name string, client *mcpproto.Client) {
	c.mu.Lock()
	if current := c.mcpClients[name]; current != nil && current.client == client {
		delete(c.mcpClients, name)
	}
	c.mu.Unlock()
	_ = client.Close()
}

func (c *CallService) Close() {
	c.mcpOnce.Do(func() { close(c.mcpStop) })
	c.mu.Lock()
	clients := c.mcpClients
	c.mcpClients = map[string]*mcpServiceSession{}
	c.mu.Unlock()
	for _, client := range clients {
		_ = client.client.Close()
	}
}

func (c *CallService) closeIdleMCPLocked(now time.Time) {
	for name, session := range c.mcpClients {
		if now.Sub(session.lastUsed) >= 10*time.Minute {
			delete(c.mcpClients, name)
			go session.client.Close()
		}
	}
}
func (c *CallService) closeIdleMCP() { c.mu.Lock(); c.closeIdleMCPLocked(c.now()); c.mu.Unlock() }

func renderedServiceType(value string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil || mediaType == "" {
		return strings.TrimSpace(strings.SplitN(value, ";", 2)[0]), true
	}
	mediaType = strings.ToLower(mediaType)
	rendered := strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") || mediaType == "application/json" || mediaType == "application/xml" || mediaType == "application/x-www-form-urlencoded"
	return mediaType, rendered
}

func (c *CallService) saveServiceFile(body io.Reader, item *session.Session, operation, contentType, disposition string, maxKB int, authorization, token string, headers http.Header) (map[string]any, error) {
	if item == nil || item.Workspace == "" {
		return nil, fmt.Errorf("file response needs a chat workspace; nothing was saved")
	}
	name := serviceResponseName(disposition, operation, contentType, c.now())
	limit := int64(maxKB) << 10
	content, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("save file response: %w", err)
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("file response exceeds this service's max_body_kb (%d KB); nothing was saved", maxKB)
	}
	secrets := serviceSecretValues(authorization, token)
	for _, values := range headers {
		secrets = append(secrets, values...)
	}
	for _, secret := range secrets {
		if secret != "" && (bytes.Contains(content, []byte(secret)) || strings.Contains(name, secret) || strings.Contains(contentType, secret)) {
			return nil, fmt.Errorf("file response contained a credential and was not saved")
		}
	}
	temporary, err := os.CreateTemp(item.Workspace, ".agentb-service-*")
	if err != nil {
		return nil, fmt.Errorf("save file response: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	written, writeErr := temporary.Write(content)
	if writeErr == nil && written != len(content) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil || written != len(content) {
		return nil, fmt.Errorf("save file response: %v", writeErr)
	}
	path, err := unusedServicePath(item.Workspace, name)
	if err != nil {
		return nil, err
	}
	if err := os.Link(temporaryName, path); err != nil {
		return nil, fmt.Errorf("save file response: %w", err)
	}
	relative := filepath.ToSlash(filepath.Base(path))
	digest := sha256.Sum256(content)
	return map[string]any{"path": relative, "bytes": int64(written), "sha256": fmt.Sprintf("%x", digest), "content_type": contentType}, nil
}

func serviceResponseName(disposition, operation, contentType string, now time.Time) string {
	if _, params, err := mime.ParseMediaType(disposition); err == nil {
		if name, err := attachment.SanitizeName(params["filename"]); err == nil {
			return name
		}
	}
	stem, err := attachment.SanitizeName(strings.TrimSpace(operation))
	if err != nil {
		stem = "response"
	}
	extensions, _ := mime.ExtensionsByType(contentType)
	sort.Strings(extensions)
	extension := ".bin"
	if len(extensions) > 0 {
		extension = extensions[0]
	}
	return fmt.Sprintf("%s-%s%s", stem, now.UTC().Format("20060102-150405"), extension)
}

func unusedServicePath(root, name string) (string, error) {
	extension, stem := filepath.Ext(name), strings.TrimSuffix(name, filepath.Ext(name))
	for suffix := 1; suffix < 10000; suffix++ {
		candidate := name
		if suffix > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, suffix, extension)
		}
		path, err := Resolve(root, candidate)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("save file response: no unused name for %s", name)
}

func (c *CallService) service(name string) (config.Service, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	service, ok := c.services[name]
	return service, ok
}

// Item 36s: sent short. Every kind of call is named; their arguments beyond these, the connector
// proposal's fields, batch reads and exact counts are in the whole reference that comes with the
// first use, and are accepted from the first call.
func (*CallService) ShortDescription() string {
	return "HTTP, OpenAPI or MCP. Read with service, GET, path."
}

func (c *CallService) ShortSchema() map[string]any {
	full := c.Schema()["properties"].(map[string]any)
	properties := map[string]any{
		"service":   shortProperty(full["service"], "Service or URL."),
		"operation": shortProperty(full["operation"], "OpenAPI operation ID."),
	}
	for name, description := range map[string]string{
		"method":            "HTTP verb.",
		"path":              "Relative path.",
		"query":             "URL query.",
		"body":              "JSON body.",
		"headers":           c.headersDescription(),
		"params":            "Operation parameters.",
		"list":              "List MCP tools.",
		"tool":              "MCP tool name.",
		"arguments":         "MCP tool inputs.",
		"schema":            "Inspect MCP input.",
		"connector":         "Connector proposal for approval.",
		"credential_lookup": "Credential metadata; * lists all.",
	} {
		properties[name] = shortProperty(full[name], description)
	}
	properties["reads"] = map[string]any{"type": "object", "description": "Batch keyed GET requests."}
	properties["aggregate"] = map[string]any{"type": "object", "description": "Use inspect or compute with result_id."}
	properties["structured_only"] = shortProperty(full["structured_only"], "Keep JSON by ID.")
	return map[string]any{"type": "object", "properties": properties}
}
