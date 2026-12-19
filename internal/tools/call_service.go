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
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/credential"
	mcpproto "harness/internal/mcp"
	"harness/internal/quietproc"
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
			"path":              map[string]any{"type": "string", "description": "Path relative to the service's base, for a service name or URL; where the base is a bare origin a leading / is the same path. A registered service also accepts a URL on its host."},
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

func rejectUnknownConnectorKey(field string, args map[string]any, accepted ...string) error {
	unknown := make([]string, 0)
	for key := range args {
		if !slices.Contains(accepted, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return fmt.Errorf("%s: unknown key %q; accepted keys: %s", field, unknown[0], strings.Join(accepted, ", "))
}

func ParseConnectorChange(args map[string]any) (ConnectorChange, bool, error) {
	raw, present := args["connector"]
	if !present {
		return ConnectorChange{}, false, nil
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return ConnectorChange{}, true, fmt.Errorf("connector must be an object")
	}
	if err := rejectUnknownConnectorKey("connector", value, "operation", "entry"); err != nil {
		return ConnectorChange{}, true, err
	}
	op, _ := value["operation"].(string)
	op = strings.ToLower(strings.TrimSpace(op))
	if op != "add" && op != "edit" && op != "remove" {
		return ConnectorChange{}, true, fmt.Errorf("connector.operation must be add, edit, or remove")
	}
	entry, ok := value["entry"].(map[string]any)
	if !ok {
		return ConnectorChange{}, true, fmt.Errorf("connector.entry must be an object")
	}
	if err := rejectUnknownConnectorKey("connector.entry", entry, "name", "kind", "url", "command", "auth", "allowed_methods", "allowed_headers", "openapi", "entra"); err != nil {
		return ConnectorChange{}, true, err
	}
	name, _ := entry["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return ConnectorChange{}, true, fmt.Errorf("connector.entry.name is required")
	}
	change := ConnectorChange{Operation: op, Name: name}
	if op == "remove" {
		return change, true, nil
	}
	change.Service.BaseURL, _ = entry["url"].(string)
	change.Service.Kind, _ = entry["kind"].(string)
	change.Service.Auth, _ = entry["auth"].(string)
	change.Service.Kind = strings.ToLower(strings.TrimSpace(change.Service.Kind))
	if change.Service.Kind != "http" && change.Service.Kind != "mcp" {
		return ConnectorChange{}, true, fmt.Errorf("connector.entry.kind must be mcp or http")
	}
	if command, _ := entry["command"].(string); strings.TrimSpace(command) != "" {
		if change.Service.Kind != "mcp" || strings.TrimSpace(change.Service.BaseURL) != "" {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.command is supported only for an MCP connector without url")
		}
		change.Service.BaseURL = "command:" + strings.TrimSpace(command)
	}
	if err := config.ValidateNewServiceAuth(change.Service.Auth); err != nil {
		return ConnectorChange{}, true, fmt.Errorf("connector.entry.auth: %w", err)
	}
	if _, command := mcpCommand(change.Service.BaseURL); command && strings.TrimSpace(change.Service.Auth) != "none" {
		return ConnectorChange{}, true, fmt.Errorf("connector.entry.auth: an MCP command must use none")
	}
	if strings.HasPrefix(strings.TrimSpace(change.Service.Auth), "exec:") {
		argv, err := splitServiceArgv(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(change.Service.Auth), "exec:")))
		if err != nil || len(argv) == 0 || (!strings.EqualFold(argv[len(argv)-1], "token") && !strings.EqualFold(argv[len(argv)-1], "headers")) {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.auth: exec helper must end with token or headers")
		}
	}
	if raw, present := entry["entra"]; present && raw != nil {
		if op != "add" || change.Service.Kind != "mcp" {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.entra is supported only when adding an MCP connector")
		}
		auth := strings.TrimSpace(change.Service.Auth)
		if !strings.HasPrefix(auth, "entra:") {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.entra requires auth entra:<credential-name>")
		}
		setup, ok := raw.(map[string]any)
		if !ok {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.entra must be an object")
		}
		if err := rejectUnknownConnectorKey("connector.entry.entra", setup, "tenant", "client_id", "scopes"); err != nil {
			return ConnectorChange{}, true, err
		}
		definition := &credential.EntraDefinition{}
		definition.Tenant, _ = setup["tenant"].(string)
		definition.ClientID, _ = setup["client_id"].(string)
		definition.Tenant = strings.TrimSpace(definition.Tenant)
		definition.ClientID = strings.TrimSpace(definition.ClientID)
		if values, ok := setup["scopes"].([]any); ok {
			for _, value := range values {
				if scope, ok := value.(string); ok && strings.TrimSpace(scope) != "" {
					definition.Scopes = append(definition.Scopes, strings.TrimSpace(scope))
				}
			}
		}
		if definition.Tenant == "" || definition.ClientID == "" || len(definition.Scopes) == 0 {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.entra requires tenant, client_id, and at least one scope")
		}
		change.Entra = definition
	}
	if change.Service.Kind == "mcp" {
		change.Service.AllowedMethods = []string{"POST"}
	} else if methods, ok := entry["allowed_methods"].([]any); ok {
		for _, rawMethod := range methods {
			if method, ok := rawMethod.(string); ok {
				change.Service.AllowedMethods = append(change.Service.AllowedMethods, strings.ToUpper(strings.TrimSpace(method)))
			}
		}
	}
	change.Service.TimeoutS, change.Service.MaxBodyKB = 60, 64
	if raw, present := entry["allowed_headers"]; present {
		values, ok := raw.([]any)
		if !ok {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.allowed_headers must be an array of header names")
		}
		change.Service.AllowedHeaders = []string{}
		for _, value := range values {
			name, ok := value.(string)
			if !ok {
				return ConnectorChange{}, true, fmt.Errorf("connector.entry.allowed_headers must contain strings")
			}
			change.Service.AllowedHeaders = append(change.Service.AllowedHeaders, http.CanonicalHeaderKey(strings.TrimSpace(name)))
		}
	}
	// the proposal may name an OpenAPI document and the operations to
	// enable. NOTHING IS FETCHED HERE — parsing a proposal does no I/O; the approval path
	// fetches the document once, shows it on the same card, and records the snapshot.
	if raw, present := entry["openapi"]; present && raw != nil {
		imported, ok := raw.(map[string]any)
		if !ok {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.openapi must be an object")
		}
		if err := rejectUnknownConnectorKey("connector.entry.openapi", imported, "document", "operations"); err != nil {
			return ConnectorChange{}, true, err
		}
		source, _ := imported["document"].(string)
		source = strings.TrimSpace(source)
		if source == "" {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.openapi.document is required")
		}
		operations := []string{}
		values, _ := imported["operations"].([]any)
		for _, value := range values {
			if name, ok := value.(string); ok && strings.TrimSpace(name) != "" {
				operations = append(operations, strings.TrimSpace(name))
			}
		}
		if len(operations) == 0 {
			return ConnectorChange{}, true, fmt.Errorf("connector.entry.openapi.operations must name at least one operation")
		}
		change.Service.OpenAPI = &config.ServiceOpenAPI{Source: source, Operations: operations}
	}
	if err := config.ValidateService(change.Name, change.Service); err != nil {
		return ConnectorChange{}, true, err
	}
	auth := strings.TrimSpace(change.Service.Auth)
	if strings.HasPrefix(auth, "stored:") || strings.HasPrefix(auth, "entra:") || strings.HasPrefix(auth, "google:") {
		if _, err := credential.NormalizeOrigin(change.Service.BaseURL); err != nil {
			return ConnectorChange{}, true, err
		}
	}
	return change, true, nil
}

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

