package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/quietproc"
	"harness/internal/session"
)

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
			if several, ok := provider.(interface {
				Origins(string) ([]string, error)
			}); ok {
				origins, err := several.Origins(strings.TrimSpace(reference))
				if err != nil {
					return "", "", nil, false, fmt.Errorf("auth_error: %w", err)
				}
				if slices.Contains(origins, credential.OriginOf(target)) {
					bound = credential.OriginOf(target)
				}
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

// CredentialHeader says whether a header's name is a credential's (item 3dc). Only such a
// header, and what a stored credential supplied, is hidden from a chat; every other header
// is kept as the model typed it. An idempotency key is a retry's label, not a secret.
func CredentialHeader(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "idempotency-key" {
		return false
	}
	return slices.ContainsFunc([]string{"authorization", "cookie", "key", "token", "secret", "password", "session", "signature"}, func(word string) bool {
		return strings.Contains(name, word)
	})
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
