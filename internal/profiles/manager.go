package profiles

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"harness/internal/config"
)

const settingsFile = "profile.json"

type Settings struct {
	Name          string               `json:"name"`
	Default       bool                 `json:"default"`
	Agents        []config.Agent       `json:"agents"`
	Deliver       config.Deliver       `json:"deliver"`
	Notifications config.Notifications `json:"notifications"`
	// everything else this profile overrides, as raw JSON, one entry
	// per top-level configuration key.
	//
	// The three fields above were per-profile before this item and are kept as
	// they are — rewriting working storage to prove a point is not worth an
	// upgrade path. The Overlay is how the REST of the classification is stored,
	// and it holds only what the profile has actually expressed an opinion
	// about, so a machine default still reaches a profile that never overrode
	// it. A struct would have to store every field and would silently freeze
	// the defaults at the moment the profile was created.
	Overlay config.Overlay `json:"overlay,omitempty"`
}

type Manager struct {
	mu         sync.Mutex
	dataRoot   string
	configPath string
	cfg        *config.Config
	// the machine's per-profile sections as they were BEFORE any
	// profile was laid over them. It is the baseline for both halves of the
	// overlay: what counts as a disagreement worth storing, and what a profile
	// that has no opinion goes back to when another profile's values are in
	// memory. Reading the machine file again instead would read whichever
	// profile is active, because the live configuration is the merge and any
	// save of the machine file writes the merge.
	machine config.Overlay
}

var profileDirectories = []string{"attachments", "chats", "logs", "memory", "scratch", "skills", "stats"}
var profileFiles = []string{"workspace-state.json"}

func Open(dataRoot, configPath string, cfg *config.Config) (*Manager, bool, error) {
	manager := &Manager{dataRoot: dataRoot, configPath: configPath, cfg: cfg}
	if _, err := config.EnsureAgentOwnerIDs(cfg.Agents); err != nil {
		return nil, false, err
	}
	if baseline, err := config.AllProfileSections(*cfg); err == nil {
		manager.machine = baseline
	} else {
		log.Printf("profile settings: the machine's per-profile defaults could not be read, so profiles inherit what is in memory: %v", err)
	}
	if cfg.Profiles.Active != "" {
		if err := manager.loadLocked(cfg.Profiles.Active); err != nil {
			return nil, false, err
		}
		if err := ensureProfileDirectories(manager.Root(cfg.Profiles.Active)); err != nil {
			return nil, false, err
		}
		manager.reportDrift(cfg.Profiles.Active)
		return manager, false, nil
	}
	name, err := currentUsername()
	if err != nil {
		return nil, false, err
	}
	if err := ValidateName(name); err != nil {
		return nil, false, fmt.Errorf("default profile name: %w", err)
	}
	root := manager.Root(name)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, false, err
	}
	if err := migrateExistingRoot(dataRoot, root); err != nil {
		return nil, false, err
	}
	if err := ensureProfileDirectories(root); err != nil {
		return nil, false, err
	}
	cfg.LogDir = profileRelativePath(dataRoot, cfg.LogDir)
	cfg.Memory.Dir = profileRelativePath(dataRoot, cfg.Memory.Dir)
	cfg.Workspace = profileRelativePath(dataRoot, cfg.Workspace)
	cfg.Profiles = config.ProfileCatalog{Active: name, Names: []string{name}}
	settings := Settings{Name: name, Default: true, Agents: cloneAgents(cfg.Agents), Deliver: cfg.Deliver, Notifications: cfg.Notifications}
	if err := manager.writeSettings(settings); err != nil {
		return nil, false, err
	}
	if err := cfg.Save(configPath); err != nil {
		return nil, false, err
	}
	return manager, true, nil
}

func profileRelativePath(dataRoot, value string) string {
	if !filepath.IsAbs(value) {
		return value
	}
	relative, err := filepath.Rel(filepath.Clean(dataRoot), filepath.Clean(value))
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return value
	}
	return relative
}

func (manager *Manager) Root(name string) string {
	return filepath.Join(manager.dataRoot, "profiles", name)
}

