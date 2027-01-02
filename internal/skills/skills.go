package skills

import (
	"bufio"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	productdocs "harness"
	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/hostplatform"
)

type Setting = config.SkillSetting
type Skill struct {
	Folder        string       `json:"folder,omitempty"`
	Name          string       `json:"name"`
	Description   string       `json:"description"`
	Exclusion     string       `json:"exclusion,omitempty"`
	Path          string       `json:"path"`
	Source        string       `json:"source"`
	LastRead      string       `json:"last_read"`
	Reason        string       `json:"reason,omitempty"`
	Enabled       bool         `json:"enabled"`
	Valid         bool         `json:"valid"`
	IndexTokens   int          `json:"index_tokens"`
	Warnings      []string     `json:"warnings,omitempty"`
	Included      bool         `json:"included,omitempty"`
	State         bool         `json:"state,omitempty"`
	StatePath     string       `json:"state_path,omitempty"`
	Capture       *CaptureFlow `json:"capture,omitempty"`
	CaptureKind   *CaptureKind `json:"capture_kind,omitempty"`
	CaptureHost   string       `json:"capture_service_host,omitempty"`
	CaptureFolder string       `json:"capture_folder,omitempty"`
	CaptureError  string       `json:"capture_error,omitempty"`
	CapturePaused bool         `json:"-"`
}

//go:embed included
var included embed.FS

func EnsureIncluded(root string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("included skills root must be absolute")
	}
	return fs.WalkDir(included, "included", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := included.ReadFile(name)
		if err != nil {
			return err
		}
		if name == "included/agent_b/SKILL.md" {
			help, err := productdocs.AgentHelp(nil)
			if err != nil {
				return err
			}
			data = append(data, help...)
		}
		path := filepath.Join(root, ".included", filepath.FromSlash(strings.TrimPrefix(name, "included/")))
		if current, readErr := os.ReadFile(path); readErr == nil && string(current) == string(data) {
			return nil
		}
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err = os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		return nil
	})
}

func Load(root, stateRoot, name string) (body, skillPath, statePath string, err error) {
	if !ValidName(name) {
		return "", "", "", fmt.Errorf("invalid skill name %q", name)
	}
	userDir := filepath.Join(root, name)
	skillPath = filepath.Join(userDir, "SKILL.md")
	_, statErr := os.Stat(userDir)
	var data []byte
	var readErr error
	if statErr == nil {
		data, readErr = os.ReadFile(skillPath)
	} else if os.IsNotExist(statErr) {
		skillPath = filepath.Join(root, ".included", name, "SKILL.md")
		data, readErr = os.ReadFile(skillPath)
	} else {
		readErr = statErr
	}
	if readErr != nil {
		return "", "", "", readErr
	}
	parsedName, _, _, state, reason := frontmatter(string(data))
	if reason != "" || parsedName != name {
		if reason == "" {
			reason = "frontmatter name does not match folder"
		}
		return "", "", "", fmt.Errorf("%s", reason)
	}
	if state {
		statePath = filepath.Join(stateRoot, name)
	}
	return string(data), skillPath, statePath, nil
}

