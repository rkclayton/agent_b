package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/credential"
	"os"
	"path/filepath"
	"time"
)

const MinimumConfigVersion = 14

const (
	legacyCommandTimeoutS     = 60
	legacyCommandMaxTimeoutS  = 600
	defaultCommandTimeoutS    = 120
	defaultCommandMaxTimeoutS = 1200
	// item 35h: the settings template shipped a memory budget of 1500 tokens, which
	// refused a fact once a layer held a few notes; the default is now 4000.
	legacyMemoryMaxTokens  = 1500
	DefaultMemoryMaxTokens = 4000
)

// ApprovalOffNotice says what became of the retired approval mode "off".
const ApprovalOffNotice = "The approval setting \"Off\" is now \"Outside the chat's folder\". It asks about the same things as before."

// ConfigurationSetAsideNotice names the original file retained after migration.
const ConfigurationSetAsideNotice = "Older settings were migrated; the original settings were kept as %s."

func Load(path string) (*Config, bool, bool, error) {
	return LoadWithTemplate(path, filepath.Join(filepath.Dir(path), "harness.example.json"))
}

// LoadWithTemplate loads the live configuration from path and, on first run,
// materializes it from the explicitly supplied application template.
func LoadWithTemplate(path, examplePath string) (*Config, bool, bool, error) {
	return LoadWithRoots(path, examplePath, filepath.Dir(path))
}

