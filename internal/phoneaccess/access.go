package phoneaccess

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"harness/internal/config"
)

const phoneFolderLimit = 16

type phonePermission struct {
	write   bool
	expires time.Time
}

type phoneFolderGrant struct {
	phonePermission
	id, path string
	root     *os.Root
}

type Access struct {
	mu       sync.Mutex
	peer     string
	profile  string
	settings map[string]phonePermission
	folders  map[string]*phoneFolderGrant
	listing  phoneAccessListing
	pull     phoneAccessTransfer
	send     phoneAccessTransfer
	Now      func() time.Time
	sweep    *time.Timer
	sweepAt  time.Time
	host     func() Deps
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
	for _, grant := range a.folders {
		if grant.root != nil {
			grant.root.Close()
		}
	}
	a.settings, a.folders = nil, nil
	a.profile = ""
}

func (a *Access) removeFolder(id string) {
	a.closeFolder(id)
	delete(a.folders, id)
}

func (a *Access) closeFolder(id string) {
	if a.listing.folder == id {
		a.listing.clear()
	}
	if a.pull.folder == id {
		a.pull.clear()
	}
	if a.send.folder == id {
		a.send.clear()
	}
	if grant := a.folders[id]; grant != nil && grant.root != nil {
		grant.root.Close()
		grant.root = nil
	}
}

// Calls hold mu. One timer releases idle files and Windows directory handles.
// Expired folder IDs survive as bounded tombstones until regrant or revocation.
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
	for _, grant := range a.folders {
		if grant.root != nil {
			consider(grant.expires)
		}
	}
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
		for id, grant := range a.folders {
			if !grant.expires.After(now) {
				a.closeFolder(id)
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

// A new desktop control has no phone capability until it is explicitly admitted here
// and the local operator grants it. These values have no secret-bearing representations.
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
	Path     string `json:"path,omitempty"`
	Writable bool   `json:"writable"`
}

func (a *Access) listingOfGrants(cfg config.Config, local bool) map[string]any {
	now := a.clock()
	settings := []phoneSetting{}
	for _, field := range phoneSettings {
		grant, permitted := a.settings[field.ID]
		if permitted && !grant.expires.After(now) {
			permitted = false
		}
		if permitted || local {
			field.Value = field.read(cfg)
			field.Writable = permitted && grant.write
			settings = append(settings, field)
		}
	}
	folders := []phoneAccessFolder{}
	for _, grant := range a.folders {
		if !grant.expires.After(now) {
			continue
		}
		row := phoneAccessFolder{ID: grant.id, Label: filepath.Base(grant.path), Writable: grant.write}
		if local {
			row.Path = grant.path
		}
		folders = append(folders, row)
	}
	slices.SortFunc(folders, func(a, b phoneAccessFolder) int { return strings.Compare(a.Label, b.Label) })
	return map[string]any{"settings": settings, "folders": folders}
}

func phoneAccessID() (string, error) {
	var seed [16]byte
	_, err := rand.Read(seed[:])
	return hex.EncodeToString(seed[:]), err
}

// LocalInput is the PC's own change to what the paired phone may reach.
type LocalInput struct {
	Action  string   `json:"action"`
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Write   bool     `json:"write"`
	Name    string   `json:"name"`
	Formats []string `json:"formats"`
}

// Local is the PC's own phone access page: a GET lists it, a POST changes it first.
// decode reads the POST's body and answers a body that does not decode itself, in
// which case Local reports nothing to write.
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
			return refuse(http.StatusConflict, "pair a phone before granting access", "phone_access")
		}
		a.profile = profile
		grant := phonePermission{write: body.Write, expires: a.clock().Add(time.Hour)}
		switch body.Action {
		case "grant_setting":
			if phoneSettingIndex(body.ID) < 0 {
				return refuse(http.StatusBadRequest, "choose an available setting", "setting")
			}
			if a.settings == nil {
				a.settings = make(map[string]phonePermission)
			}
			a.settings[body.ID] = grant
		case "revoke_setting":
			delete(a.settings, body.ID)
		case "grant_folder":
			if err := a.grantFolder(d, body.Path, grant); err != "" {
				return refuse(http.StatusBadRequest, err, "folder")
			}
		case "revoke_folder":
			a.removeFolder(body.ID)
		case "add_route", "remove_route":
			// item 379: a capture route is a standing PC setting for this paired phone
			if err := d.ChangeRoutes(a.peer, body.Action, body.ID, body.Name, body.Path, body.Formats); err != "" {
				return refuse(http.StatusBadRequest, err, "route")
			}
		default:
			return refuse(http.StatusBadRequest, "choose a phone access action", "action")
		}
	} else if method != http.MethodGet {
		return refuse(405, "method not allowed", "method")
	}
	listing := a.listingOfGrants(d.Config(), true)
	approved := []string{}
	for _, field := range phoneSettings {
		if grant, ok := a.settings[field.ID]; ok && grant.expires.After(a.clock()) {
			approved = append(approved, field.ID)
		}
	}
	listing["approved"], listing["paired"] = approved, a.peer != ""
	listing["routes"] = d.RoutesFor(a.peer)
	return http.StatusOK, listing, true
}

func refuse(status int, message, field string) (int, any, bool) {
	return status, map[string]string{"error": message, "field": field}, true
}

func (a *Access) grantFolder(d Deps, name string, permission phonePermission) string {
	if !filepath.IsAbs(name) {
		return "choose an absolute folder on this PC"
	}
	path, err := filepath.EvalSymlinks(filepath.Clean(name))
	if err != nil {
		return "the PC could not open that folder"
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "the PC could not open that folder"
	}
	owned := false
	defer func() {
		if !owned {
			root.Close()
		}
	}()
	directory, err := root.Open(".")
	if err != nil {
		return "the PC could not open that folder"
	}
	path, err = phoneDirectoryPath(directory, path)
	directory.Close()
	if err != nil || !filepath.IsAbs(path) {
		return "the PC could not identify that folder"
	}
	if ProtectedFolder(path, d.Protected...) {
		return "choose a folder outside protected system and application data"
	}
	for id, old := range a.folders {
		if !old.expires.After(a.clock()) || strings.EqualFold(old.path, path) {
			a.removeFolder(id)
		}
	}
	if len(a.folders) >= phoneFolderLimit {
		return "revoke a folder before granting another"
	}
	id, err := phoneAccessID()
	if err != nil {
		return "the PC could not grant folder access"
	}
	if a.folders == nil {
		a.folders = make(map[string]*phoneFolderGrant)
	}
	a.folders[id] = &phoneFolderGrant{phonePermission: permission, id: id, path: path, root: root}
	owned = true
	return ""
}

// ProtectedFolder is true for a folder in or around system and application data, or in or
// around one of roots; a phone never reads or writes there, whether by a folder grant or a
// capture route (item 379).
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
	switch req.Route {
	case "phone.access":
		if !DecodeFields(req.Body, &struct{}{}) {
			return problem(http.StatusBadRequest, "phone_access_required")
		}
		return answer(http.StatusOK, a.listingOfGrants(d.Config(), false))
	case "phone.setting.set":
		return a.setSetting(d, req)
	case "phone.folder.list", "phone.file.pull", "phone.file.send":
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
	grant, granted := a.settings[asked.Setting]
	if i < 0 || !granted || !grant.write {
		return problem(http.StatusForbidden, "phone_access_required")
	}
	if !grant.expires.After(a.clock()) {
		return problem(http.StatusForbidden, "phone_scope_expired")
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
	// A granted setting is saved as the settings page saves it, without the page's replay guard.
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
