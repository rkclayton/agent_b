package credential

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// SSHHost is the read-only part of an OpenSSH host definition that Settings can show.
type SSHHost struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	User    string `json:"user,omitempty"`
	Port    int    `json:"port"`
	KeyFile string `json:"key_file,omitempty"`
}

var explicitSSHHost = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,253}$`)

func SSHHosts(system string) []SSHHost {
	home, _ := os.UserHomeDir()
	if home == "" {
		return []SSHHost{}
	}
	return sshHosts(filepath.Join(home, ".ssh"), system)
}

func sshHosts(root, system string) []SSHHost {
	type option struct {
		conditions [][]string
		key, value string
	}
	var options []option
	names := map[string]bool{}
	files := map[string]bool{}
	var read func(string, [][]string, int)
	read = func(filename string, conditions [][]string, depth int) {
		resolved, err := filepath.EvalSymlinks(filename)
		if err != nil || depth > 6 || len(files) == 32 || files[resolved] {
			return
		}
		info, err := os.Stat(resolved)
		base := strings.ToLower(filepath.Base(resolved))
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 || strings.HasPrefix(base, "id_") || strings.HasPrefix(base, "known_hosts") || strings.HasPrefix(base, "authorized_keys") {
			return
		}
		files[resolved] = true
		f, err := os.Open(resolved)
		if err != nil {
			return
		}
		defer f.Close()
		var header [11]byte
		n, _ := io.ReadFull(f, header[:])
		if string(header[:n]) == "-----BEGIN " || string(header[:n]) == "PuTTY-User-" {
			return
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return
		}
		var currentPatterns []string
		active := true
		scanner := bufio.NewScanner(io.LimitReader(f, 64<<10))
		for scanner.Scan() && len(options) < 2048 {
			words := sshConfigWords(scanner.Text())
			if len(words) < 2 {
				continue
			}
			key, value := strings.ToLower(words[0]), strings.Join(words[1:], " ")
			if value == "" || len(value) > 1024 || strings.IndexFunc(value, func(char rune) bool { return char != '\t' && unicode.IsControl(char) }) >= 0 {
				continue
			}
			scope := conditions
			if len(currentPatterns) != 0 {
				scope = append(slices.Clone(conditions), currentPatterns)
			}
			switch key {
			case "host":
				active, currentPatterns = true, words[1:]
				for _, name := range currentPatterns {
					if len(names) < 128 && explicitSSHHost.MatchString(name) && sshHostMatches(name, conditions) && sshHostMatches(name, [][]string{currentPatterns}) {
						names[strings.ToLower(name)] = true
					}
				}
			case "match":
				active, currentPatterns = strings.EqualFold(value, "all"), nil
			case "include":
				if active {
					for _, pattern := range words[1:] {
						pattern = strings.ReplaceAll(pattern, "\\", "/")
						if homePath, ok := strings.CutPrefix(pattern, "~/"); ok {
							pattern = filepath.Join(filepath.Dir(root), filepath.FromSlash(homePath))
						} else if !filepath.IsAbs(pattern) {
							pattern = filepath.Join(root, filepath.FromSlash(pattern))
						}
						paths, _ := filepath.Glob(pattern)
						for _, match := range paths {
							read(match, scope, depth+1)
							if len(files) == 32 {
								break
							}
						}
					}
				}
			case "hostname", "user", "port", "identityfile":
				if active {
					options = append(options, option{scope, key, value})
				}
			}
		}
	}
	read(filepath.Join(root, "config"), nil, 0)
	result := []SSHHost{}
	query := sshHostSearchKey(system)
	for name := range names {
		host := SSHHost{Name: name}
		for _, setting := range options {
			if !sshHostMatches(name, setting.conditions) {
				continue
			}
			switch setting.key {
			case "hostname":
				if host.Address == "" {
					host.Address = strings.ReplaceAll(setting.value, "%h", name)
				}
			case "user":
				if host.User == "" {
					host.User = setting.value
				}
			case "port":
				if host.Port == 0 {
					host.Port, _ = strconv.Atoi(setting.value)
				}
			case "identityfile":
				if host.KeyFile == "" {
					host.KeyFile = filepath.Base(strings.ReplaceAll(setting.value, "\\", "/"))
				}
			}
		}
		if host.Address == "" {
			host.Address = name
		}
		if host.Port < 1 || host.Port > 65535 {
			host.Port = 22
		}
		if query == "" || strings.Contains(sshHostSearchKey(host.Name), query) || strings.Contains(sshHostSearchKey(host.Address), query) {
			result = append(result, host)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func sshConfigWords(line string) []string {
	var words []string
	var word strings.Builder
	var quote rune
	for _, char := range line {
		if char == quote {
			quote = 0
		} else if quote != 0 {
			word.WriteRune(char)
		} else if char == '"' || char == '\'' {
			quote = char
		} else if char == '#' {
			break
		} else if char == '=' && len(words) == 1 && word.Len() == 0 {
			continue
		} else if unicode.IsSpace(char) || (len(words) == 0 && char == '=') {
			if word.Len() != 0 {
				words = append(words, word.String())
				word.Reset()
			}
		} else {
			word.WriteRune(char)
		}
	}
	if word.Len() != 0 && quote == 0 {
		words = append(words, word.String())
	}
	return words
}

func sshHostSearchKey(value string) string {
	return strings.Map(func(char rune) rune {
		if unicode.IsLetter(char) || unicode.IsDigit(char) {
			return unicode.ToLower(char)
		}
		return -1
	}, value)
}

func sshHostMatches(name string, conditions [][]string) bool {
	for _, patterns := range conditions {
		matched := false
		for _, pattern := range patterns {
			word, exclude := strings.CutPrefix(strings.ToLower(pattern), "!")
			if match, _ := path.Match(word, strings.ToLower(name)); match {
				if exclude {
					return false
				}
				matched = true
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// STORAGE, and only storage. A vault credential is kept exactly the way
// this package already keeps a model connection's key — one DPAPI blob per name under the
// operator data root, user scope, written through the same Store — and the vault adds
// only the plain record of what each one is for: its origin, the header it is sent as,
// and when it was stored. The record never holds a value; the value never leaves this
// package except through Secret(), which the auth provider calls and nothing else.
//
// (j) is the honest part: DPAPI at user scope protects these at rest and from other users
// of this machine. It does NOT isolate them from code running as the same Windows user.
// SECURITY.md says so in those words.

const (
	vaultFilePrefix = ".agentb-credential-"
	recordFile      = ".agentb-credentials.json"
	MicrosoftClient = "04b07795-8ddb-461a-bbee-02f9e1bf7b46"
	MicrosoftName   = "microsoft"
)

// Entry is what Settings lists and what a binding is checked against. There is no value
// in it, by construction: a listing cannot leak what it does not carry.
type Entry struct {
	Scheme    string   `json:"scheme,omitempty"`
	SecretID  string   `json:"secret_id,omitempty"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Provider  string   `json:"provider,omitempty"`
	Origin    string   `json:"origin"`
	Origins   []string `json:"origins,omitempty"`
	Header    string   `json:"header,omitempty"`
	StoredAt  string   `json:"stored_at"`
	Microsoft bool     `json:"microsoft,omitempty"`
}

