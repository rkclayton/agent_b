package phoneaccess

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"harness/internal/chatstore"
	"harness/internal/config"
)

type phoneFolder struct {
	id   string
	root *os.Root
}

type Access struct {
	mu      sync.Mutex
	peer    string
	profile string
	folders map[string]string
	listing phoneAccessListing
	pull    phoneAccessTransfer
	send    phoneAccessTransfer
	Now     func() time.Time
	sweep   *time.Timer
	sweepAt time.Time
	host    func() Deps
}

func (a *Access) clock() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Access) SetPeer(peer string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.peer == peer {
		return
	}
	a.clear()
	a.peer = peer
}

func (a *Access) clear() {
	if a.sweep != nil {
		a.sweep.Stop()
		a.sweep = nil
	}
	a.listing.clear()
	a.pull.clear()
	a.send.clear()
	a.folders = nil
	a.profile = ""
}

// Calls hold mu. One timer releases idle cursors and transfer files.
func (a *Access) scheduleSweep() {
	if a.Now != nil {
		return
	}
	var next time.Time
	consider := func(at time.Time) {
		if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	consider(a.listing.expires)
	consider(a.pull.expires)
	consider(a.send.expires)
	if next.IsZero() || a.sweep != nil && !next.Before(a.sweepAt) {
		return
	}
	if a.sweep != nil {
		a.sweep.Stop()
	}
	var planned *time.Timer
	planned = time.AfterFunc(time.Until(next), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.sweep != planned {
			return
		}
		a.sweep = nil
		now := a.clock()
		if !a.listing.expires.After(now) {
			a.listing.clear()
		}
		for _, transfer := range []*phoneAccessTransfer{&a.pull, &a.send} {
			if !transfer.expires.After(now) {
				transfer.clear()
			}
		}
		a.scheduleSweep()
	})
	a.sweep, a.sweepAt = planned, next
}

type phoneSetting struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Group    string   `json:"group"`
	Kind     string   `json:"kind"`
	Choices  []string `json:"choices,omitempty"`
	Min      int      `json:"min,omitempty"`
	Max      int      `json:"max,omitempty"`
	Value    any      `json:"value"`
	Writable bool     `json:"writable"`
	read     func(config.Config) any
}

// Only settings without secret-bearing representations belong here.
var phoneSettings = []phoneSetting{
	{ID: "chat.text_size", Label: "Text size", Group: "Appearance", Kind: "number", Min: 9, Max: 32, read: func(c config.Config) any { n, _ := config.ChatTextPixels(c.Chat.TextSize); return n }},
	{ID: "chat.text_color", Label: "Text colour", Group: "Appearance", Kind: "choice", Choices: config.ChatTextColors, read: func(c config.Config) any {
		if c.Chat.TextColor == "" {
			return "default"
		}
		return c.Chat.TextColor
	}},
	{ID: "background_color", Label: "Background colour", Group: "Appearance", Kind: "choice", Choices: config.BackgroundColors, read: func(c config.Config) any { return c.BackgroundColor }},
	{ID: "updates.auto_check", Label: "Check for updates", Group: "About", Kind: "switch", read: func(c config.Config) any { return c.Updates.AutoCheck }},
}

func phoneSettingIndex(id string) int {
	return slices.IndexFunc(phoneSettings, func(setting phoneSetting) bool { return setting.ID == id })
}

type phoneAccessFolder struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Writable bool   `json:"writable"`
}

