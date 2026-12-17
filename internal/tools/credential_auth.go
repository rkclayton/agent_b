package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"harness/internal/credential"
	"harness/internal/identity"
	"harness/internal/session"
)

type loginSourceKey struct{}

type credentialApprovalKey struct{}
type credentialSetupKey struct{}
type credentialSetupRetriedKey struct{}
type credentialWatchKey struct{}
type credentialRequestKey struct{}
type directSSHKey struct{}
type selectedSSHLoginKey struct{}

var passwordIncompatibleSSHOption = regexp.MustCompile(`(?i)(?:^|\s)-o\s*['"]?(?:batchmode\s*=\s*yes|passwordauthentication\s*=\s*no|preferredauthentications\s*=\s*publickey)(?:['"\s]|$)`)

// DirectSSHCommand identifies the ordinary SSH shell entry point.
func DirectSSHCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "&" {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	binary := strings.ToLower(filepath.Base(strings.Trim(words[0], "\"'")))
	return binary == "ssh" || binary == "ssh.exe"
}

// WithCredentialRequest carries the typed desktop submission for this run.
func WithCredentialRequest(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, credentialRequestKey{}, text)
}

func credentialSystemMentioned(ctx context.Context, system string) bool {
	if len(system) > 512 || credential.ValidateVaultName(system) != nil {
		return false
	}
	request, _ := ctx.Value(credentialRequestKey{}).(string)
	mention := regexp.MustCompile(`(?i)(^|[^\pL\pN_.-])` + regexp.QuoteMeta(system) + `($|[^\pL\pN_.-]|\.(?:\s|$))`)
	return mention.MatchString(request)
}

func selectedPasswordLogin(ctx context.Context, vault *credential.Vault, command string, raw any) (string, *CallDetail) {
	selection, _ := raw.(map[string]any)
	system, _ := selection["system"].(string)
	name, _ := selection["name"].(string)
	if !DirectSSHCommand(command) || name == "" {
		// rules: Explicit password login selection
		return "", &CallDetail{Err: errors.New("select a saved password login for a direct SSH connection")}
	}
	if _, approvedPath := ctx.Value(credentialApprovalKey{}).(func(context.Context, credential.Entry, string) error); !approvedPath || vault == nil {
		// rules: Password login approval unavailable
		return "", &CallDetail{Err: errors.New("the credential approval path is unavailable")}
	}
	entries, _, err := vault.FindBySystem(system)
	if err != nil {
		return "", &CallDetail{Err: errors.New("could not read saved credential metadata")}
	}
	for _, entry := range entries {
		if entry.Kind == "login" && entry.Name == name {
			if passwordIncompatibleSSHOption.MatchString(command) {
				// rules: SSH password options conflict
				return "", &CallDetail{
					Err:      errors.New("SSH options disable password login. Allow password authentication or use an authorized key."),
					Metadata: map[string]any{"ssh_authentication": map[string]string{"state": "local_conflict", "reason": "password_disabled"}},
				}
			}
			return name, nil
		}
	}
	// rules: Explicit password login selection
	return "", &CallDetail{Err: errors.New("the selected password login is unavailable for the requested system")}
}

func (c *CallService) lookupCredential(ctx context.Context, item *session.Session, args map[string]any) CallDetail {
	if len(args) != 1 {
		// rules: Credential lookup scope
		return CallDetail{Err: errors.New("use credential_lookup by itself")}
	}
	system, _ := args["credential_lookup"].(string)
	system = strings.TrimSpace(system)
	if len(system) > 512 || credential.ValidateVaultName(system) != nil {
		// rules: Credential lookup scope
		return CallDetail{Err: errors.New("enter a single system name")}
	}
	if item == nil || item.Role != "b" || item.ReadGrant != "" || !credentialSystemMentioned(ctx, system) {
		// rules: Credential lookup scope
		return CallDetail{Err: errors.New("credential lookup requires a system named in the current desktop request"), Metadata: map[string]any{"class": "denied"}}
	}
	vault := c.currentVault()
	if vault == nil {
		return CallDetail{Err: errors.New("the credential store is unavailable")}
	}
	entries, more, err := vault.FindBySystem(system)
	if err != nil {
		return CallDetail{Err: errors.New("could not read saved credential metadata")}
	}
	result := struct {
		Matches  []json.RawMessage `json:"matches"`
		More     bool              `json:"more"`
		SSHHosts []string          `json:"ssh_hosts,omitempty"`
	}{Matches: []json.RawMessage{}, More: more}
	const metadataLimit = 4096
	used := 0
	for _, entry := range entries {
		use, scheme := "Web API", entry.Scheme
		switch entry.Kind {
		case "login":
			use, scheme = "SSH", "password"
		case "entra", "google":
			use, scheme = "Account sign-in", entry.Kind
		case "key":
			if scheme == "" {
				scheme = "bearer"
			}
			if entry.Scheme == "" && entry.Header != "" {
				scheme = "header"
			}
		default:
			continue
		}
		row, _ := json.Marshal(map[string]any{"name": entry.Name, "use": use, "scheme": scheme, "destinations": entry.Destinations()})
		if used+len(row)+1 > metadataLimit {
			result.More = true
			break
		}
		result.Matches = append(result.Matches, row)
		used += len(row) + 1
	}
	for _, host := range credential.SSHHosts(system) {
		if len(result.SSHHosts) == 8 || used+len(host.Name)+4 > metadataLimit {
			result.More = true
			break
		}
		result.SSHHosts = append(result.SSHHosts, host.Name)
		used += len(host.Name) + 4
	}
	body, _ := json.Marshal(result)
	return CallDetail{Content: string(body), Untrusted: true}
}