func (e Entry) Destinations() []string {
	if len(e.Origins) != 0 {
		return e.Origins
	}
	return []string{e.Origin}
}

func (e Entry) Allows(target *url.URL) error {
	if origin := OriginOf(target); strings.HasPrefix(origin, "https://") && slices.Contains(e.Destinations(), origin) {
		return nil
	}
	return AllowsOrigin(e.Origin, target)
}

type EntraDefinition struct {
	Tenant   string   `json:"tenant"`
	ClientID string   `json:"client_id"`
	Scopes   []string `json:"scopes"`
}

type GoogleDefinition struct {
	ClientID     string   `json:"client_id"`
	ClientSecret string   `json:"client_secret"`
	Scopes       []string `json:"scopes"`
}

// Vault is the named-credential store under one data root.
type Vault struct {
	root             string
	mu               sync.Mutex
	logins           map[string]Entry
	secretReads      atomic.Uint64
	entries          map[string]Entry
	waiting          map[chan struct{}]credentialDestination
	byOrigin         map[string]Entry
	defaultMicrosoft Entry
	lookupNames      []string
}

func NewVault(dataRoot string) *Vault {
	if dataRoot == "" {
		dataRoot = "."
	}
	return &Vault{root: dataRoot, waiting: make(map[chan struct{}]credentialDestination)}
}

type credentialDestination struct{ kind, name, origin string }

// Changes subscribes before the call checks readiness. Releasing the
// subscription removes it even when the tool finishes without waiting.
func (v *Vault) Changes(kind, name, origin string) (<-chan struct{}, func()) {
	if kind == "login" {
		origin = normalizeStoredLoginAddress(origin)
	}
	changed := make(chan struct{})
	v.mu.Lock()
	v.waiting[changed] = credentialDestination{kind, name, origin}
	v.mu.Unlock()
	return changed, func() {
		v.mu.Lock()
		delete(v.waiting, changed)
		v.mu.Unlock()
	}
}