func (a *Access) catalog(d Deps) (map[string]any, error) {
	cfg := d.Config()
	settings := slices.Clone(phoneSettings)
	for i, field := range settings {
		settings[i].Value = field.read(cfg)
		settings[i].Writable = true
	}
	paths := make(map[string]string)
	folders := []phoneAccessFolder{}
	add := func(label, path string) {
		if !filepath.IsAbs(path) {
			return
		}
		sum := sha256.Sum256([]byte(chatstore.WorkspaceKey(path)))
		id := hex.EncodeToString(sum[:16])
		if _, exists := paths[id]; exists {
			return
		}
		paths[id] = path
		folders = append(folders, phoneAccessFolder{ID: id, Label: label, Writable: true})
	}
	drives, err := driveRoots()
	if err != nil {
		return nil, err
	}
	for _, drive := range drives {
		add(drive, drive)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	add("Home", home)
	headings, err := d.Headings()
	if err != nil {
		return nil, err
	}
	for label, path := range headings {
		add(label, path)
	}
	slices.SortFunc(folders, func(a, b phoneAccessFolder) int { return strings.Compare(a.Label, b.Label) })
	a.folders = paths
	return map[string]any{"settings": settings, "folders": folders}, nil
}

func phoneAccessID() (string, error) {
	var seed [16]byte
	_, err := rand.Read(seed[:])
	return hex.EncodeToString(seed[:]), err
}

// LocalInput is a change to a capture route.
type LocalInput struct {
	Action  string   `json:"action"`
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	Formats []string `json:"formats"`
}

// Local configures capture destinations on the PC.
func (a *Access) Local(method string, decode func(*LocalInput) bool) (status int, body any, write bool) {
	d := a.deps()
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.scheduleSweep()
	profile := d.Profile
	if a.profile != "" && a.profile != profile {
		a.clear()
	}
	if method == http.MethodPost {
		var body LocalInput
		if !decode(&body) {
			return 0, nil, false
		}
		if a.peer == "" {
			return refuse(http.StatusConflict, "pair a phone before adding a capture route", "phone_access")
		}
		a.profile = profile
		switch body.Action {
		case "add_route", "remove_route":
			// item 379: a capture route is a standing PC setting for this paired phone
			if err := d.ChangeRoutes(a.peer, body.Action, body.ID, body.Name, body.Path, body.Formats); err != "" {
				return refuse(http.StatusBadRequest, err, "route")
			}
		default:
			return refuse(http.StatusBadRequest, "choose a capture route action", "action")
		}
	} else if method != http.MethodGet {
		return refuse(405, "method not allowed", "method")
	}
	return http.StatusOK, map[string]any{"paired": a.peer != "", "routes": d.RoutesFor(a.peer)}, true
}

func refuse(status int, message, field string) (int, any, bool) {
	return status, map[string]string{"error": message, "field": field}, true
}

// ProtectedFolder checks destinations for automatic capture routing.
func ProtectedFolder(path string, roots ...string) bool {
	for _, protected := range append(slices.Clone(roots), os.Getenv("SystemRoot"), os.Getenv("ProgramData"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")) {
		if protected == "" {
			continue
		}
		// compare resolved forms too: a short (8.3) or linked name must not hide a protected folder
		forms := []string{protected}
		if resolved, err := filepath.EvalSymlinks(protected); err == nil {
			forms = append(forms, resolved)
		}
		for _, form := range forms {
			if phonePathContains(path, form) || phonePathContains(form, path) {
				return true
			}
		}
	}
	return false
}

func phonePathContains(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Request is one request unit from the paired phone.
type Request struct {
	ID, Route string
	Body      json.RawMessage
}

// Scoped answers a phone access request from peer.
func (a *Access) Scoped(peer string, req Request) (int, any) {
	d := a.deps()
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.scheduleSweep()
	if peer == "" || peer != a.peer || a.profile != "" && d.Profile != a.profile {
		return problem(http.StatusForbidden, "phone_access_required")
	}
	a.profile = d.Profile
	switch req.Route {
	case "phone.access":
		if !DecodeFields(req.Body, &struct{}{}) {
			return problem(http.StatusBadRequest, "phone_access_required")
		}
		listing, err := a.catalog(d)
		if err != nil {
			return pathFailure("catalog", err)
		}
		return answer(http.StatusOK, listing)
	case "phone.setting.set":
		return a.setSetting(d, req)
	case "phone.folder.list", "phone.file.pull", "phone.file.send":
		if a.folders == nil {
			if _, err := a.catalog(d); err != nil {
				return pathFailure("catalog", err)
			}
		}
		return a.scopedFile(req)
	}
	return problem(http.StatusNotImplemented, "phone_access_required")
}

// ChatFolderScope is whether peer is the paired phone of this profile.
func (a *Access) ChatFolderScope(peer string) bool {
	profile := a.deps().Profile
	a.mu.Lock()
	defer a.mu.Unlock()
	return peer != "" && peer == a.peer && (a.profile == "" || profile == a.profile)
}

// Peer is the paired phone.
func (a *Access) Peer() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.peer
}

func (a *Access) setSetting(d Deps, req Request) (int, any) {
	var asked struct {
		Setting string          `json:"setting"`
		Value   json.RawMessage `json:"value"`
	}
	if !DecodeFields(req.Body, &asked) || len(asked.Value) == 0 || len(asked.Value) > 128 || string(asked.Value) == "null" {
		return problem(http.StatusBadRequest, "phone_access_required")
	}
	i := phoneSettingIndex(asked.Setting)
	if i < 0 {
		return problem(http.StatusForbidden, "phone_access_required")
	}
	var value any
	if json.Unmarshal(asked.Value, &value) != nil {
		return problem(http.StatusBadRequest, "phone_access_required")
	}
	field := phoneSettings[i]
	_, isBool := value.(bool)
	_, isNumber := value.(float64)
	_, isChoice := value.(string)
	if field.Kind == "switch" && !isBool || field.Kind == "number" && !isNumber || field.Kind == "choice" && !isChoice {
		return problem(http.StatusBadRequest, "setting value has the wrong type")
	}
	var patch any = asked.Value
	parts := strings.Split(asked.Setting, ".")
	for i := len(parts) - 1; i >= 0; i-- {
		patch = map[string]any{parts[i]: patch}
	}
	encoded, _ := json.Marshal(patch)
	// An offered setting is saved as the settings page saves it, without the page's replay guard.
	status, body := d.Save(encoded)
	if status != http.StatusOK {
		if refused, ok := body.(map[string]string); ok && status == http.StatusBadRequest && refused["field"] == field.ID {
			return problem(status, refused["error"])
		}
		return problem(status, "the PC could not save this setting")
	}
	field.Value, field.Writable = field.read(d.Config()), true
	return answer(http.StatusOK, field)
}

// Route is whether route is a phone access request; the scoped dispatcher is attached
// to the already authenticated peer.
func Route(route string) bool {
	return route == "phone.access" || route == "phone.setting.set" || route == "phone.folder.list" || route == "phone.file.pull" || route == "phone.file.send"
}
