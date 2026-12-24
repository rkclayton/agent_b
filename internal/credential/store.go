package credential

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const FileName = ".agentb-shell-credential.dpapi"

const connectionFilePrefix = ".agentb-connection-credential-"

func IsStoragePath(path string) bool {
	name := strings.TrimRight(strings.ToLower(filepath.Base(path)), ". ")
	name, _, _ = strings.Cut(name, ":")
	return name == recordFile || name == recordFile+".tmp" || name == FileName ||
		strings.HasPrefix(name, vaultFilePrefix) || strings.HasPrefix(name, connectionFilePrefix) ||
		strings.HasPrefix(name, ".agentb-profile-credential-") || strings.HasPrefix(name, ".agentb-shell-credential-")
}

var credentialName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var (
	ErrNotStored   = errors.New("credential is not stored")
	ErrUnsupported = errors.New("credential storage is unavailable on this platform")
)

type Status struct {
	Stored   bool   `json:"stored"`
	StoredAt string `json:"stored_at"`
	// Settings must read a machine-provisioned identity as ready
	// without offering to redo it, which it cannot do unless it can see which
	// scope answered. Empty when nothing is stored.
	Scope string `json:"scope,omitempty"`
}

type Store struct {
	path       string
	legacyPath string
	tempPrefix string
	localKey   bool
}

func NewNamed(dataRoot, name string) (*Store, error) {
	if !credentialName.MatchString(name) {
		return nil, fmt.Errorf("credential name %q must be a lowercase slug", name)
	}
	if dataRoot == "" {
		dataRoot = "."
	}
	legacyPrefix := ".agentb-" + "pro" + "file-credential-"
	return &Store{
		path:       filepath.Join(dataRoot, connectionFilePrefix+name+".dpapi"),
		legacyPath: filepath.Join(dataRoot, legacyPrefix+name+".dpapi"),
		tempPrefix: connectionFilePrefix + name + "-*",
	}, nil
}

// NewPairingStore keeps the broker keys in the platform's private storage.
func NewPairingStore(dataRoot, name string) (*Store, error) {
	if name != "broker-identity" && name != "broker-pairing" && name != "desktop-control" {
		return nil, errors.New("unknown pairing key")
	}
	return pairingStore(dataRoot, name)
}

func (s *Store) Path() string { return s.path }

func (s *Store) Status() Status {
	path := s.readPath()
	info, err := os.Stat(path)
	if err != nil {
		return Status{}
	}
	return Status{Stored: true, StoredAt: info.ModTime().UTC().Format(time.RFC3339), Scope: "user"}
}

func (s *Store) Read() ([]byte, error) {
	if s.localKey {
		return readPairingKey(s.path)
	}
	if privateCredentialFiles {
		return readPrivateCredential(s.readPath())
	}
	path := s.readPath()
	protected, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotStored
	}
	if err != nil {
		return nil, fmt.Errorf("read credential store: %w", err)
	}
	plain, err := unprotect(protected)
	if err != nil {
		return nil, fmt.Errorf("decrypt credential store: %w", err)
	}
	return plain, nil
}

func (s *Store) Write(password []byte) error {
	if len(password) == 0 {
		return errors.New("password is required")
	}
	if s.localKey {
		if err := tightenPairingMode(filepath.Dir(s.path), 0700, true); err != nil {
			return err
		}
		return s.writeProtected(s.path, password)
	}
	if privateCredentialFiles {
		if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
			return err
		}
		if err := tightenPairingMode(filepath.Dir(s.path), 0700, true); err != nil {
			return err
		}
		return s.writeProtected(s.path, password)
	}
	protected, err := protect(password)
	if err != nil {
		return fmt.Errorf("encrypt credential store: %w", err)
	}
	return s.writeProtected(s.path, protected)
}

func (s *Store) writeProtected(target string, protected []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create credential directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, s.tempPrefix)
	if err != nil {
		return fmt.Errorf("create credential temporary file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("protect credential temporary file: %w", err)
	}
	if _, err := temp.Write(protected); err != nil {
		temp.Close()
		return fmt.Errorf("write credential temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync credential temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close credential temporary file: %w", err)
	}
	if err := replaceFile(tempPath, target); err != nil {
		return fmt.Errorf("replace credential store: %w", err)
	}
	return nil
}

func (s *Store) Clear() error {
	for _, path := range []string{s.path, s.legacyPath} {
		if path == "" {
			continue
		}
		err := os.Remove(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove credential store: %w", err)
		}
	}
	return nil
}

func (s *Store) readPath() string {
	if _, err := os.Stat(s.path); err == nil {
		return s.path
	}
	if s.legacyPath != "" {
		if _, err := os.Stat(s.legacyPath); err == nil {
			return s.legacyPath
		}
	}
	return s.path
}