func (manager *Manager) Active() string {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.cfg.Profiles.Active
}

func (manager *Manager) Names() []string {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return append([]string(nil), manager.cfg.Profiles.Names...)
}

func (manager *Manager) Create(name string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if err := ValidateName(name); err != nil {
		return err
	}
	if manager.existsLocked(name) {
		return fmt.Errorf("profile %q already exists", name)
	}
	settings := Settings{
		Name:          name,
		Agents:        cloneAgents(manager.cfg.Agents),
		Deliver:       config.Deliver{Mode: config.DeliverModeBoth, ExchangeFolder: `%USERPROFILE%\Agent_b\` + name},
		Notifications: manager.cfg.Notifications,
	}
	for i := range settings.Agents {
		settings.Agents[i].OwnerID = ""
	}
	if _, err := config.EnsureAgentOwnerIDs(settings.Agents); err != nil {
		return err
	}
	if err := os.MkdirAll(manager.Root(name), 0o700); err != nil {
		return err
	}
	if err := ensureProfileDirectories(manager.Root(name)); err != nil {
		return err
	}
	if err := manager.writeSettings(settings); err != nil {
		return err
	}
	manager.cfg.Profiles.Names = append(manager.cfg.Profiles.Names, name)
	sort.Strings(manager.cfg.Profiles.Names)
	return manager.cfg.Save(manager.configPath)
}

func ensureProfileDirectories(root string) error {
	for _, name := range profileDirectories {
		if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func (manager *Manager) Switch(name string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if !manager.existsLocked(name) {
		return fmt.Errorf("profile %q not found", name)
	}
	if err := manager.saveActiveLocked(); err != nil {
		return err
	}
	oldName := manager.cfg.Profiles.Active
	manager.cfg.Profiles.Active = name
	if err := manager.loadLocked(name); err != nil {
		manager.cfg.Profiles.Active = oldName
		return err
	}
	return manager.cfg.Save(manager.configPath)
}

// SaveActive persists the profile-scoped parts of the live configuration.
// The server uses it when Settings changes agents, delivery, or notifications.
func (manager *Manager) SaveActive() error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.saveActiveLocked()
}

func (manager *Manager) Rename(oldName, newName string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if err := ValidateName(newName); err != nil {
		return err
	}
	if !manager.existsLocked(oldName) {
		return fmt.Errorf("profile %q not found", oldName)
	}
	if manager.existsLocked(newName) {
		return fmt.Errorf("profile %q already exists", newName)
	}
	if oldName == manager.cfg.Profiles.Active {
		if err := manager.saveActiveLocked(); err != nil {
			return err
		}
	}
	if err := os.Rename(manager.Root(oldName), manager.Root(newName)); err != nil {
		return err
	}
	settings, err := manager.readSettings(newName)
	if err != nil {
		return err
	}
	settings.Name = newName
	if !settings.Default && strings.HasSuffix(settings.Deliver.ExchangeFolder, `\`+oldName) {
		settings.Deliver.ExchangeFolder = strings.TrimSuffix(settings.Deliver.ExchangeFolder, oldName) + newName
	}
	if err := manager.writeSettings(settings); err != nil {
		return err
	}
	for index, value := range manager.cfg.Profiles.Names {
		if strings.EqualFold(value, oldName) {
			manager.cfg.Profiles.Names[index] = newName
		}
	}
	if oldName == manager.cfg.Profiles.Active {
		manager.cfg.Profiles.Active = newName
		manager.apply(settings)
	}
	sort.Strings(manager.cfg.Profiles.Names)
	return manager.cfg.Save(manager.configPath)
}

func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." || len(name) > 64 || strings.TrimSpace(name) != name || strings.ContainsAny(name, `<>:"/\|?*`) {
		return fmt.Errorf("profile name must be 1-64 filename-safe characters")
	}
	if strings.HasSuffix(name, ".") {
		return fmt.Errorf("profile name cannot end with a period")
	}
	return nil
}

func (manager *Manager) existsLocked(name string) bool {
	for _, value := range manager.cfg.Profiles.Names {
		if strings.EqualFold(value, name) {
			return true
		}
	}
	return false
}

// overlayOfLive is the half of saveActiveLocked: the live values of the
// keys this profile owns, captured as raw JSON so only what is set is stored.
func (manager *Manager) overlayOfLive() config.Overlay {
	// The baseline is the SNAPSHOT taken when this manager opened, not the live
	// configuration and not the machine file re-read. The live one already has
	// this profile's values laid over it, so comparing against itself would find
	// no disagreement and store nothing; and the file on disk carries whatever
	// profile was active the last time anything saved it.
	overlay, err := config.ExtractOverlaySections(*manager.cfg, manager.machine)
	if err != nil {
		log.Printf("profile settings: the per-profile sections could not be captured and are unchanged on disk: %v", err)
		return nil
	}
	return overlay
}

func (manager *Manager) saveActiveLocked() error {
	current, err := manager.readSettings(manager.cfg.Profiles.Active)
	if err != nil {
		return err
	}
	if _, err := config.EnsureAgentOwnerIDs(manager.cfg.Agents); err != nil {
		return err
	}
	current.Agents = cloneAgents(manager.cfg.Agents)
	current.Deliver = manager.cfg.Deliver
	current.Notifications = manager.cfg.Notifications
	// and the rest of what this profile owns.
	current.Overlay = manager.overlayOfLive()
	return manager.writeSettings(current)
}

func (manager *Manager) loadLocked(name string) error {
	settings, err := manager.readSettings(name)
	if err != nil {
		return err
	}
	changed, err := config.EnsureAgentOwnerIDs(settings.Agents)
	if err != nil {
		return err
	}
	if changed {
		if err := manager.writeSettings(settings); err != nil {
			return err
		}
	}
	if manager.apply(settings) {
		settings.Agents = cloneAgents(manager.cfg.Agents)
		return manager.writeSettings(settings)
	}
	return nil
}

func (manager *Manager) apply(settings Settings) bool {
	// and everything else this profile has an opinion about. A key it
	// does not carry keeps the MACHINE's value, which is the inheritance -- so
	// the machine's sections are restored first and the overlay laid over those.
	// Applying the overlay alone would leave the PREVIOUS profile's answers in
	// place for every key this profile is silent about, which is how a new
	// profile came to read the old one's text size.
	if err := config.SelectProfile(manager.cfg, manager.machine, settings.Overlay); err != nil {
		log.Printf("profile %s: its saved settings could not be applied and the machine defaults are in use: %v", settings.Name, err)
	}
	// The three fields that were per-profile before this item are assigned LAST,
	// because the reset above restores the machine's agents, delivery and
	// notifications too and these are the profile's own. Their storage is the
	// struct rather than the overlay, and this is the order that makes the two
	// kinds of storage agree.
	manager.cfg.Agents = cloneAgents(settings.Agents)
	config.UpgradeAgentToolsets(manager.cfg.Agents)
	modelsMigrated := manager.cfg.NormalizeAgentModels()
	manager.cfg.Deliver = settings.Deliver
	manager.cfg.Notifications = settings.Notifications
	return modelsMigrated
}

func (manager *Manager) readSettings(name string) (Settings, error) {
	data, err := os.ReadFile(filepath.Join(manager.Root(name), settingsFile))
	if err != nil {
		return Settings{}, err
	}
	var value Settings
	if err := json.Unmarshal(data, &value); err != nil {
		return Settings{}, err
	}
	return value, nil
}

func (manager *Manager) writeSettings(settings Settings) error {
	if err := os.MkdirAll(manager.Root(settings.Name), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteSettingsFile(filepath.Join(manager.Root(settings.Name), settingsFile), append(data, '\n'))
}

func migrateExistingRoot(dataRoot, profileRoot string) error {
	for _, name := range profileDirectories {
		// The installer and launcher intentionally keep their diagnostic files
		// under the install-wide data root. On Windows an open file prevents the
		// logs directory itself from being renamed while the first application
		// process starts. Copy the existing diagnostics into the username profile
		// and leave that bootstrap directory in place; all application logs after
		// profile selection use the copied profile directory.
		if name == "logs" {
			if err := copyDirectoryIfPresent(filepath.Join(dataRoot, name), filepath.Join(profileRoot, name)); err != nil {
				return err
			}
			continue
		}
		if err := moveIfPresent(filepath.Join(dataRoot, name), filepath.Join(profileRoot, name)); err != nil {
			return err
		}
	}
	for _, name := range profileFiles {
		if err := moveIfPresent(filepath.Join(dataRoot, name), filepath.Join(profileRoot, name)); err != nil {
			return err
		}
	}
	return nil
}

func copyDirectoryIfPresent(source, target string) error {
	info, err := os.Stat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("profile migration source is not a directory: %s", source)
	}
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("profile migration target already exists: %s", target)
	} else if !os.IsNotExist(err) {
		return err
	}
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o700)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("profile migration refuses log symlink: %s", path)
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		inputCloseErr := input.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if inputCloseErr != nil {
			return inputCloseErr
		}
		return closeErr
	})
}