type CredentialNeeded struct {
	Kind, Origin, Name string
	ServiceSignIn      bool
}

func (e *CredentialNeeded) Error() string {
	if e.ServiceSignIn {
		return e.Origin + " needs its own sign-in"
	}
	message := "credential needed · " + e.Kind + " · " + e.Origin
	if e.Kind == "entra" || e.Kind == "google" {
		message += " · sign in in Settings"
	}
	return message
}

func WithCredentialSetup(ctx context.Context, wait func(context.Context, *CredentialNeeded, <-chan struct{}) error) context.Context {
	return context.WithValue(ctx, credentialSetupKey{}, wait)
}

func awaitCredential(ctx context.Context, needed *CredentialNeeded, changes <-chan struct{}) bool {
	wait, ok := ctx.Value(credentialSetupKey{}).(func(context.Context, *CredentialNeeded, <-chan struct{}) error)
	return ok && changes != nil && ctx.Value(credentialSetupRetriedKey{}) == nil && wait(ctx, needed, changes) == nil
}

func watchCredential(ctx context.Context, kind, name, origin string) {
	if watch, ok := ctx.Value(credentialWatchKey{}).(func(string, string, string)); ok && ctx.Value(credentialSetupRetriedKey{}) == nil {
		watch(kind, name, origin)
	}
}

func (c *CallService) microsoftAuthorization(ctx context.Context, origin string, binding credential.Entry) (string, string, error) {
	needed := &CredentialNeeded{Kind: "microsoft", Origin: origin, Name: credential.MicrosoftName}
	if binding.Name == "" {
		return "", "", needed
	}
	needed.Name = binding.Name
	watchCredential(ctx, "entra", binding.Name, origin)
	c.mu.Lock()
	provider, _ := c.providers["entra"].(interface {
		TokenForOrigin(context.Context, string, string) (string, error)
	})
	c.mu.Unlock()
	if provider == nil {
		return "", "", needed
	}
	if err := approveCredential(ctx, binding, origin); err != nil {
		return "", "", err
	}
	value, err := provider.TokenForOrigin(ctx, binding.Name, origin)
	if err != nil {
		return "", "", needed
	}
	return bearerAuthorization(value)
}

// WithCredentialApproval installs the runner's existing approval gate for this call.
func WithCredentialApproval(ctx context.Context, ask func(context.Context, credential.Entry, string) error) context.Context {
	return context.WithValue(ctx, credentialApprovalKey{}, ask)
}
func approveCredential(ctx context.Context, entry credential.Entry, destination string) error {
	if ask, ok := ctx.Value(credentialApprovalKey{}).(func(context.Context, credential.Entry, string) error); ok {
		return ask(ctx, entry, destination)
	}
	return nil
}
func approveStoredCredential(ctx context.Context, vault *credential.Vault, name, destination string) error {
	if _, ok := ctx.Value(credentialApprovalKey{}).(func(context.Context, credential.Entry, string) error); !ok {
		return nil
	}
	if vault == nil {
		return fmt.Errorf("credential %s not approved: store unavailable", name)
	}
	entry, err := vault.Lookup(name)
	if err != nil {
		return err
	}
	if destination == "" {
		destination = entry.Origin
	}
	if target, parseErr := url.Parse(destination); parseErr == nil && entry.Allows(target) == nil {
		recordMatchedCredential(ctx, entry)
	}
	return approveCredential(ctx, entry, destination)
}

func WithLoginSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, loginSourceKey{}, source)
}

type loginCall interface {
	Environment() []string
	Arm(int)
	Close()
	Result(CallDetail) CallDetail
}

var newLoginCall func(context.Context, *credential.Vault, *lockedBuffer) (loginCall, error)
var SSHAskpassMain = func() bool { return false }

func (s *Shell) SetLoginVault(v *credential.Vault) { s.mu.Lock(); s.loginVault = v; s.mu.Unlock() }

type TokenProvider = identity.TokenProvider

func (c *CallService) SetTokenProvider(scheme string, provider TokenProvider) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.providers[strings.ToLower(strings.TrimSpace(scheme))] = provider
}

// AUTH PROVIDERS, behind one seam. A provider is asked for a credential for
// one request and answers with a header, or refuses. It never decides where the request
// may go — DESTINATION ENFORCEMENT does that, in internal/credential, and every provider
// passes through it. Stage 2 adds a signed-in provider here and changes
// nothing else.

// credentialHeader is what a provider returns: one header, and the secret itself so the
// scrubber can take it back out of anything the service reflects.
type credentialHeader struct {
	name   string
	value  string
	secret string
}

// SetVault gives the tool the named-credential store. Nil means no `stored:` connector
// can be used, which is what a build with no data root has.
func (c *CallService) SetVault(vault *credential.Vault) {
	c.mu.Lock()
	c.vault = vault
	c.mu.Unlock()
}

func (c *CallService) currentVault() *credential.Vault {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vault
}

// storedCredential is the stored-key provider. The binding decides BOTH the header and
// the destination, and the destination is checked before the secret is read out of the
// store — so a call to the wrong origin never decrypts anything.
func (c *CallService) storedCredential(ctx context.Context, name string, target *url.URL) (credentialHeader, error) {
	vault := c.currentVault()
	if vault == nil {
		return credentialHeader{}, fmt.Errorf("auth_error: no credential store is available")
	}
	credentialName := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "stored:"))
	watchCredential(ctx, "key", credentialName, credential.OriginOf(target))
	binding, err := vault.Lookup(credentialName)
	if err != nil {
		if origin := credential.OriginOf(target); origin != "" {
			return credentialHeader{}, &CredentialNeeded{Kind: "key", Origin: origin, Name: credentialName}
		}
		return credentialHeader{}, fmt.Errorf("auth_error: no credential named %q is stored; add it in Settings → Security", credentialName)
	}
	if binding.Kind != "key" {
		return credentialHeader{}, fmt.Errorf("auth_error: %q is not a stored key", credentialName)
	}
	if err := binding.Allows(target); err != nil {
		return credentialHeader{}, fmt.Errorf("auth_error: %w", err)
	}
	recordMatchedCredential(ctx, binding)
	if err := approveCredential(ctx, binding, target.String()); err != nil {
		return credentialHeader{}, err
	}
	secret, password, err := vault.KeyForRequest(binding, target)
	if err != nil {
		return credentialHeader{}, &CredentialNeeded{Kind: "key", Origin: credential.OriginOf(target), Name: credentialName}
	}
	if binding.Scheme == "basic" {
		req := http.Request{Header: make(http.Header)}
		req.SetBasicAuth(secret, password)
		return credentialHeader{name: "Authorization", value: req.Header.Get("Authorization"), secret: secret}, nil
	}
	if binding.Header == "" {
		return credentialHeader{name: "Authorization", value: "Bearer " + secret, secret: secret}, nil
	}
	return credentialHeader{name: binding.Header, value: secret, secret: secret}, nil
}

// approvedOrigin is the origin a connector's own base_url names, which is what a helper's
// output and a stored key are both held to when no other binding says otherwise.
func approvedOrigin(baseURL string) (string, error) {
	return credential.NormalizeOrigin(baseURL)
}

// enforceDestination is the one gate every credential passes through. It is called with
// the request's target before any credential is acquired, so a refusal costs nothing and
// reveals nothing.
func enforceDestination(origin string, target *url.URL) error {
	if err := credential.AllowsOrigin(origin, target); err != nil {
		return fmt.Errorf("auth_error: %w", err)
	}
	return nil
}