type serviceAuthReceipt struct {
	State            string `json:"state"`
	Scheme           string `json:"scheme,omitempty"`
	Name             string `json:"name,omitempty"`
	Attached         bool   `json:"attached"`
	RedirectWithheld bool   `json:"redirect_withheld,omitempty"`
}

// A delegated read grants access to the service, without disclosing the
// operator's credential names to the helper.
func (r serviceAuthReceipt) forSession(item *session.Session) serviceAuthReceipt {
	if item != nil && item.ReadGrant != "" {
		r.Name = ""
	}
	return r
}

type serviceAuthReceiptKey struct{}

func recordMatchedCredential(ctx context.Context, entry credential.Entry) {
	if r, ok := ctx.Value(serviceAuthReceiptKey{}).(*serviceAuthReceipt); ok {
		r.State = "withheld"
		r.Name = entry.Name
		r.Scheme = entry.Scheme
		if r.Scheme == "" {
			if entry.Header != "" {
				r.Scheme = "header"
			} else {
				r.Scheme = "bearer"
			}
		}
	}
}

func (c *CallService) CallDetailed(ctx context.Context, item *session.Session, args map[string]any) (detail CallDetail) {
	if _, lookup := args["credential_lookup"]; lookup {
		return c.lookupCredential(ctx, item, args)
	}
	receipt := serviceAuthReceipt{State: "never_sent"}
	ctx = context.WithValue(ctx, serviceAuthReceiptKey{}, &receipt)
	defer func() {
		if detail.Metadata == nil {
			detail.Metadata = map[string]any{}
		}
		if _, nested := detail.Metadata["authentication"]; !nested {
			detail.Metadata["authentication"] = receipt.forSession(item)
		}
	}()
	originalArgs := args
	grant := ""
	if item != nil {
		grant = item.ReadGrant
	}
	if grant != "" {
		// item 347: a helper's grant is checked before any credential or network use
		if err := c.checkReadGrant(grant, args); err != nil {
			detail.Err = err
			detail.Metadata = map[string]any{"service_error": "outside the helper's read-only grant", "class": "denied"}
			return detail
		}
	}
	if spec, ok := args["aggregate"].(map[string]any); ok && spec["mode"] != nil {
		if len(args) != 1 {
			detail.Err = failuref(FailureInvalidArgs, "send a structured aggregate without network or connector arguments")
			return detail
		}
		return c.structuredQuery(ctx, item, spec)
	}
	if change, present, err := ParseConnectorChange(args); present {
		if err != nil {
			detail.Err = err
			return detail
		}
		if c.change == nil {
			detail.Err = fmt.Errorf("connector changes are unavailable")
			return detail
		}
		// the document the operator approved is fetched once — this reads
		// the same five-minute entry the approval card was drawn from — and the
		// operations he enabled must be operations it declares.
		if change.Service.OpenAPI != nil {
			raw, document, loadErr := LoadServiceDocument(ctx, change.Service.OpenAPI.Source)
			if loadErr != nil {
				detail.Err = loadErr
				return detail
			}
			if _, enabledErr := document.Enabled(change.Service.OpenAPI.Operations); enabledErr != nil {
				detail.Err = enabledErr
				return detail
			}
			change.Document = raw
		}
		if err := c.change(change); err != nil {
			detail.Err = err
			return detail
		}
		detail.Content = fmt.Sprintf("connector %s %s; configuration reloaded", change.Name, change.Operation)
		if change.Entra != nil {
			detail.Content += "; its Entra definition was stored—ask the user to complete sign-in in Settings → Security → Credentials"
		}
		return detail
	}
	if _, batch := args["reads"]; batch {
		return c.batchReads(ctx, item, args)
	}
	if _, counting := args["aggregate"]; counting {
		return c.aggregate(item, args)
	}
	serviceName, ok := requiredString(args, "service")
	if !ok {
		detail.Err = c.missingCallFields("service")
		return detail
	}
	if service, registered := c.service(serviceName); registered && service.Kind == "mcp" {
		return c.callMCP(ctx, item, serviceName, service, args)
	}
	// item 351: list is an MCP word; an HTTP service is told what to send instead
	if listing, _ := args["list"].(bool); listing {
		if service, registered := c.service(serviceName); registered && service.OpenAPI != nil {
			detail.Err = fmt.Errorf("service %q is an HTTP service: list is for MCP services; send operation with one of its operations, or method and path", serviceName)
		} else {
			detail.Err = fmt.Errorf("service %q is an HTTP service: list is for MCP services; send method (for example GET) and path", serviceName)
		}
		return detail
	}
	operationName, _ := args["operation"].(string)
	// the operation form, and the document as the allow-list. Both
	// end as the ordinary call below — one code path from here down, which is (f).
	if service, registered := c.service(serviceName); registered && service.OpenAPI != nil {
		rewritten, err := c.operationArgs(serviceName, service, args)
		if err != nil {
			detail.Err = err
			return detail
		}
		args = rewritten
	} else if _, asked := args["operation"]; asked {
		detail.Err = fmt.Errorf("service %q has no imported document, so it takes method and path", serviceName)
		return detail
	}
	method, ok := requiredString(args, "method")
	if !ok {
		detail.Err = c.missingCallFields("method", "send method (for example GET) and the HTTPS URL in service, or send service name, method and relative path")
		return detail
	}
	method = strings.ToUpper(method)
	if grant != "" && !serviceReadMethod(method) {
		detail.Err = fmt.Errorf("refused: this helper may only read %s (GET or HEAD), not %s", grant, method)
		detail.Metadata = map[string]any{"service_error": "outside the helper's read-only grant", "class": "denied"}
		return detail
	}
	requestedPath, _ := args["path"].(string)
	requestedPath = strings.TrimSpace(requestedPath)

	service, registered := c.service(serviceName)
	var target *url.URL
	credentialHost := ""
	if registered {
		if !methodAllowed(method, service.AllowedMethods) {
			detail.Err = fmt.Errorf("refused by the allowed methods rule: method %s is not allowed for service %q", method, serviceName)
			detail.Metadata = map[string]any{"service_error": "refused by the allowed methods rule", "class": "denied"}
			return detail
		}
		if requestedPath == "" && service.Kind != "mcp" {
			detail.Err = fmt.Errorf("path is required for registered service %q", serviceName)
			return detail
		}
		base, baseErr := parseServiceURL(service.BaseURL)
		if baseErr != nil {
			detail.Err = fmt.Errorf("configured service base_url is invalid")
			return detail
		}
		credentialHost = base.Host
		requestedURL, absolute, parseErr := parseOptionalAbsoluteServiceURL(requestedPath)
		if parseErr != nil {
			detail.Err = parseErr
			return detail
		}
		if absolute {
			if !strings.EqualFold(requestedURL.Host, credentialHost) {
				detail.Err = credentialHostMismatch(serviceName, credentialHost, requestedURL.Host)
				return detail
			}
			target = requestedURL
		} else if requestedPath == "" {
			target = base
		} else {
			target, detail.Err = resolveServiceTarget(service.BaseURL, requestedPath)
			if detail.Err != nil {
				return detail
			}
		}
	} else {
		var parseErr error
		target, parseErr = parseServiceURL(serviceName)
		if parseErr != nil {
			detail.Err = fmt.Errorf("unknown service %q; use a registered name or an absolute HTTP(S) URL", serviceName)
			return detail
		}
		if requestedPath != "" {
			relative, err := url.Parse(requestedPath)
			if err != nil || relative.IsAbs() || relative.Host != "" || relative.Fragment != "" {
				detail.Err = fmt.Errorf("path %q must be relative to service %q", requestedPath, serviceName)
				return detail
			}
			joined, err := resolveServiceTarget(serviceName, relative.EscapedPath())
			if err != nil {
				detail.Err = fmt.Errorf("path %q for service %q: %w", requestedPath, serviceName, err)
				return detail
			}
			joined.RawQuery = target.RawQuery
			if relative.RawQuery != "" {
				if joined.RawQuery != "" {
					joined.RawQuery += "&"
				}
				joined.RawQuery += relative.RawQuery
			}
			target = joined
		}
		service = config.Service{BaseURL: serviceName, Auth: "none", TimeoutS: 60, MaxBodyKB: 64}
		requestedPath = target.String()
	}
	if err := addServiceQuery(target, args["query"]); err != nil {
		detail.Err = err
		return detail
	}
	c.mu.Lock()
	listener := c.listener
	c.mu.Unlock()
	if listener != "" && sameListenerTarget(target, listener) {
		detail.Err = fmt.Errorf("call_service refused the Agent_b listener %s", target.Host)
		return detail
	}
	headers, err := parseServiceHeaders(args["headers"], service)
	if err != nil {
		detail.Err = err
		detail.Metadata = map[string]any{"service_error": "request headers", "class": causeClass(err, FailureInvalidArgs)}
		return detail
	}
	offset := number(args["offset"], 1)
	if offset < 1 {
		detail.Err = fmt.Errorf("offset must be at least 1")
		return detail
	}
	limit := number(args["limit"], service.MaxBodyKB<<10)
	if limit < 1 {
		detail.Err = fmt.Errorf("limit must be positive")
		return detail
	}
	limit = min(limit, service.MaxBodyKB<<10)

	var body io.Reader
	if value, present := args["body"]; present {
		if text, ok := value.(string); ok && json.Valid([]byte(text)) {
			value = json.RawMessage(text)
		}
		encoded, encodeErr := json.Marshal(value)
		if encodeErr != nil {
			detail.Err = fmt.Errorf("encode body: %w", encodeErr)
			return detail
		}
		body = bytes.NewReader(encoded)
	}

	authorization, token, operatorContext := "", "", false
	credentialHeaders := http.Header{}
	// the origin the credential is approved for, resolved BEFORE any
	// credential is acquired. A connector with no credential is untouched by this.
	credentialOrigin := ""
	setupWaited := false
	var changed <-chan struct{}
	if registered || target.Scheme == "https" {
		var err error
		if vault := c.currentVault(); vault != nil && ctx.Value(credentialSetupKey{}) != nil && ctx.Value(credentialSetupRetriedKey{}) == nil {
			var release func()
			ctx = context.WithValue(ctx, credentialWatchKey{}, func(kind, name, origin string) {
				if release != nil {
					release()
				}
				changed, release = vault.Changes(kind, name, origin)
			})
			defer func() {
				if release != nil {
					release()
				}
			}()
		}
		authorize := func() {
			authorization, token, credentialHeaders, operatorContext, err = c.authorization(ctx, serviceName, service, target)
		}
		authorize()
		var needed *CredentialNeeded
		if errors.As(err, &needed) && awaitCredential(ctx, needed, changed) {
			setupWaited = true
			authorize()
		}
		if err != nil {
			detail.Err = err
			return detail
		}
		if authorization != "" || len(credentialHeaders) > 0 {
			credentialOrigin = credential.OriginOf(target)
		}
	}
	detail.OperatorContext = operatorContext
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		detail.Err = fmt.Errorf("build service request: %w", err)
		return detail
	}
	request.Header = headers
	for name, values := range credentialHeaders {
		if _, present := request.Header[http.CanonicalHeaderKey(name)]; present {
			detail.Err = failuref(FailureDenied, "header %q is configured by the service credential", name)
			detail.Metadata = map[string]any{"service_error": "credential header collision", "class": FailureDenied}
			return detail
		}
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	if body != nil && request.Header.Get("Content-Type") == "" {
		request.Header.Set("Content-Type", "application/json")
	}

	started := c.now()
	client := c.serviceClient(service, credentialHost, credentialOrigin)
	if credentialOrigin != "" {
		check := client.CheckRedirect
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			err := check(next, via)
			if err != nil {
				receipt.RedirectWithheld = true
			}
			return err
		}
	}
	if grant != "" {
		// a read-only helper never follows a redirect to another origin
		origin, check := credential.OriginOf(target), client.CheckRedirect
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if credential.OriginOf(next.URL) != origin {
				return fmt.Errorf("the redirect was not followed: a read-only helper stays on %s", origin)
			}
			if check != nil {
				return check(next, via)
			}
			return nil
		}
	}
	var wrote atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { wrote.Store(true) }}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	response, err := client.Do(request)
	if wrote.Load() || response != nil {
		receipt.State = "no_match"
		if credentialOrigin != "" {
			receipt.Attached = true
			receipt.State = "applied"
			if receipt.Scheme == "" {
				if strings.HasPrefix(authorization, "Bearer ") {
					receipt.Scheme = "bearer"
				} else {
					receipt.Scheme = "header"
				}
			}
		}
	} else {
		receipt.State = "never_sent"
	}
	duration := c.now().Sub(started).Milliseconds()
	if err != nil {
		reason, class := serviceNetworkFailure(err)
		if authorization != "" && strings.HasPrefix(authorization, "Basic ") {
			// A redirect error may include a server-supplied URL.
			if receipt.RedirectWithheld {
				detail.Err = errors.New("the redirect was not followed: the credential is bound to the original origin")
			} else {
				detail.Err = fmt.Errorf("%s: authenticated request failed", reason)
			}
		} else {
			detail.Err = fmt.Errorf("%s: %w", reason, err)
		}
		detail.Metadata = map[string]any{"class": class, "service_error": reason, "duration_ms": duration}
		return detail
	}
	defer response.Body.Close()
	if credential.MicrosoftScope(credentialOrigin) != "" && (response.StatusCode == http.StatusUnauthorized ||
		(response.StatusCode == http.StatusForbidden && strings.Contains(strings.ToLower(response.Header.Get("WWW-Authenticate")), "insufficient_scope"))) {
		if vault := c.currentVault(); vault != nil {
			binding, _ := vault.MatchHTTPS(credentialOrigin)
			if binding.Microsoft && (service.Auth == "none" || service.Auth == "entra:"+binding.Name) {
				definition, _, _ := vault.Entra(binding.Name)
				needed := &CredentialNeeded{Kind: "microsoft", Origin: credentialOrigin, Name: binding.Name, ServiceSignIn: definition.ClientID == credential.MicrosoftClient}
				_ = response.Body.Close()
				if !setupWaited && awaitCredential(ctx, needed, changed) {
					return c.CallDetailed(context.WithValue(ctx, credentialSetupRetriedKey{}, true), item, originalArgs)
				}
				detail.Err = needed
				return detail
			}
		}
	}
	if response.StatusCode >= 400 {
		defer func() {
			if detail.Metadata == nil {
				detail.Metadata = map[string]any{}
			}
			detail.Metadata["service_error"] = "HTTP status"
		}()
	}
	contentType, rendered := renderedServiceType(response.Header.Get("Content-Type"))
	if !rendered {
		file, saveErr := c.saveServiceFile(response.Body, item, operationName, contentType, response.Header.Get("Content-Disposition"), service.MaxBodyKB, authorization, token, credentialHeaders)
		if saveErr != nil {
			detail.Err = saveErr
			return detail
		}
		encoded, _ := json.Marshal(file)
		detail.Content = string(encoded)
		detail.Metadata = map[string]any{"service": serviceName, "method": method, "path": requestedPath, "status": response.StatusCode, "duration_ms": duration, "file": file}
		log.Printf("call_service: service=%q method=%s path=%q status=%d duration_ms=%d file_bytes=%d", serviceName, method, requestedPath, response.StatusCode, duration, file["bytes"])
		return detail
	}

	// The bytes around the window are kept too, so a stored value its edges cut is
	// still found and covered (item 30c).
	secrets := serviceSecretValues(authorization, token)
	for name, values := range credentialHeaders {
		secrets = append(secrets, values...)
		for _, value := range values {
			if _, secret, err := bearerAuthorization(value); err == nil && strings.EqualFold(name, "Authorization") {
				secrets = append(secrets, secret)
			}
		}
	}
	pad := 0
	for _, secret := range secrets {
		pad = max(pad, len(secret)-1)
	}
	around := &capturedRange{reader: response.Body, from: max(0, offset-1-pad), to: offset - 1 + limit + utf8.UTFMax + pad}
	window, err := readServiceWindow(around, offset, limit)
	if err != nil {
		detail.Err = err
		return detail
	}
	_, _ = io.CopyN(io.Discard, around, int64(pad))
	cleanBody := coverCutSecrets(window.Content, around.kept, offset-1-around.from, secrets)
	cleanBody = redactServiceCredential(cleanBody, authorization, token)
	for name, values := range credentialHeaders {
		for _, value := range values {
			cleanBody = strings.ReplaceAll(cleanBody, value, "[redacted]")
			if strings.EqualFold(name, "Authorization") {
				if _, secret, err := bearerAuthorization(value); err == nil {
					cleanBody = strings.ReplaceAll(cleanBody, secret, "[redacted]")
				}
			}
		}
	}
	outputBody := any(cleanBody)
	if offset == 1 && !window.More && json.Valid([]byte(cleanBody)) {
		var decoded any
		decoder := json.NewDecoder(strings.NewReader(cleanBody))
		decoder.UseNumber()
		if decoder.Decode(&decoded) == nil {
			outputBody = decoded
		}
	}
	cursor := map[string]any{"offset": window.Offset, "bytes": window.Bytes, "more": window.More}
	if window.More {
		cursor["next_offset"] = window.NextOffset
	}
	responseHeaders := selectedServiceHeaders(response.Header)
	for key, value := range responseHeaders {
		for _, secret := range secrets {
			if secret != "" {
				value = strings.ReplaceAll(value, secret, "[redacted]")
			}
		}
		responseHeaders[key] = value
	}
	result := map[string]any{
		"status": response.StatusCode, "headers": responseHeaders,
		"authentication": receipt.forSession(item), "body": outputBody, "cursor": cursor, "duration_ms": duration,
	}
	if response.StatusCode >= 400 {
		result["error"] = "HTTP status"
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		detail.Err = fmt.Errorf("encode service result: %w", err)
		return detail
	}
	detail.Content = string(encoded)
	detail.Metadata = map[string]any{
		"service": serviceName, "method": method, "path": requestedPath,
		"status": response.StatusCode, "duration_ms": duration,
		"window_offset": window.Offset, "window_bytes": window.Bytes, "more": window.More,
	}
	if window.More {
		detail.Metadata["next_offset"] = window.NextOffset
	}
	log.Printf("call_service: service=%q method=%s path=%q status=%d duration_ms=%d bytes=%d more=%t", serviceName, method, requestedPath, response.StatusCode, duration, window.Bytes, window.More)
	return detail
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
		detail.OperatorContext = operator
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

