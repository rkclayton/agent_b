package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

type phoneAccessState struct {
	mu       sync.Mutex
	peer     string
	profile  string
	settings map[string]phonePermission
	folders  map[string]*phoneFolderGrant
	listing  phoneAccessListing
	pull     phoneAccessTransfer
	send     phoneAccessTransfer
	now      func() time.Time
	sweep    *time.Timer
	sweepAt  time.Time
}

func (a *phoneAccessState) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *phoneAccessState) setPeer(peer string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.peer == peer {
		return
	}
	a.clear()
	a.peer = peer
}

func (a *phoneAccessState) clear() {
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

func (a *phoneAccessState) removeFolder(id string) {
	a.closeFolder(id)
	delete(a.folders, id)
}

func (a *phoneAccessState) closeFolder(id string) {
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
func (a *phoneAccessState) scheduleSweep() {
	if a.now != nil {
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

func (a *phoneAccessState) listingOfGrants(cfg config.Config, local bool) map[string]any {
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

func (s *Server) localPhoneAccess(w http.ResponseWriter, r *http.Request) {
	if pairedDeviceAuthenticated(r) || !s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil {
		writeError(w, http.StatusForbidden, "manage phone access in local Settings", "phone_access")
		return
	}
	a := &s.phoneAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.scheduleSweep()
	profile := s.profileRoot()
	if a.profile != "" && a.profile != profile {
		a.clear()
	}
	if r.Method == http.MethodPost {
		var body struct {
			Action  string   `json:"action"`
			ID      string   `json:"id"`
			Path    string   `json:"path"`
			Write   bool     `json:"write"`
			Name    string   `json:"name"`
			Formats []string `json:"formats"`
		}
		if !decode(w, r, &body) {
			return
		}
		if a.peer == "" {
			writeError(w, http.StatusConflict, "pair a phone before granting access", "phone_access")
			return
		}
		a.profile = profile
		grant := phonePermission{write: body.Write, expires: a.clock().Add(time.Hour)}
		switch body.Action {
		case "grant_setting":
			if phoneSettingIndex(body.ID) < 0 {
				writeError(w, http.StatusBadRequest, "choose an available setting", "setting")
				return
			}
			if a.settings == nil {
				a.settings = make(map[string]phonePermission)
			}
			a.settings[body.ID] = grant
		case "revoke_setting":
			delete(a.settings, body.ID)
		case "grant_folder":
			if err := s.grantPhoneFolder(a, body.Path, grant); err != "" {
				writeError(w, http.StatusBadRequest, err, "folder")
				return
			}
		case "revoke_folder":
			a.removeFolder(body.ID)
		case "add_route", "remove_route":
			// item 379: a capture route is a standing PC setting for this paired phone
			if err := s.changeCaptureRoutes(a.peer, body.Action, body.ID, body.Name, body.Path, body.Formats); err != "" {
				writeError(w, http.StatusBadRequest, err, "route")
				return
			}
		default:
			writeError(w, http.StatusBadRequest, "choose a phone access action", "action")
			return
		}
	} else if r.Method != http.MethodGet {
		method(w)
		return
	}
	answer := a.listingOfGrants(s.ConfigSnapshot(), true)
	approved := []string{}
	for _, field := range phoneSettings {
		if grant, ok := a.settings[field.ID]; ok && grant.expires.After(a.clock()) {
			approved = append(approved, field.ID)
		}
	}
	answer["approved"], answer["paired"] = approved, a.peer != ""
	answer["routes"] = s.captureRoutesFor(a.peer)
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) grantPhoneFolder(a *phoneAccessState, name string, permission phonePermission) string {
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
	if s.protectedPhoneFolder(path) {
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

// protectedPhoneFolder is true for a folder in or around system and application data; a phone
// never reads or writes there, whether by a folder grant or a capture route (item 379).
func (s *Server) protectedPhoneFolder(path string) bool {
	for _, protected := range []string{s.profileRoot(), s.roots.Data, s.roots.Application, os.Getenv("SystemRoot"), os.Getenv("ProgramData"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA"), os.Getenv("APPDATA")} {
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

func (s *Server) scopedPhoneAccess(peer string, req appRequestUnit) []byte {
	a := &s.phoneAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	defer a.scheduleSweep()
	if peer == "" || peer != a.peer || a.profile != "" && s.profileRoot() != a.profile {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_access_required")
	}
	switch req.Route {
	case "phone.access":
		if !decodePhoneFields(req.Body, &struct{}{}) {
			return s.appProblem(req.ID, http.StatusBadRequest, "phone_access_required")
		}
		return s.appResponse(req.ID, http.StatusOK, a.listingOfGrants(s.ConfigSnapshot(), false))
	case "phone.setting.set":
		return s.setPhoneSetting(req, a)
	case "phone.folder.list", "phone.file.pull", "phone.file.send":
		return s.scopedPhoneFile(req, a)
	}
	return s.appProblem(req.ID, http.StatusNotImplemented, "phone_access_required")
}

func (s *Server) phoneChatFolderScope(peer string) bool {
	a := &s.phoneAccess
	a.mu.Lock()
	defer a.mu.Unlock()
	return peer != "" && peer == a.peer && (a.profile == "" || s.profileRoot() == a.profile)
}

func (s *Server) setPhoneSetting(req appRequestUnit, a *phoneAccessState) []byte {
	var asked struct {
		Setting string          `json:"setting"`
		Value   json.RawMessage `json:"value"`
	}
	if !decodePhoneFields(req.Body, &asked) || len(asked.Value) == 0 || len(asked.Value) > 128 || string(asked.Value) == "null" {
		return s.appProblem(req.ID, http.StatusBadRequest, "phone_access_required")
	}
	i := phoneSettingIndex(asked.Setting)
	grant, granted := a.settings[asked.Setting]
	if i < 0 || !granted || !grant.write {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_access_required")
	}
	if !grant.expires.After(a.clock()) {
		return s.appProblem(req.ID, http.StatusForbidden, "phone_scope_expired")
	}
	var value any
	if json.Unmarshal(asked.Value, &value) != nil {
		return s.appProblem(req.ID, http.StatusBadRequest, "phone_access_required")
	}
	field := phoneSettings[i]
	_, isBool := value.(bool)
	_, isNumber := value.(float64)
	_, isChoice := value.(string)
	if field.Kind == "switch" && !isBool || field.Kind == "number" && !isNumber || field.Kind == "choice" && !isChoice {
		return s.appProblem(req.ID, http.StatusBadRequest, "setting value has the wrong type")
	}
	var patch any = asked.Value
	parts := strings.Split(asked.Setting, ".")
	for i := len(parts) - 1; i >= 0; i-- {
		patch = map[string]any{parts[i]: patch}
	}
	encoded, _ := json.Marshal(patch)
	recorder := httptest.NewRecorder()
	s.saveSettingsRequest(recorder, httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(encoded)), true)
	if recorder.Code != http.StatusOK {
		var problem struct {
			Field string `json:"field"`
			Error string `json:"error"`
		}
		if recorder.Code == http.StatusBadRequest && json.Unmarshal(recorder.Body.Bytes(), &problem) == nil && problem.Field == field.ID {
			return s.appProblem(req.ID, recorder.Code, problem.Error)
		}
		return s.appProblem(req.ID, recorder.Code, "the PC could not save this setting")
	}
	field.Value, field.Writable = field.read(s.ConfigSnapshot()), true
	return s.appResponse(req.ID, http.StatusOK, field)
}

// The scoped dispatcher is attached to the already authenticated peer.
func phoneAccessRoute(route string) bool {
	return route == "phone.access" || route == "phone.setting.set" || route == "phone.folder.list" || route == "phone.file.pull" || route == "phone.file.send"
}