func Inspect(source string) (Skill, string, []string, error) {
	path := filepath.Join(source, "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, "", nil, err
	}
	name, description, exclusion, _, reason := frontmatter(string(data))
	item := Skill{Name: name, Description: description, Exclusion: exclusion, Path: path, Valid: reason == "", Reason: reason}
	files := []string{}
	err = filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(source, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return item, string(data), files, err
}

// InspectSource previews either import shape without copying it. Chat proposals
// use this before raising the same card as a proposal drafted in the workspace.
func InspectSource(source string, max int64) (Skill, string, []string, error) {
	if !strings.EqualFold(filepath.Ext(source), ".zip") {
		return Inspect(source)
	}
	item, body, files, _, _, err := inspectZIP(source, max)
	return item, body, files, err
}

func inspectZIP(source string, max int64) (Skill, string, []string, map[string]attachment.ZIPFile, string, error) {
	entries, _, _, err := attachment.ReadZIP(source, max)
	if err != nil {
		return Skill{}, "", nil, nil, "", err
	}
	files, body, top := make([]string, 0, len(entries)), "", ""
	for entryName, entry := range entries {
		clean := path.Clean(strings.ReplaceAll(entryName, `\`, "/"))
		folder, relative, present := strings.Cut(strings.Trim(clean, "/"), "/")
		if entry.Refused != "" || !present || (top != "" && folder != top) {
			return Skill{}, "", nil, nil, "", fmt.Errorf("zip must contain one safe skill folder")
		}
		top = folder
		files = append(files, relative)
		if relative == "SKILL.md" {
			body = string(entry.Data)
		}
	}
	if body == "" {
		return Skill{}, "", nil, nil, "", fmt.Errorf("SKILL.md is missing")
	}
	sort.Strings(files)
	name, description, exclusion, _, reason := frontmatter(body)
	return Skill{Name: name, Description: description, Exclusion: exclusion, Path: source, Valid: reason == "", Reason: reason}, body, files, entries, top, nil
}

var validName = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func ValidName(name string) bool { return name == "agent_b" || validName.MatchString(name) }

func Scan(root, stateRoot string, settings map[string]Setting) ([]Skill, string) {
	entries, _ := os.ReadDir(root)
	list := make([]Skill, 0, len(entries))
	user := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			user[entry.Name()] = true
		}
	}
	includedEntries, _ := os.ReadDir(filepath.Join(root, ".included"))
	entries = append(entries, includedEntries...)
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		folder := entry.Name()
		if seen[folder] {
			continue
		}
		seen[folder] = true
		isIncluded := !user[folder]
		path := filepath.Join(root, folder, "SKILL.md")
		if isIncluded {
			path = filepath.Join(root, ".included", folder, "SKILL.md")
		}
		data, err := os.ReadFile(path)
		skill := Skill{Folder: folder, Path: path, Source: "written here", Valid: false, Included: isIncluded}
		if isIncluded {
			skill.Source = "included"
		}
		if err != nil {
			skill.Name, skill.Reason = folder, "SKILL.md is missing"
		} else {
			skill.Name, skill.Description, skill.Exclusion, skill.State, skill.Reason = frontmatter(string(data))
			skill.Valid = skill.Reason == ""
			if skill.Valid {
				if !hostplatform.Desktop && isIncluded && skill.Name == "price-watch" {
					skill.Valid = false
					skill.Reason = "This included skill needs Windows PowerShell."
				}
			}
			if skill.Valid {
				skill.Capture = captureFlow(string(data))
				skill.CaptureKind, skill.CaptureError = captureKind(string(data), path)
				if skill.CaptureError != "" {
					skill.Valid = false
					skill.Reason = skill.CaptureError
				}
				if skill.Capture != nil {
					skill.CaptureFolder = skill.Capture.Folder
				}
			}
			skill.Warnings = warnings(filepath.Dir(path), string(data))
			if skill.State {
				skill.StatePath = filepath.Join(stateRoot, skill.Name)
			}
		}
		key := skill.Name
		if key == "" {
			key = folder
		}
		setting, configured := settings[key]
		skill.Enabled, skill.LastRead = ((!configured && skill.CaptureKind == nil) || setting.Enabled) && skill.Valid, setting.LastRead
		skill.CapturePaused = setting.CapturePaused
		if setting.Source != "" && !isIncluded {
			skill.Source = setting.Source
		}
		skill.IndexTokens = estimateTokens(promptIndexLine(skill))
		list = append(list, skill)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	lines := []string{}
	hasState := false
	for _, skill := range list {
		if skill.Enabled && skill.CaptureKind == nil {
			lines = append(lines, promptIndexLine(skill))
			hasState = hasState || skill.StatePath != ""
		}
	}
	if len(lines) == 0 {
		return list, ""
	}
	header := "## Skills"
	if hasState {
		header += "\ns names store files in STATE/<name>. STATE=" + filepath.ToSlash(stateRoot)
	}
	return list, header + "\n" + strings.Join(lines, "\n")
}

func frontmatter(text string) (name, description, exclusion string, state bool, reason string) {
	s := bufio.NewScanner(strings.NewReader(text))
	if !s.Scan() || strings.TrimSpace(s.Text()) != "---" || !strings.Contains(text[3:], "\n---") {
		return "", "", "", false, "frontmatter must start with ---"
	}
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "---" {
			break
		}
		if key, value, ok := strings.Cut(line, ":"); ok {
			switch strings.TrimSpace(key) {
			case "name":
				name = strings.Trim(strings.TrimSpace(value), `"'`)
			case "description":
				description = strings.Trim(strings.TrimSpace(value), `"'`)
			case "exclusion":
				exclusion = strings.Trim(strings.TrimSpace(value), `"'`)
			case "state":
				state = strings.EqualFold(strings.TrimSpace(value), "true")
			}
		}
	}
	if !ValidName(name) {
		return name, description, exclusion, state, "name must be 1-64 lowercase letters, digits, or hyphens"
	}
	if description == "" || len(description) > 1024 {
		return name, description, exclusion, state, "description must be 1-1024 characters"
	}
	if exclusion != "" && (len([]rune(exclusion)) > 120 || len([]rune(description)) > 160 || strings.Contains(description+exclusion, "|")) {
		return name, description, exclusion, state, "exclusion requires a description of at most 160 characters and an exclusion of at most 120, without |"
	}
	return name, description, exclusion, state, ""
}

var link = regexp.MustCompile(`\]\(([^)]+)\)`)

func warnings(dir, text string) []string {
	out := []string{}
	if strings.Count(text, "\n")+1 > 500 {
		out = append(out, "SKILL.md is over 500 lines")
	}
	for _, match := range link.FindAllStringSubmatch(text, -1) {
		ref := strings.TrimSpace(strings.Split(match[1], "#")[0])
		if ref == "" || strings.Contains(ref, "://") {
			continue
		}
		if strings.Contains(ref, `\`) {
			out = append(out, "references must use forward slashes")
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(ref))
		if strings.Count(clean, "/") > 1 || strings.HasPrefix(clean, "../") {
			out = append(out, "references may be only one level deep")
			continue
		}
		if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(clean))); err == nil && strings.Count(string(data), "\n")+1 > 100 && !regexp.MustCompile(`(?mi)^#{1,6}\s+contents\s*$`).Match(data) {
			out = append(out, ref+" is over 100 lines without a contents heading")
		}
	}
	return out
}
func promptIndexLine(s Skill) string {
	folder := filepath.Base(filepath.Dir(s.Path))
	if s.Included {
		folder = ".included/" + folder
	}
	intent := conciseDescription(s.Description, 77)
	if s.Exclusion != "" && s.Valid {
		intent = s.Description + " | Exclusion: " + s.Exclusion
	}
	line := "skill:/" + folder + "/SKILL.md | " + s.Name + " | " + intent
	if s.StatePath != "" {
		line += " | s"
	}
	return line
}

// ResolveIndexPath expands only a skill definition from an index row.
// Ordinary paths retain their existing resolution and permission checks.
func ResolveIndexPath(root, value string) string {
	rel, ok := strings.CutPrefix(value, "skill:/")
	if !ok || root == "" || !fs.ValidPath(rel) || strings.ContainsAny(rel, `\:`) {
		return value
	}
	folder := strings.TrimPrefix(rel, ".included/")
	name, ok := strings.CutSuffix(folder, "/SKILL.md")
	if !ok || strings.Contains(name, "/") || strings.HasPrefix(name, ".") || !filepath.IsLocal(name) {
		return value
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// conciseDescription keeps a skill's index line within limit characters. A
// longer description ends at the last whole word that fits, followed by "…" to
// say it continues; it is never cut inside a word (item 34v).
func conciseDescription(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	cut := limit - 1
	for cut > 0 && !unicode.IsSpace(runes[cut]) {
		cut--
	}
	if cut == 0 {
		return string(runes[:limit-1]) + "…"
	}
	return strings.TrimRight(string(runes[:cut]), " ,;:-–—") + "…"
}
func estimateTokens(text string) int { n := len([]rune(text)); return (n + 3) / 4 }

func Import(root, source string, max int64) (Setting, error) {
	if strings.EqualFold(filepath.Ext(source), ".zip") {
		return importZIP(root, source, max)
	}
	data, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
	if err != nil {
		return Setting{}, err
	}
	name, _, _, _, reason := frontmatter(string(data))
	if reason != "" {
		return Setting{}, fmt.Errorf("%s", reason)
	}
	destination := filepath.Join(root, name)
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		return Setting{}, fmt.Errorf("skill %q already exists", name)
	}
	if err := os.CopyFS(destination, os.DirFS(source)); err != nil {
		return Setting{}, err
	}
	absolute, _ := filepath.Abs(source)
	return Setting{Name: name, Source: "imported from " + absolute, Enabled: false}, nil
}

func importZIP(root, source string, max int64) (Setting, error) {
	item, _, _, files, _, err := inspectZIP(source, max)
	if err != nil {
		return Setting{}, err
	}
	if !item.Valid {
		return Setting{}, fmt.Errorf("%s", item.Reason)
	}
	destination := filepath.Join(root, item.Name)
	if _, err = os.Stat(destination); !os.IsNotExist(err) {
		return Setting{}, fmt.Errorf("skill %q already exists", item.Name)
	}
	for entryName, entry := range files {
		_, relative, present := strings.Cut(strings.Trim(path.Clean(strings.ReplaceAll(entryName, `\`, "/")), "/"), "/")
		if !present || strings.HasSuffix(entryName, "/") {
			continue
		}
		target := filepath.Join(destination, filepath.FromSlash(relative))
		if err = os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Setting{}, err
		}
		if err = os.WriteFile(target, entry.Data, 0o600); err != nil {
			return Setting{}, err
		}
	}
	absolute, _ := filepath.Abs(source)
	return Setting{Name: item.Name, Source: "imported from " + absolute, Enabled: false}, nil
}