func (c *CallService) authorization(ctx context.Context, name string, service config.Service, target *url.URL) (authorization, token string, headers http.Header, operatorContext bool, err error) {
	auth := strings.TrimSpace(service.Auth)
	if auth == "none" {
		origin := credential.OriginOf(target)
		var binding credential.Entry
		if vault := c.currentVault(); vault != nil && origin != "" {
			binding, _ = vault.MatchHTTPS(origin)
			if binding.Name == "" && credential.MicrosoftScope(origin) != "" {
				watchCredential(ctx, "entra", credential.MicrosoftName, origin)
				binding, _ = vault.MatchHTTPS(origin)
			}
		}
		if binding.Name != "" {
			recordMatchedCredential(ctx, binding)
		}
		switch binding.Kind {
		case "key":
			auth = "stored:" + binding.Name
		case "entra", "google":
			if binding.Microsoft {
				authorization, token, err = c.microsoftAuthorization(ctx, origin, binding)
				return authorization, token, nil, false, err
			}
			auth = binding.Kind + ":" + binding.Name
		default:
			if credential.MicrosoftScope(origin) != "" {
				return "", "", nil, false, &CredentialNeeded{Kind: "microsoft", Origin: origin, Name: credential.MicrosoftName}
			}
			return "", "", nil, false, nil
		}
	}
	// a stored credential, by reference. Its binding carries the origin and
	// the header, and the origin is checked before the secret is read.
	if strings.HasPrefix(auth, "stored:") {
		attached, storedErr := c.storedCredential(ctx, auth, target)
		if storedErr != nil {
			return "", "", nil, false, storedErr
		}
		if strings.EqualFold(attached.name, "Authorization") {
			return attached.value, attached.secret, nil, false, nil
		}
		header := http.Header{}
		header.Set(attached.name, attached.value)
		return "", attached.secret, header, false, nil
	}
	if scheme, reference, ok := strings.Cut(auth, ":"); ok {
		c.mu.Lock()
		provider := c.providers[strings.ToLower(scheme)]
		c.mu.Unlock()
		if provider != nil {
			origin, originErr := approvedOrigin(service.BaseURL)
			if originErr != nil {
				return "", "", nil, false, fmt.Errorf("auth_error: this connector's address is not an https origin, so a credential cannot be bound to it")
			}
			if err := enforceDestination(origin, target); err != nil {
				return "", "", nil, false, err
			}
			watchCredential(ctx, strings.ToLower(scheme), strings.TrimSpace(reference), credential.OriginOf(target))
			if err := approveStoredCredential(ctx, c.currentVault(), strings.TrimSpace(reference), target.String()); err != nil {
				return "", "", nil, false, err
			}
			bound, boundErr := provider.Origin(strings.TrimSpace(reference))
			if boundErr != nil {
				return "", "", nil, false, fmt.Errorf("auth_error: %w", boundErr)
			}
			if err := enforceDestination(bound, target); err != nil {
				return "", "", nil, false, err
			}
			if r, ok := ctx.Value(serviceAuthReceiptKey{}).(*serviceAuthReceipt); ok {
				r.State = "withheld"
				r.Scheme = "bearer"
				r.Name = strings.TrimSpace(reference)
			}
			value, tokenErr := provider.Token(ctx, strings.TrimSpace(reference))
			if tokenErr != nil {
				return "", "", nil, false, &CredentialNeeded{Kind: strings.ToLower(scheme), Origin: credential.OriginOf(target), Name: strings.TrimSpace(reference)}
			}
			authorization, token, err = bearerAuthorization(value)
			return authorization, token, nil, false, err
		}
	}
	if strings.HasPrefix(auth, "static_bearer:") {
		value := strings.TrimSpace(os.Getenv(strings.TrimSpace(strings.TrimPrefix(auth, "static_bearer:"))))
		if value == "" {
			return "", "", nil, false, fmt.Errorf("auth_error: configured bearer environment variable is empty")
		}
		authorization, token, err = bearerAuthorization(value)
		return authorization, token, nil, false, err
	}
	if !strings.HasPrefix(auth, "exec:") {
		return "", "", nil, false, fmt.Errorf("auth_error: unsupported configured auth mode")
	}

	c.mu.Lock()
	if cached, ok := c.cache[name]; ok && c.now().Before(cached.validUntil) {
		c.mu.Unlock()
		return cached.authorization, cached.token, cached.headers.Clone(), true, nil
	}
	c.mu.Unlock()

	argv, err := splitServiceArgv(strings.TrimSpace(strings.TrimPrefix(auth, "exec:")))
	if err != nil || len(argv) == 0 {
		return "", "", nil, true, fmt.Errorf("auth_error: invalid credential argv")
	}
	credentialContext, cancel := context.WithTimeout(ctx, time.Duration(service.TimeoutS)*time.Second)
	defer cancel()
	// a helper's output is a credential like any other, so the request's
	// destination must be the connector's own approved origin before the helper is run.
	origin, originErr := approvedOrigin(service.BaseURL)
	if originErr != nil {
		return "", "", nil, true, fmt.Errorf("auth_error: this connector's address is not an https origin, so a credential cannot be bound to it")
	}
	if destinationErr := enforceDestination(origin, target); destinationErr != nil {
		return "", "", nil, true, destinationErr
	}
	command := exec.CommandContext(credentialContext, argv[0], argv[1:]...)
	// no window on the user's desktop, ever. Measured at W0: this child had
	// none of the quiet-start flags, so a console helper flashed a window.
	quietproc.Quiet(command)
	output, runErr := command.Output()
	if credentialContext.Err() == context.DeadlineExceeded {
		return "", "", nil, true, fmt.Errorf("auth_error: credential command timed out")
	}
	if runErr != nil {
		return "", "", nil, true, fmt.Errorf("auth_error: credential command failed")
	}
	line := strings.TrimSpace(string(output))
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return "", "", nil, true, fmt.Errorf("auth_error: credential output must be one non-empty line")
	}
	if strings.EqualFold(argv[len(argv)-1], "headers") {
		var values map[string]string
		if json.Unmarshal([]byte(line), &values) != nil || len(values) == 0 {
			return "", "", nil, true, fmt.Errorf("auth_error: credential headers JSON is invalid")
		}
		headers = http.Header{}
		for name, value := range values {
			if strings.EqualFold(name, "Host") || strings.TrimSpace(name) == "" || strings.ContainsAny(value, "\r\n") {
				return "", "", nil, true, fmt.Errorf("auth_error: credential header is invalid")
			}
			headers.Set(name, value)
		}
		c.mu.Lock()
		c.cache[name] = cachedServiceCredential{headers: headers.Clone(), validUntil: c.now().Add(5 * time.Minute)}
		c.mu.Unlock()
		return "", "", headers, true, nil
	}
	expires := time.Time{}
	if strings.HasPrefix(line, "{") {
		var value struct {
			Token     string `json:"token"`
			ExpiresAt string `json:"expires_at"`
		}
		if json.Unmarshal([]byte(line), &value) != nil || strings.TrimSpace(value.Token) == "" {
			return "", "", nil, true, fmt.Errorf("auth_error: credential JSON is invalid")
		}
		line = strings.TrimSpace(value.Token)
		if value.ExpiresAt != "" {
			expires, err = time.Parse(time.RFC3339, value.ExpiresAt)
			if err != nil {
				return "", "", nil, true, fmt.Errorf("auth_error: credential expires_at must be RFC3339")
			}
		}
	}
	authorization, token, err = bearerAuthorization(line)
	if err != nil {
		return "", "", nil, true, err
	}
	validUntil := c.now().Add(5 * time.Minute)
	if !expires.IsZero() {
		validUntil = expires.Add(-time.Minute)
	}
	if c.now().Before(validUntil) {
		c.mu.Lock()
		c.cache[name] = cachedServiceCredential{authorization: authorization, token: token, validUntil: validUntil}
		c.mu.Unlock()
	}
	return authorization, token, nil, true, nil
}