// NotifyChanged is called only after a credential is saved or sign-in succeeds.
func (v *Vault) NotifyChanged(name string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.waiting) == 0 {
		return
	}
	entry, err := v.lookup(name)
	if err != nil {
		return
	}
	for changed, wait := range v.waiting {
		if wait.kind != entry.Kind || (wait.name != "" && wait.name != entry.Name) {
			continue
		}
		if slices.Contains(entry.Destinations(), wait.origin) || (entry.Microsoft && MicrosoftScope(wait.origin) != "") {
			close(changed)
			delete(v.waiting, changed)
		}
	}
}

func (v *Vault) MatchHTTPS(origin string) (Entry, bool) {
	if !strings.HasPrefix(origin, "https://") {
		return Entry{}, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.byOrigin == nil {
		records, err := v.readRecords()
		if err != nil {
			return Entry{}, false
		}
		v.byOrigin = make(map[string]Entry)
		for _, entry := range records {
			if entry.Kind == "login" {
				continue
			}
			for _, address := range entry.Destinations() {
				if _, repeated := v.byOrigin[address]; repeated {
					v.byOrigin[address] = Entry{}
				} else {
					v.byOrigin[address] = entry
				}
			}
			if entry.Microsoft && (v.defaultMicrosoft.Name == "" || entry.Name == MicrosoftName || (v.defaultMicrosoft.Name != MicrosoftName && entry.Name < v.defaultMicrosoft.Name)) {
				v.defaultMicrosoft = entry
			}
		}
	}
	if entry, listed := v.byOrigin[origin]; listed {
		return entry, entry.Name != ""
	}
	if MicrosoftScope(origin) != "" && v.defaultMicrosoft.Name != "" {
		return v.defaultMicrosoft, true
	}
	return Entry{}, false
}

func checkDestinationBindings(records map[string]Entry, name string, origins []string) error {
	for _, origin := range origins {
		for other, entry := range records {
			if other != name && slices.Contains(entry.Destinations(), origin) {
				return &FieldError{"origin", fmt.Errorf("the address %s is already stored for %q", origin, other)}
			}
		}
	}
	return nil
}

const maxCredentialOrigins = 32

func normalizeCredentialOrigins(values []string, normalize func(string) (string, error)) ([]string, error) {
	if len(values) == 0 || len(values) > maxCredentialOrigins {
		return nil, fmt.Errorf("enter between 1 and %d addresses", maxCredentialOrigins)
	}
	origins := make([]string, 0, len(values))
	for _, value := range values {
		origin, err := normalize(value)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	return origins, nil
}

// SecretReads counts vault acquisitions without retaining names or values.
func (v *Vault) SecretReads() uint64 { return v.secretReads.Load() }

type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return e.Err.Error() }
func (e *FieldError) Unwrap() error { return e.Err }

func ValidateVaultName(name string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
		return &FieldError{"name", errors.New("Enter a name of up to 128 characters on one line.")}
	}
	return nil
}

func digestStore(root, prefix, name string) *Store {
	stem := fmt.Sprintf("%s%x", prefix, sha256.Sum256([]byte(name)))
	return &Store{path: filepath.Join(root, stem+".dpapi"), tempPrefix: stem + "-*"}
}

func (v *Vault) store(name string) (*Store, error) {
	if err := ValidateVaultName(name); err != nil {
		return nil, err
	}
	if !credentialName.MatchString(name) {
		return digestStore(v.root, ".agentb-credential.name-", name), nil
	}
	return &Store{
		path:       filepath.Join(v.root, vaultFilePrefix+name+".dpapi"),
		tempPrefix: vaultFilePrefix + name + "-*",
	}, nil
}

func (v *Vault) recordPath() string { return filepath.Join(v.root, recordFile) }

func (v *Vault) readRecords() (map[string]Entry, error) {
	raw, err := os.ReadFile(v.recordPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Entry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the credential record: %w", err)
	}
	records := map[string]Entry{}
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("the credential record is unreadable: %w", err)
	}
	for name, entry := range records {
		if entry.Kind == "sign-in" && (entry.Provider == "entra" || entry.Provider == "google") {
			entry.Kind = entry.Provider
		}
		if entry.Kind == "login" {
			entry.Origin = normalizeStoredLoginAddress(entry.Origin)
			for index, address := range entry.Origins {
				entry.Origins[index] = normalizeStoredLoginAddress(address)
			}
		}
		records[name] = entry
	}
	return records, nil
}