// LoadWithRoots resolves connection credential references against the explicit
// operator data root rather than deriving their location from the config path.
func LoadWithRoots(path, examplePath, dataRoot string) (*Config, bool, bool, error) {
	data, err := os.ReadFile(path)
	created := false
	if os.IsNotExist(err) {
		data, err = os.ReadFile(examplePath)
		if err != nil {
			return nil, false, false, fmt.Errorf("%s is missing; read %s: %w", filepath.Base(path), filepath.Base(examplePath), err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, false, false, fmt.Errorf("create config directory: %w", err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, false, false, fmt.Errorf("create %s from %s: %w", filepath.Base(path), filepath.Base(examplePath), err)
		}
		created = true
	}
	if err != nil {
		return nil, false, false, err
	}
	original := data
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	var legacy struct {
		Shell map[string]json.RawMessage `json:"shell"`
		Tools map[string]json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, false, created, err
	}
	retired := false
	for _, field := range []string{"operator_context", "operator_context_idle_timeout_minutes", "service_account", "allow_local_network", "confirmed_local_subnets", "allowed_model_ranges"} {
		if _, ok := legacy.Shell[field]; ok {
			retired = true
		}
	}
	if _, ok := legacy.Tools["shell"]; ok {
		retired = true
	}
	var metadata struct {
		ConfigVersion      *int `json:"config_version"`
		CommandLimitsSaved bool `json:"command_limits_saved"`
		MemoryLimitSaved   bool `json:"memory_limit_saved"`
		Shell              struct {
			TimeoutS *int `json:"timeout_s"`
		} `json:"shell"`
		Approval struct {
			Mode string `json:"mode"`
		} `json:"approval"`
	}
	if err := json.Unmarshal(data, &metadata); err != nil {
		return nil, false, created, err
	}
	oldVersion := metadata.ConfigVersion == nil || *metadata.ConfigVersion < MinimumConfigVersion
	version := MinimumConfigVersion
	if oldVersion {
		if created {
			return nil, false, created, errors.New("the configuration template is below the supported schema")
		}
	} else {
		version = *metadata.ConfigVersion
		if version != MinimumConfigVersion && version != CurrentConfigVersion {
			return nil, false, created, fmt.Errorf("config_version: unsupported value %d (current %d)", version, CurrentConfigVersion)
		}
	}
	connectionKeyMigrated := false
	if !oldVersion {
		connectionKeyMigrated, data, err = migrateConnectionAPIKeys(data)
		if err != nil {
			return nil, false, created, err
		}
	}
	schemaMigrated, data, err := migrateSchemaVersion(data, version)
	if err != nil {
		return nil, false, created, err
	}
	cfg := Config{Shell: Shell{TimeoutS: defaultCommandTimeoutS, MaxTimeoutS: defaultCommandMaxTimeoutS}}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, false, created, err
	}
	approvalMigrated := cfg.Approval.Mode == "off"
	if approvalMigrated {
		cfg.Approval.Mode, cfg.Approval.AskOnRepeat = ApprovalModeBoundaryOnly, true
		cfg.LoadNotices = append(cfg.LoadNotices, ApprovalOffNotice)
	}
	commandLimitsMigrated := false
	if !metadata.CommandLimitsSaved {
		if cfg.Shell.MaxTimeoutS == legacyCommandMaxTimeoutS {
			cfg.Shell.MaxTimeoutS = defaultCommandMaxTimeoutS
			commandLimitsMigrated = true
		}
	}
	if cfg.Shell.TimeoutS == legacyCommandTimeoutS && !metadata.CommandLimitsSaved {
		cfg.Shell.TimeoutS = min(defaultCommandTimeoutS, cfg.Shell.MaxTimeoutS)
		commandLimitsMigrated = true
	} else if metadata.Shell.TimeoutS == nil {
		cfg.Shell.TimeoutS = min(cfg.Shell.TimeoutS, cfg.Shell.MaxTimeoutS)
	}
	// A budget still at the retired template value was never chosen by hand: lift it
	// once. A value he saved is kept, 1500 included, by the marker Save writes.
	memoryLimitMigrated := false
	if cfg.Memory.MaxTokens == legacyMemoryMaxTokens && !metadata.MemoryLimitSaved {
		cfg.Memory.MaxTokens = DefaultMemoryMaxTokens
		memoryLimitMigrated = true
	}
	textSizeMigrated := false
	if named, ok := cfg.Chat.TextSize.(string); ok {
		if named == "" {
			cfg.Chat.TextSize = nil
		} else if pixels, valid := ChatTextPixels(named); valid {
			cfg.Chat.TextSize = pixels
			textSizeMigrated = true
		}
	}
	if oldVersion && cfg.Profiles.Active == "" {
		entries, _ := os.ReadDir(filepath.Join(dataRoot, "profiles"))
		for _, entry := range entries {
			if entry.IsDir() {
				cfg.Profiles.Names = append(cfg.Profiles.Names, entry.Name())
			}
		}
		if len(cfg.Profiles.Names) > 0 {
			cfg.Profiles.Active = cfg.Profiles.Names[0]
		}
	}
	applyDefaults(&cfg)
	ownersMigrated, err := EnsureAgentOwnerIDs(cfg.Agents)
	if err != nil {
		return nil, false, created, err
	}
	skillsMigrated := false
	for index := range cfg.Agents {
		if cfg.Agents[index].Skills != nil {
			continue
		}
		cfg.Agents[index].Skills = cloneSkillSettings(cfg.Skills)
		// An empty legacy map has no state to carry and remains omitted on disk.
		// Only copying actual global choices is a persisted migration.
		if len(cfg.Skills) > 0 {
			skillsMigrated = true
		}
	}
	profilesMigrated := cfg.NormalizeAgentModels()
	// a configuration written before the merge names the two
	// tools that became `search`. It meant "this agent may search", so it is
	// read that way rather than refused as unknown.
	for i := range cfg.Agents {
		cfg.Agents[i].Toolset = migrateToolset(cfg.Agents[i].Toolset)
	}
	cfg.Tools.WebSearch.Engines = migrateSearchEngines(cfg.Tools.WebSearch.Engines)
	if err := cfg.Validate(); err != nil {
		return nil, false, created, err
	}
	if oldVersion {
		// A stored key takes precedence over an obsolete inline copy. An older
		// file with only an inline key is imported by ResolveConnectionCredentials.
		for i := range cfg.Connections {
			connection := &cfg.Connections[i]
			if connection.APIKey == "" {
				continue
			}
			name := connection.Credential
			if name == "" {
				name = connection.ID
			}
			store, err := credential.NewNamed(dataRoot, name)
			if err != nil {
				return nil, false, created, err
			}
			if store.Status().Stored {
				connection.Credential, connection.APIKey = name, ""
			}
		}
	}
	if err := ResolveConnectionCredentials(&cfg, dataRoot); err != nil {
		return nil, false, created, err
	}
	migrated := oldVersion || retired || ownersMigrated || connectionKeyMigrated || schemaMigrated || profilesMigrated || skillsMigrated || textSizeMigrated || commandLimitsMigrated || memoryLimitMigrated || approvalMigrated
	if oldVersion {
		schema := "unversioned"
		if metadata.ConfigVersion != nil {
			schema = fmt.Sprintf("schema%d", *metadata.ConfigVersion)
		}
		kept := fmt.Sprintf("%s.%s-%s", filepath.Base(path), schema, time.Now().Format("20060102-150405.000000000"))
		if err := WriteSettingsFile(filepath.Join(filepath.Dir(path), kept), original); err != nil {
			return nil, false, created, err
		}
		cfg.LoadNotices = append(cfg.LoadNotices, fmt.Sprintf(ConfigurationSetAsideNotice, kept))
	}
	if migrated {
		if err := cfg.Save(path); err != nil {
			return nil, false, created, err
		}
	}
	return &cfg, migrated, created, nil
}

func cloneSkillSettings(source map[string]SkillSetting) map[string]SkillSetting {
	result := make(map[string]SkillSetting, len(source))
	for name, setting := range source {
		result[name] = setting
	}
	return result
}

func (c Config) Save(path string) error {
	if _, err := EnsureAgentOwnerIDs(c.Agents); err != nil {
		return err
	}
	persisted := c
	persisted.Agents = append([]Agent{}, c.Agents...)
	persisted.Connections = make([]Connection, len(c.Connections))
	copy(persisted.Connections, c.Connections)
	persisted.NormalizeAgentModels()
	for i := range persisted.Connections {
		persisted.Connections[i].APIKey = ""
	}
	persisted.ConfigVersion = CurrentConfigVersion
	if err := persisted.Validate(); err != nil {
		return err
	}
	// A named value can only arrive from an older in-memory profile or test.
	// Normalize it, while preserving the legacy empty value used for an
	// intentionally unset machine-level profile default.
	if named, ok := persisted.Chat.TextSize.(string); ok && named != "" {
		persisted.Chat.TextSize, _ = ChatTextPixels(named)
	}
	// a retired auth mode is never written back. The migration rewrites
	// each one before this is reached, so getting here means something tried to keep it.
	for name, service := range persisted.Services {
		if err := ValidateNewServiceAuth(service.Auth); err != nil {
			return fmt.Errorf("services.%s.auth: %w", name, err)
		}
	}
	// Only values that match the retired defaults need a marker on disk.
	// Older builds can still open the same configuration after a rollback.
	data, err := json.MarshalIndent(struct {
		Config
		CommandLimitsSaved bool `json:"command_limits_saved,omitempty"`
		MemoryLimitSaved   bool `json:"memory_limit_saved,omitempty"`
	}{persisted, persisted.Shell.TimeoutS == legacyCommandTimeoutS || persisted.Shell.MaxTimeoutS == legacyCommandMaxTimeoutS, persisted.Memory.MaxTokens == legacyMemoryMaxTokens}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if current, readErr := os.ReadFile(path); readErr == nil && bytes.Equal(current, data) {
		return nil
	}
	return WriteSettingsFile(path, data)
}

func ResolveConnectionCredentials(cfg *Config, dataRoot string) error {
	for i := range cfg.Connections {
		connection := &cfg.Connections[i]
		if connection.APIKey == "" && connection.Credential == "" {
			continue
		}
		if connection.Credential == "" {
			connection.Credential = connection.ID
		}
		store, err := credential.NewNamed(dataRoot, connection.Credential)
		if err != nil {
			return fmt.Errorf("connections[%d].credential: %w", i, err)
		}
		if connection.APIKey != "" {
			if err := store.Write([]byte(connection.APIKey)); err != nil {
				return fmt.Errorf("store credential %q: %w", connection.Credential, err)
			}
			continue
		}
		value, err := store.Read()
		if err != nil {
			if errors.Is(err, credential.ErrNotStored) {
				return fmt.Errorf("connections[%d].credential: named credential %q is not stored", i, connection.Credential)
			}
			return fmt.Errorf("connections[%d].credential: %w", i, err)
		}
		connection.APIKey = string(value)
		clearBytes(value)
	}
	return nil
}

func clearBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}