func bearerAuthorization(value string) (authorization, token string, err error) {
	value = strings.TrimSpace(value)
	if len(value) >= 7 && strings.EqualFold(value[:7], "Bearer ") {
		token = strings.TrimSpace(value[7:])
	} else {
		token = value
	}
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return "", "", fmt.Errorf("auth_error: bearer token is invalid")
	}
	return "Bearer " + token, token, nil
}

func splitServiceArgv(value string) ([]string, error) {
	var args []string
	var current strings.Builder
	var quote rune
	started := false
	flush := func() {
		if started {
			args = append(args, current.String())
			current.Reset()
			started = false
		}
	}
	for _, char := range value {
		switch {
		case quote != 0:
			if char == quote {
				quote = 0
			} else {
				current.WriteRune(char)
			}
			started = true
		case char == '\'' || char == '"':
			quote = char
			started = true
		case char == ' ' || char == '\t':
			flush()
		default:
			current.WriteRune(char)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	flush()
	return args, nil
}

func resolveServiceTarget(baseURL, requested string) (*url.URL, error) {
	base, err := parseServiceURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("configured service base_url is invalid")
	}
	raw := strings.TrimSpace(requested)
	// item 343 check 4: when the base is an origin (no path, or "/"), a single
	// leading slash names the same place as none, so "/agent/v1/alerts" and
	// "agent/v1/alerts" are one request. Under a base with a path prefix the
	// slash would leave the prefix, so it is refused with the base-relative form
	// and the URL that form reaches.
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		if prefix := strings.Trim(base.Path, "/"); prefix == "" {
			raw = strings.TrimPrefix(raw, "/")
			if raw == "" {
				// item 351: a bare "/" under an origin is the origin's root
				root := *base
				root.Path, root.RawPath, root.RawQuery, root.Fragment = "/", "", "", ""
				return &root, nil
			}
		} else {
			example := strings.TrimPrefix(raw, "/")
			reached := strings.TrimSuffix(base.Scheme+"://"+base.Host+"/"+prefix, "/") + "/" + example
			return nil, fmt.Errorf("path must be relative to the configured base_url (it ends in /%s/); send %q to reach %s", prefix, example, reached)
		}
	}
	relative, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("path is invalid")
	}
	lowerRaw := strings.ToLower(raw)
	if raw == "" || relative.IsAbs() || relative.Host != "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || relative.RawQuery != "" || relative.Fragment != "" {
		return nil, fmt.Errorf("path must be relative to the configured base_url")
	}
	if strings.Contains(relative.Path, `\`) || strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") {
		return nil, fmt.Errorf("path escape outside configured base_url refused")
	}
	for _, segment := range strings.Split(relative.Path, "/") {
		if segment == "." || segment == ".." {
			return nil, fmt.Errorf("path escape outside configured base_url refused")
		}
	}
	root := *base
	root.Path = strings.TrimSuffix(root.Path, "/") + "/"
	root.RawPath = ""
	target := root.ResolveReference(relative)
	if err := validateResolvedServiceTarget(&root, target); err != nil {
		return nil, err
	}
	return target, nil
}

func parseServiceURL(raw string) (*url.URL, error) {
	value, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || value == nil || !value.IsAbs() || value.Host == "" || (value.Scheme != "http" && value.Scheme != "https") || value.User != nil {
		return nil, fmt.Errorf("absolute HTTP(S) URL without embedded credentials is required")
	}
	return value, nil
}

func parseOptionalAbsoluteServiceURL(raw string) (*url.URL, bool, error) {
	value, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, false, fmt.Errorf("path is invalid")
	}
	if !value.IsAbs() {
		return nil, false, nil
	}
	value, err = parseServiceURL(raw)
	return value, true, err
}

func credentialHostMismatch(serviceName, registeredHost, requestedHost string) error {
	return fmt.Errorf("service %q credential host mismatch: registered host %q, requested host %q", serviceName, registeredHost, requestedHost)
}

func validateResolvedServiceTarget(base, target *url.URL) error {
	if target.Scheme != base.Scheme || !strings.EqualFold(target.Host, base.Host) || !strings.HasPrefix(target.Path, base.Path) {
		return fmt.Errorf("path escape outside configured base_url refused")
	}
	return nil
}

func addServiceQuery(target *url.URL, raw any) error {
	if raw == nil {
		return nil
	}
	values, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("query must be an object")
	}
	query := target.Query()
	for key, value := range values {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("query names cannot be empty")
		}
		switch item := value.(type) {
		case []any:
			for _, element := range item {
				encoded, err := serviceScalar(element)
				if err != nil {
					return fmt.Errorf("query.%s: %w", key, err)
				}
				query.Add(key, encoded)
			}
		default:
			encoded, err := serviceScalar(item)
			if err != nil {
				return fmt.Errorf("query.%s: %w", key, err)
			}
			query.Add(key, encoded)
		}
	}
	target.RawQuery = query.Encode()
	return nil
}

func serviceScalar(value any) (string, error) {
	switch item := value.(type) {
	case string:
		return item, nil
	case float64:
		return strconv.FormatFloat(item, 'g', -1, 64), nil
	case bool:
		return strconv.FormatBool(item), nil
	case nil:
		return "", nil
	default:
		return "", fmt.Errorf("values must be strings, numbers, booleans, null, or arrays of those")
	}
}

func allowedServiceHeaders(service config.Service) []string {
	names := make([]string, 0, len(serviceRequestHeaders)+len(service.AllowedHeaders))
	for name := range serviceRequestHeaders {
		names = append(names, name)
	}
	for _, name := range service.AllowedHeaders {
		canonical := http.CanonicalHeaderKey(name)
		if !strings.EqualFold(canonical, "Authorization") && !strings.EqualFold(canonical, "Proxy-Authorization") && !slices.Contains(names, canonical) {
			names = append(names, canonical)
		}
	}
	sort.Strings(names)
	return names
}

func (c *CallService) headersDescription() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := []string{"String headers: " + strings.Join(allowedServiceHeaders(config.Service{}), ", ") + ". Credentials are service-owned."}
	for name, service := range c.services {
		if len(service.AllowedHeaders) != 0 {
			lines = append(lines, name+": "+strings.Join(allowedServiceHeaders(service), ", "))
		}
	}
	sort.Strings(lines[1:])
	return strings.Join(lines, "\n")
}

func parseServiceHeaders(raw any, service config.Service) (http.Header, error) {
	headers := http.Header{}
	if raw == nil {
		return headers, nil
	}
	values, ok := raw.(map[string]any)
	if text, quoted := raw.(string); quoted {
		ok = json.Unmarshal([]byte(text), &values) == nil && values != nil
	}
	if !ok {
		return nil, failuref(FailureInvalidArgs, "headers must be an object or a string containing a valid JSON object")
	}
	allowed := allowedServiceHeaders(service)
	for name, rawValue := range values {
		canonical := http.CanonicalHeaderKey(strings.TrimSpace(name))
		if !slices.Contains(allowed, canonical) {
			return nil, failuref(FailureDenied, "header %q is not allowed; Authorization is always configured by the service; allowed headers: %s", name, strings.Join(allowed, ", "))
		}
		value, ok := rawValue.(string)
		if !ok || strings.ContainsAny(value, "\r\n") {
			return nil, failuref(FailureInvalidArgs, "header %q must be a single-line string", name)
		}
		headers.Set(canonical, value)
	}
	return headers, nil
}

// serviceClient is the request's client. when a credential is attached, a
// redirect that leaves the approved ORIGIN — another scheme, another port, another host —
// is refused rather than followed, because the credential travels with the redirect.
// The host-only rule stays for a connector with no credential.
func (c *CallService) serviceClient(service config.Service, credentialHost, credentialOrigin string) *http.Client {
	c.mu.Lock()
	client := c.testClient
	c.mu.Unlock()
	if client == nil {
		client = &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	} else {
		copied := *client
		client = &copied
	}
	client.Timeout = time.Duration(service.TimeoutS) * time.Second
	client.CheckRedirect = nil
	if credentialOrigin != "" {
		client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
			if err := credential.AllowsOrigin(credentialOrigin, request.URL); err != nil {
				return fmt.Errorf("the redirect was not followed: %w", err)
			}
			return nil
		}
		return client
	}
	if credentialHost != "" {
		client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
			if !strings.EqualFold(request.URL.Host, credentialHost) {
				return credentialHostMismatch("redirect", credentialHost, request.URL.Host)
			}
			return nil
		}
	}
	return client
}

func readServiceWindow(body io.Reader, offset, limit int) (byteWindow, error) {
	if offset > 1 {
		skipped, err := io.CopyN(io.Discard, body, int64(offset-1))
		if err != nil {
			return byteWindow{}, fmt.Errorf("offset %d exceeds response body byte length %d", offset, skipped)
		}
	}
	data, err := io.ReadAll(io.LimitReader(body, int64(limit+utf8.UTFMax)))
	if err != nil {
		return byteWindow{}, fmt.Errorf("read service response: %w", err)
	}
	end := 0
	for end < len(data) && end < limit {
		runeValue, width := utf8.DecodeRune(data[end:])
		if runeValue == utf8.RuneError && width == 1 {
			return byteWindow{}, fmt.Errorf("response body is not valid UTF-8 at byte offset %d", offset+end)
		}
		if end+width > limit {
			break
		}
		end += width
	}
	if len(data) > 0 && end == 0 {
		_, width := utf8.DecodeRune(data)
		return byteWindow{}, fmt.Errorf("limit %d is too small for the %d-byte UTF-8 rune at offset %d", limit, width, offset)
	}
	more := len(data) > end
	window := byteWindow{Content: string(data[:end]), Offset: offset, Bytes: end, More: more}
	if window.More {
		window.NextOffset = offset + end
	}
	return window, nil
}

func selectedServiceHeaders(headers http.Header) map[string]string {
	selected := map[string]string{}
	for _, name := range serviceResponseHeaders {
		if value := headers.Get(name); value != "" {
			selected[strings.ToLower(name)] = value
		}
	}
	return selected
}

// capturedRange keeps the bytes it passes whose position falls in [from, to).
type capturedRange struct {
	reader   io.Reader
	pos      int
	from, to int
	kept     []byte
}

func (c *capturedRange) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	for index := max(0, c.from-c.pos); index < n && c.pos+index < c.to; index++ {
		c.kept = append(c.kept, p[index])
	}
	c.pos += n
	return n, err
}

// coverCutSecrets replaces, inside a window that starts at `at` within around, every
// byte of a secret found in around — including one the window's edges cut.
func coverCutSecrets(window string, around []byte, at int, secrets []string) string {
	masked := make([]bool, len(window))
	for _, secret := range secrets {
		for start := 0; secret != "" && start < len(around); {
			found := bytes.Index(around[start:], []byte(secret))
			if found < 0 {
				break
			}
			found += start
			for index := max(found, at); index < min(found+len(secret), at+len(window)); index++ {
				masked[index-at] = true
			}
			start = found + 1
		}
	}
	var out strings.Builder
	for index := 0; index < len(window); {
		if !masked[index] {
			out.WriteByte(window[index])
			index++
			continue
		}
		out.WriteString("[redacted]")
		for index < len(window) && masked[index] {
			index++
		}
	}
	return out.String()
}

func serviceSecretValues(authorization, token string) []string {
	values := []string{authorization, token}
	if encoded, ok := strings.CutPrefix(authorization, "Basic "); ok {
		req := http.Request{Header: http.Header{"Authorization": []string{authorization}}}
		if user, pass, ok := req.BasicAuth(); ok {
			values = append(values, encoded, user+":"+pass, user, pass)
		}
	}
	return values
}

func redactServiceCredential(value, authorization, token string) string {
	if authorization != "" {
		value = strings.ReplaceAll(value, authorization, "[redacted]")
	}
	if token != "" {
		value = strings.ReplaceAll(value, token, "[redacted]")
	}
	return value
}

func methodAllowed(method string, allowed []string) bool {
	for _, candidate := range allowed {
		if strings.EqualFold(strings.TrimSpace(candidate), method) {
			return true
		}
	}
	return false
}

func requiredString(args map[string]any, key string) (string, bool) {
	value, ok := args[key].(string)
	value = strings.TrimSpace(value)
	return value, ok && value != ""
}

// the imported document, the operations it offers, and the call ---

// enabledOperations reads the connector's snapshot, checks it against the hash recorded
// when the operator approved it, and returns the operations he enabled. (g): a snapshot
// that no longer matches refuses the connector's operations with one line, because a
// document changed on disk is a document nobody approved.
func (c *CallService) enabledOperations(name string, service config.Service) ([]ServiceOperation, error) {
	imported := service.OpenAPI
	if imported == nil {
		return nil, fmt.Errorf("service %q has no imported document", name)
	}
	raw, err := os.ReadFile(imported.Snapshot)
	if err != nil {
		return nil, fmt.Errorf("service %q: its approved document is unreadable, so its operations are refused", name)
	}
	if digest := DocumentDigest(raw); !strings.EqualFold(digest, imported.SHA256) {
		return nil, fmt.Errorf("service %q: its approved document has changed since it was approved, so its operations are refused; import it again", name)
	}
	document, err := ParseServiceDocument(raw)
	if err != nil {
		return nil, fmt.Errorf("service %q: %w", name, err)
	}
	return document.Enabled(imported.Operations)
}

// operationArgs turns {service, operation, params} into the ordinary {service, method,
// path, query, body} call, and refuses everything the document does not offer.
func (c *CallService) operationArgs(name string, service config.Service, args map[string]any) (map[string]any, error) {
	operations, err := c.enabledOperations(name, service)
	if err != nil {
		return nil, err
	}
	offered := []string{}
	for _, operation := range operations {
		offered = append(offered, operation.ID)
	}
	wanted, _ := args["operation"].(string)
	wanted = strings.TrimSpace(wanted)
	if wanted == "" {
		return nil, fmt.Errorf("service %q answers only its imported operations: %s", name, strings.Join(offered, ", "))
	}
	var chosen *ServiceOperation
	for index := range operations {
		if operations[index].ID == wanted {
			chosen = &operations[index]
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("service %q offers no operation %q; it offers %s", name, wanted, strings.Join(offered, ", "))
	}
	params := map[string]any{}
	if raw, present := args["params"]; present && raw != nil {
		values, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("params must be an object")
		}
		params = values
	}
	path, query, body, err := chosen.Fill(params)
	if err != nil {
		return nil, err
	}
	rewritten := map[string]any{"service": name, "method": chosen.Method, "path": strings.TrimPrefix(path, "/")}
	if len(query) > 0 {
		values := map[string]any{}
		for key := range query {
			values[key] = query.Get(key)
		}
		rewritten["query"] = values
	}
	if len(body) > 0 {
		rewritten["body"] = body
	}
	for _, carried := range []string{"offset", "limit", "headers"} {
		if value, present := args[carried]; present {
			rewritten[carried] = value
		}
	}
	accept, _ := args["accept"].(string)
	accept = strings.ToLower(strings.TrimSpace(accept))
	if accept != "" {
		if !containsString(chosen.ResponseTypes, accept) {
			return nil, fmt.Errorf("operation %s does not declare %s; it declares %s", chosen.ID, accept, strings.Join(chosen.ResponseTypes, ", "))
		}
		headers, _ := rewritten["headers"].(map[string]any)
		if headers == nil {
			headers = map[string]any{}
		}
		headers["Accept"] = accept
		rewritten["headers"] = headers
	}
	return rewritten, nil
}

// operationsDescription is what the model reads in the tool's own definition.
func (c *CallService) operationsDescription() string {
	c.mu.Lock()
	names := make([]string, 0, len(c.services))
	services := make(map[string]config.Service, len(c.services))
	for name, service := range c.services {
		if service.OpenAPI != nil {
			names = append(names, name)
			services[name] = service
		}
	}
	c.mu.Unlock()
	if len(names) == 0 {
		return "Operation name, for a service that has imported an OpenAPI document"
	}
	sort.Strings(names)
	lines := []string{"Operation name for a service that has imported an OpenAPI document. Such a service answers ONLY these operations, called with params rather than method and path:"}
	for _, name := range names {
		operations, err := c.enabledOperations(name, services[name])
		if err != nil {
			lines = append(lines, fmt.Sprintf("%s: unavailable — %v", name, err))
			continue
		}
		for _, operation := range operations {
			lines = append(lines, name+"."+operation.Line())
		}
	}
	return strings.Join(lines, "\n")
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