func (v *Vault) writeRecords(records map[string]Entry) error {
	v.logins = nil
	v.entries = nil
	v.byOrigin = nil
	v.defaultMicrosoft = Entry{}
	v.lookupNames = nil
	stored := make(map[string]Entry, len(records))
	for name, entry := range records {
		if entry.Kind == "entra" || entry.Kind == "google" {
			entry.Provider, entry.Kind = entry.Kind, "sign-in"
		}
		stored[name] = entry
	}
	raw, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(v.root, 0o755); err != nil {
		return err
	}
	temporary := v.recordPath() + ".tmp"
	if err := os.WriteFile(temporary, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, v.recordPath())
}

// Lookup reads metadata once per vault change, never decrypting a credential.
func (v *Vault) Lookup(name string) (Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.lookup(name)
}
func (v *Vault) lookup(name string) (Entry, error) {
	if v.entries == nil {
		records, err := v.readRecords()
		if err != nil {
			return Entry{}, err
		}
		v.entries = records
	}
	entry, ok := v.entries[name]
	if !ok {
		return Entry{}, fmt.Errorf("no credential named %q is stored", name)
	}
	return entry, nil
}

// Login metadata is indexed once; password requests read one DPAPI record.
func (v *Vault) loginIndex() error {
	if v.logins != nil {
		return nil
	}
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	v.logins = make(map[string]Entry)
	for _, entry := range records {
		if entry.Kind == "login" {
			for _, origin := range entry.Destinations() {
				v.logins[origin] = entry
			}
		}
	}
	return nil
}