func moveIfPresent(source, target string) error {
	if _, err := os.Stat(source); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("profile migration target already exists: %s", target)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.Rename(source, target)
}

func currentUsername() (string, error) {
	value, err := user.Current()
	if err != nil {
		return "", err
	}
	name := value.Username
	if index := strings.LastIndexAny(name, `\/`); index >= 0 {
		name = name[index+1:]
	}
	return name, nil
}

func cloneAgents(values []config.Agent) []config.Agent {
	result := make([]config.Agent, len(values))
	copy(result, values)
	for index := range result {
		result[index].Toolset = append([]string(nil), result[index].Toolset...)
	}
	return result
}

// MachineBaseline is the machine's per-profile sections as they were before any
// profile was applied. the web layer writes the machine file too, and
// it must write the same baseline this manager reasons about rather than a
// second one of its own.
func (manager *Manager) MachineBaseline() config.Overlay {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	out := config.Overlay{}
	for key, value := range manager.machine {
		out[key] = value
	}
	return out
}

// SaveMachine writes the machine's configuration file without the active
// profile's values in it.
func (manager *Manager) SaveMachine(cfg config.Config) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	// The opinion is the profile's STORED overlay, not the live disagreement.
	//
	// The difference decides a first run. A value setup has just created
	// disagrees with the baseline too, and reading the opinion from memory would
	// call it the profile's and restore the baseline over it -- which is how
	// saving the first connection came back "agents: at least one agent is
	// required". A route whose write IS per-profile goes through
	// saveProfileConfig, which stores the profile FIRST, so by the time this runs
	// the file already says what the profile owns.
	settings, err := manager.readSettings(manager.cfg.Profiles.Active)
	if err != nil {
		return config.SaveMachine(cfg, manager.machine, nil, manager.configPath)
	}
	return config.SaveMachine(cfg, manager.machine, settings.Overlay, manager.configPath)
}

// Settings reads one profile's stored settings. asserts through it
// that a per-profile write reached the profile's own file rather than the
// machine's.
func (manager *Manager) Settings(name string) (Settings, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.readSettings(name)
}

// reportDrift names the machine sections a profile's values have leaked into.
// the drift is on disk before this release fixes the writers, and
// a fix that only prevents NEW drift leaves the wrong values in place silently.
//
// It reports rather than repairs, and the reason is that repair is not possible
// from the file alone: the value a section drifted FROM is gone, and putting a
// default there would overwrite a machine setting the operator meant to make.
// So it says which sections and lets the operator decide.
func (manager *Manager) reportDrift(name string) {
	settings, err := manager.readSettings(name)
	if err != nil {
		return
	}
	machine, _, _, err := config.Load(manager.configPath)
	if err != nil || machine == nil {
		return
	}
	drifted, err := config.DriftedSections(*machine, settings.Overlay)
	if err != nil || len(drifted) == 0 {
		return
	}
	log.Printf("profile settings: the machine's %s now match profile %s exactly, which means an earlier build wrote this profile's values into the machine's defaults; a new profile will inherit them. See NOTES.md rel-1.21.0 for what to check.",
		strings.Join(drifted, ", "), name)
}
