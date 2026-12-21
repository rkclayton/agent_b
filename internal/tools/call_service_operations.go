package tools

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"

	"harness/internal/config"
	"harness/internal/credential"
)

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