func loginOrigin(user, host, port string) (string, error) {
	if port == "" {
		port = "22"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || user == "" || host == "" || strings.ContainsAny(user, "@\r\n\x00 /\\") || strings.ContainsAny(host, "@\r\n\x00 /\\") {
		return "", errors.New("a login needs a user, host and port from 1 to 65535")
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return user + "@" + strings.ToLower(host) + ":" + strconv.Itoa(n), nil
}

func normalizeStoredLoginAddress(raw string) string {
	user, target, hasUser := strings.Cut(raw, "@")
	portAt := strings.LastIndex(target, ":")
	if hasUser && portAt > 0 {
		if normalized, err := loginOrigin(user, target[:portAt], target[portAt+1:]); err == nil {
			return normalized
		}
	}
	return raw
}

func (v *Vault) PutLogin(name, user, host, port, password string) error {
	origin, err := loginOrigin(user, host, port)
	if err != nil {
		return err
	}
	return v.PutLoginOrigins(name, []string{origin}, password)
}

func (v *Vault) PutLoginOrigins(name string, values []string, password string) error {
	origins, err := normalizeCredentialOrigins(values, func(raw string) (string, error) {
		parsed, err := url.Parse("ssh://" + strings.TrimPrefix(strings.TrimSpace(raw), "ssh://"))
		if err != nil || parsed.User == nil || parsed.User.String() != parsed.User.Username() || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", errors.New("enter a login address as user@host or user@host:port")
		}
		host := parsed.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return loginOrigin(parsed.User.Username(), host, parsed.Port())
	})
	if err != nil {
		return &FieldError{"origin", err}
	}
	if password == "" || len(password) > 16384 || strings.ContainsAny(password, "\x00\r\n") {
		return &FieldError{"secret", errors.New("a login needs a single-line password")}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err = v.loginIndex(); err != nil {
		return err
	}
	store, err := v.store(name)
	if err != nil {
		return err
	}
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	if old, ok := records[name]; ok && old.Kind != "login" {
		return &FieldError{"name", errors.New("that name belongs to another credential kind")}
	}
	if err := checkDestinationBindings(records, name, origins); err != nil {
		return err
	}
	existingOrigins := 0
	if old, ok := records[name]; ok {
		existingOrigins = len(old.Destinations())
	}
	if len(v.logins)-existingOrigins+len(origins) > 256 {
		return errors.New("the 256 stored login addresses are full")
	}
	if err = store.Write([]byte(password)); err != nil {
		return err
	}
	check, err := store.Read()
	if err != nil {
		return err
	}
	if string(check) != password {
		return errors.New("the login did not read back as stored")
	}
	records[name] = Entry{Name: name, Kind: "login", Origin: origins[0], Origins: origins, StoredAt: time.Now().UTC().Format(time.RFC3339)}
	return v.writeRecords(records)
}

func (v *Vault) LoginName(user, host string, port int) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.loginIndex(); err != nil {
		return "", err
	}
	origin, err := loginOrigin(user, host, strconv.Itoa(port))
	if err != nil {
		return "", err
	}
	return v.logins[origin].Name, nil
}

// HasLogins uses the metadata index without reading any password.
func (v *Vault) HasLogins() (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.loginIndex(); err != nil {
		return false, err
	}
	return len(v.logins) != 0, nil
}

func (v *Vault) LoginPassword(name, user, host string, port int) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.loginIndex(); err != nil {
		return nil, err
	}
	origin, err := loginOrigin(user, host, strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	if entry, ok := v.logins[origin]; !ok || entry.Name != name {
		return nil, errors.New("login binding changed")
	}
	store, err := v.store(name)
	if err != nil {
		return nil, err
	}
	v.secretReads.Add(1)
	return store.Read()
}

// List is what Settings shows: every credential by name, kind, origin and date.
func (v *Vault) List() ([]Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(records))
	for _, entry := range records {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// FindBySystem returns bounded metadata for a name or a system-prefixed name.
// It does not read secrets or grant permission to use an entry.
func (v *Vault) FindBySystem(system string) ([]Entry, bool, error) {
	const limit = 8
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.entries == nil {
		records, err := v.readRecords()
		if err != nil {
			return nil, false, err
		}
		v.entries = records
	}
	if v.lookupNames == nil {
		v.lookupNames = make([]string, 0, len(v.entries))
		for name := range v.entries {
			v.lookupNames = append(v.lookupNames, name)
		}
		sort.Slice(v.lookupNames, func(i, j int) bool {
			a, b := v.lookupNames[i], v.lookupNames[j]
			if lowerA, lowerB := strings.ToLower(a), strings.ToLower(b); lowerA != lowerB {
				return lowerA < lowerB
			}
			return a < b
		})
	}
	query := strings.ToLower(strings.TrimSpace(system))
	if query == "" {
		return nil, false, nil
	}
	matches := make([]Entry, 0, limit)
	for _, suffix := range []string{"", " ", "-", "_", "."} {
		prefix := query + suffix
		start := sort.Search(len(v.lookupNames), func(i int) bool {
			return strings.ToLower(v.lookupNames[i]) >= prefix
		})
		for _, name := range v.lookupNames[start:] {
			lower := strings.ToLower(name)
			if (suffix == "" && lower != prefix) || !strings.HasPrefix(lower, prefix) {
				break
			}
			if len(matches) == limit {
				return matches, true, nil
			}
			matches = append(matches, v.entries[name])
		}
	}
	return matches, false, nil
}

// Put stores a secret and its binding. The secret is written first and read back before
// the record is written, so a record never claims a credential the store does not hold.
func (v *Vault) Put(name, origin, header, secret string) error {
	return v.PutKeyOrigins(name, []string{origin}, header, secret)
}

func (v *Vault) PutKeyOrigins(name string, values []string, header, secret string) error {
	origins, err := normalizeCredentialOrigins(values, NormalizeOrigin)
	if err != nil {
		return &FieldError{"origin", err}
	}
	if strings.TrimSpace(secret) == "" {
		return &FieldError{"secret", errors.New("the credential is empty")}
	}
	if err := validHeader(header); err != nil {
		return &FieldError{"header", err}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	if old, ok := records[name]; ok && old.Kind != "key" {
		return &FieldError{"name", errors.New("that name belongs to another credential kind")}
	}
	if err := checkDestinationBindings(records, name, origins); err != nil {
		return err
	}
	store, err := v.store(name)
	if err != nil {
		return err
	}
	if err := store.Write([]byte(secret)); err != nil {
		return err
	}
	// (h)'s rule, applied to every write and not only to a migration: what was stored is
	// read back before anything is told it exists.
	readBack, err := store.Read()
	if err != nil {
		return fmt.Errorf("the credential was stored but did not read back: %w", err)
	}
	if string(readBack) != secret {
		_ = store.Clear()
		return errors.New("the credential did not read back as it was written")
	}
	prior := records[name]
	records[name] = Entry{Name: name, Kind: "key", Origin: origins[0], Origins: origins, Header: strings.TrimSpace(header), StoredAt: time.Now().UTC().Format(time.RFC3339)}
	if err := v.writeRecords(records); err != nil {
		return err
	}
	if prior.SecretID != "" {
		old, err := v.entryStore(prior)
		if err != nil {
			return err
		}
		return old.Clear()
	}
	return nil
}

// SaveKey stages both components together. The metadata replacement commits the
// new binding only after its encrypted payload has been read back.
func (v *Vault) SaveKey(previous, name string, values []string, scheme, header, username, password string, commitReferences func() error) error {
	if err := ValidateVaultName(name); err != nil {
		return err
	}
	origins, err := normalizeCredentialOrigins(values, NormalizeOrigin)
	if err != nil {
		return &FieldError{"origin", err}
	}
	if scheme != "basic" && scheme != "bearer" && scheme != "header" {
		return &FieldError{"scheme", errors.New("Choose an authentication scheme.")}
	}
	if scheme != "header" {
		header = ""
	} else if strings.TrimSpace(header) == "" {
		return &FieldError{"header", errors.New("Enter a header name.")}
	}
	if err := validHeader(header); err != nil {
		return &FieldError{"header", err}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	old, exists := records[previous]
	if previous != "" && (!exists || old.Kind != "key") {
		return &FieldError{"name", errors.New("The key to edit is no longer available.")}
	}
	if _, used := records[name]; used && name != previous {
		return &FieldError{"name", errors.New("A credential already uses that name.")}
	}
	delete(records, previous)
	if err := checkDestinationBindings(records, name, origins); err != nil {
		return err
	}
	var prior *Store
	if exists {
		prior, err = v.entryStore(old)
		if err != nil {
			return err
		}
		if username == "" || (scheme == "basic" && password == "" && old.Scheme == "basic") {
			data, err := prior.Read()
			if err != nil {
				return err
			}
			oldUser, oldPass, err := keyParts(old, string(data))
			if err != nil {
				return err
			}
			if username == "" {
				username = oldUser
			}
			if password == "" && scheme == "basic" {
				password = oldPass
			}
		}
	}
	if username == "" {
		return &FieldError{"secret", errors.New("Enter a key or username.")}
	}
	payload := username
	if scheme == "basic" {
		if strings.Contains(username, ":") {
			return &FieldError{"secret", errors.New("A Basic username cannot contain a colon.")}
		}
		raw, err := json.Marshal([2]string{username, password})
		if err != nil {
			return err
		}
		payload = string(raw)
	}
	entry := Entry{Name: name, Kind: "key", Origin: origins[0], Origins: origins, Header: strings.TrimSpace(header), Scheme: scheme, StoredAt: time.Now().UTC().Format(time.RFC3339), SecretID: rand.Text()}
	staged, err := v.entryStore(entry)
	if err != nil {
		return err
	}
	if err := staged.Write([]byte(payload)); err != nil {
		return err
	}
	data, err := staged.Read()
	if err != nil || string(data) != payload {
		_ = staged.Clear()
		return errors.New("The saved credential could not be verified.")
	}
	records[name] = entry
	if err := v.writeRecords(records); err != nil {
		_ = staged.Clear()
		return err
	}
	if commitReferences != nil {
		if err := commitReferences(); err != nil {
			delete(records, name)
			if exists {
				records[previous] = old
			}
			if rollbackErr := v.writeRecords(records); rollbackErr != nil {
				return fmt.Errorf("restore prior credential binding: %w", rollbackErr)
			}
			_ = staged.Clear()
			return err
		}
	}
	if prior != nil {
		_ = prior.Clear()
	}
	return nil
}

func (v *Vault) entryStore(entry Entry) (*Store, error) {
	if entry.SecretID != "" {
		return digestStore(v.root, ".agentb-key-value-", entry.SecretID), nil
	}
	return v.store(entry.Name)
}

func keyParts(entry Entry, raw string) (string, string, error) {
	if entry.Scheme != "basic" {
		return raw, "", nil
	}
	var pair []string
	if json.Unmarshal([]byte(raw), &pair) != nil || len(pair) != 2 {
		return "", "", errors.New("The saved Basic credential is unreadable.")
	}
	return pair[0], pair[1], nil
}

// KeyForRequest checks the approved binding again under the vault lock, so an
// edit while the approval card was open cannot release a replacement secret.
func (v *Vault) KeyForRequest(approved Entry, target *url.URL) (string, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	current, err := v.lookup(approved.Name)
	if err != nil || current.Kind != "key" || current.SecretID != approved.SecretID || current.StoredAt != approved.StoredAt || current.Header != approved.Header || current.Scheme != approved.Scheme || current.Allows(target) != nil {
		return "", "", errors.New("The approved credential binding changed.")
	}
	store, err := v.entryStore(current)
	if err != nil {
		return "", "", err
	}
	v.secretReads.Add(1)
	data, err := store.Read()
	if err != nil {
		return "", "", err
	}
	return keyParts(current, string(data))
}

func (v *Vault) PutEntra(name, origin, tenant, clientID string, scopes []string) error {
	return v.putEntra(name, origin, tenant, clientID, scopes, false)
}

// PutEntraIfAbsent creates a discovered public-client definition without ever
// replacing a credential the operator may have created concurrently in Settings.
func (v *Vault) PutEntraIfAbsent(name, origin, tenant, clientID string, scopes []string) error {
	return v.putEntra(name, origin, tenant, clientID, scopes, true)
}

func (v *Vault) putEntra(name, origin, tenant, clientID string, scopes []string, requireAbsent bool) error {
	origin, err := NormalizeOrigin(origin)
	if err != nil {
		return &FieldError{"origin", err}
	}
	definition := EntraDefinition{Tenant: strings.TrimSpace(tenant), ClientID: strings.TrimSpace(clientID)}
	for _, scope := range scopes {
		if scope = strings.TrimSpace(scope); scope != "" {
			definition.Scopes = append(definition.Scopes, scope)
		}
	}
	microsoft := MicrosoftScope(origin) != "" && (name == MicrosoftName || definition.ClientID == "")
	if microsoft {
		if definition.Tenant == "" {
			definition.Tenant = "organizations"
		}
		if definition.ClientID == "" {
			definition.ClientID = MicrosoftClient
		}
		if len(definition.Scopes) == 0 {
			definition.Scopes = []string{MicrosoftScope(origin)}
		}
	}
	if definition.Tenant == "" {
		return &FieldError{"tenant", errors.New("Enter a tenant.")}
	}
	if definition.ClientID == "" {
		return &FieldError{"client_id", errors.New("Enter a client ID.")}
	}
	if len(definition.Scopes) == 0 {
		return &FieldError{"scopes", errors.New("Enter at least one scope.")}
	}
	encoded, err := json.Marshal(definition)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	if _, exists := records[name]; requireAbsent && exists {
		return &FieldError{"name", fmt.Errorf("credential %q already exists", name)}
	}
	if old, ok := records[name]; ok && old.Kind != "entra" {
		return &FieldError{"name", errors.New("that name belongs to another credential kind")}
	}
	if err := checkDestinationBindings(records, name, []string{origin}); err != nil {
		return err
	}
	store, err := v.store(name)
	if err != nil {
		return err
	}
	if err := store.Write(encoded); err != nil {
		return err
	}
	readBack, err := store.Read()
	if err != nil {
		return fmt.Errorf("the Entra definition was stored but did not read back: %w", err)
	}
	if string(readBack) != string(encoded) {
		_ = store.Clear()
		return errors.New("the Entra definition did not read back as it was written")
	}
	records[name] = Entry{Name: name, Kind: "entra", Origin: origin, Microsoft: microsoft, StoredAt: time.Now().UTC().Format(time.RFC3339)}
	if err := v.writeRecords(records); err != nil {
		return err
	}
	cache, err := v.EntraCache(name)
	if err != nil {
		return err
	}
	if err := cache.Clear(); err != nil && !errors.Is(err, ErrNotStored) {
		return err
	}
	return nil
}

func (v *Vault) Entra(name string) (EntraDefinition, Entry, error) {
	secret, entry, err := v.Secret(name)
	if err != nil {
		return EntraDefinition{}, Entry{}, err
	}
	if entry.Kind != "entra" {
		return EntraDefinition{}, Entry{}, fmt.Errorf("credential %q is not an Entra credential", name)
	}
	var definition EntraDefinition
	if json.Unmarshal([]byte(secret), &definition) != nil {
		return EntraDefinition{}, Entry{}, fmt.Errorf("Entra credential %q is unreadable", name)
	}
	return definition, entry, nil
}

func (v *Vault) EntraCache(name string) (*Store, error) {
	return v.signInCache("entra", name)
}

func (v *Vault) PutGoogle(name, origin, clientID, clientSecret string, scopes []string) error {
	origin, err := NormalizeOrigin(origin)
	if err != nil {
		return &FieldError{"origin", err}
	}
	parsedOrigin, _ := url.Parse(origin)
	host := strings.ToLower(parsedOrigin.Hostname())
	if host != "www.googleapis.com" && !strings.HasSuffix(host, ".googleapis.com") {
		return &FieldError{"origin", errors.New("a Google credential origin must be www.googleapis.com or a narrower googleapis.com API host")}
	}
	definition := GoogleDefinition{ClientID: strings.TrimSpace(clientID), ClientSecret: strings.TrimSpace(clientSecret)}
	for _, scope := range scopes {
		if scope = strings.TrimSpace(scope); scope != "" {
			definition.Scopes = append(definition.Scopes, scope)
		}
	}
	if definition.ClientID == "" {
		return &FieldError{"client_id", errors.New("Enter a client ID.")}
	}
	if definition.ClientSecret == "" {
		return &FieldError{"secret", errors.New("Enter a client secret.")}
	}
	if len(definition.Scopes) == 0 {
		return &FieldError{"scopes", errors.New("Enter at least one scope.")}
	}
	encoded, err := json.Marshal(definition)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	if old, ok := records[name]; ok && old.Kind != "google" {
		return &FieldError{"name", errors.New("that name belongs to another credential kind")}
	}
	if err := checkDestinationBindings(records, name, []string{origin}); err != nil {
		return err
	}
	store, err := v.store(name)
	if err != nil {
		return err
	}
	if err := store.Write(encoded); err != nil {
		return err
	}
	readBack, err := store.Read()
	if err != nil {
		return fmt.Errorf("the Google definition was stored but did not read back: %w", err)
	}
	if string(readBack) != string(encoded) {
		_ = store.Clear()
		return errors.New("the Google definition did not read back as it was written")
	}
	records[name] = Entry{Name: name, Kind: "google", Origin: origin, StoredAt: time.Now().UTC().Format(time.RFC3339)}
	if err := v.writeRecords(records); err != nil {
		return err
	}
	cache, err := v.GoogleCache(name)
	if err != nil {
		return err
	}
	if err := cache.Clear(); err != nil && !errors.Is(err, ErrNotStored) {
		return err
	}
	return nil
}

func (v *Vault) Google(name string) (GoogleDefinition, Entry, error) {
	secret, entry, err := v.Secret(name)
	if err != nil {
		return GoogleDefinition{}, Entry{}, err
	}
	if entry.Kind != "google" {
		return GoogleDefinition{}, Entry{}, fmt.Errorf("credential %q is not a Google credential", name)
	}
	var definition GoogleDefinition
	if json.Unmarshal([]byte(secret), &definition) != nil {
		return GoogleDefinition{}, Entry{}, fmt.Errorf("Google credential %q is unreadable", name)
	}
	return definition, entry, nil
}

func (v *Vault) GoogleCache(name string) (*Store, error) {
	return v.signInCache("google", name)
}

func (v *Vault) signInCache(provider, name string) (*Store, error) {
	if err := ValidateVaultName(name); err != nil {
		return nil, err
	}
	if key := provider + "-" + name + "-cache"; credentialName.MatchString(key) {
		return NewNamed(v.root, key)
	}
	return digestStore(v.root, connectionFilePrefix+provider+".cache-", name), nil
}

// Rebind changes where a credential may go, without touching the secret. (e) means the
// operator has approved this before it is called.
func (v *Vault) Rebind(name, origin, header string) error {
	origin, err := NormalizeOrigin(origin)
	if err != nil {
		return err
	}
	if err := validHeader(header); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	entry, present := records[name]
	if !present {
		return fmt.Errorf("no credential named %q is stored", name)
	}
	origins := append([]string(nil), entry.Destinations()...)
	origins[0] = origin
	if err := checkDestinationBindings(records, name, origins); err != nil {
		return err
	}
	entry.Origins = origins
	entry.Origin = origin
	entry.Header = strings.TrimSpace(header)
	records[name] = entry
	return v.writeRecords(records)
}

// Delete removes the record and the secret. Immediate, as (c) says.
func (v *Vault) Delete(name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return err
	}
	entry, ok := records[name]
	if !ok {
		return nil
	}
	store, err := v.entryStore(entry)
	if err != nil {
		return err
	}
	if err := store.Clear(); err != nil && !errors.Is(err, ErrNotStored) {
		return err
	}
	if records[name].Kind == "entra" {
		if cache, cacheErr := v.EntraCache(name); cacheErr == nil {
			_ = cache.Clear()
		}
	}
	if records[name].Kind == "google" {
		if cache, cacheErr := v.GoogleCache(name); cacheErr == nil {
			_ = cache.Clear()
		}
	}
	delete(records, name)
	return v.writeRecords(records)
}

// Secret is the ONLY way a value leaves this package, and it hands back the binding with
// it so the caller cannot use one without the other.
func (v *Vault) Secret(name string) (string, Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	entry, err := v.lookup(name)
	if err != nil {
		return "", Entry{}, err
	}
	store, err := v.entryStore(entry)
	if err != nil {
		return "", Entry{}, err
	}
	v.secretReads.Add(1)
	value, err := store.Read()
	if err != nil {
		return "", Entry{}, err
	}
	return string(value), entry, nil
}

// Has says whether a name is bound, for validation that must not read a secret.
func (v *Vault) Has(name string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	records, err := v.readRecords()
	if err != nil {
		return false
	}
	_, present := records[name]
	return present
}

func validHeader(header string) error {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil
	}
	if strings.EqualFold(header, "Host") {
		return errors.New("a credential cannot be sent as the Host header")
	}
	for _, r := range header {
		if r <= ' ' || r == ':' || r >= 0x7f {
			return fmt.Errorf("%q is not a header name", header)
		}
	}
	return nil
}
