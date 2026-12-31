package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/failure"
	"harness/internal/session"
)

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
			detail.Content += "; its Entra definition was stored—ask the user to complete sign-in in Settings › Keys and sign-ins"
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
		} else if requestedPath == "" || requestedPath == "/" {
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
		detail.Err = fmt.Errorf("call_service refused the agent_b listener %s", target.Host)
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
	detail.UserContext = operatorContext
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
		if receipt.RedirectWithheld {
			class = FailureDenied
			detail.Err = &toolFailure{class, detail.Err}
		} else {
			detail.Err = failuref(class, "%w. %s", detail.Err, networkCause(err).Next)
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
			detail.Err = declareCause(saveErr, FailureInternal)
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
	for name, values := range headers {
		if CredentialHeader(name) { // one the model typed itself
			secrets = append(secrets, values...)
		}
	}
	pad := 0
	for _, secret := range secrets {
		pad = max(pad, len(secret)-1)
	}
	around := &capturedRange{reader: response.Body, from: max(0, offset-1-pad), to: offset - 1 + limit + utf8.UTFMax + pad}
	window, err := readServiceWindow(around, offset, limit)
	if err != nil {
		cause := networkCause(err)
		detail.Err = failuref(cause.Class, "Read service response: %w. %s", err, cause.Next)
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
		result["next_step"] = failure.HTTP(response.StatusCode).Next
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
