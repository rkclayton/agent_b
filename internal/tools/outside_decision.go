package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"harness/internal/attachment"
	"harness/internal/config"
	"harness/internal/session"
)

type outsideDecision struct {
	card, missing string
	folders       []string
	trusted       bool
}

// statementBreak splits a command line into statements: && and || before the
// single separators, then ; | & and line breaks. A bare & is cmd's separator
// and PowerShell's call operator; splitting on it only makes more statements,
// and only a navigation statement is ever exempt (cold review: `cd
// /d C:\ & type <outside file>` was one statement headed by cd).
var statementBreak = regexp.MustCompile(`&&|\|\||[;|&\r\n]`)

var navigationVerbs = map[string]bool{
	"cd": true, "chdir": true, "pushd": true, "set-location": true, "sl": true,
	"push-location": true, "dir": true, "ls": true, "gci": true, "get-childitem": true, "tree": true,
}

// laterRead is a file-reading verb or form. After a directory change to an
// outside folder it would read relative to that folder, so the change counts
// as a read of it: `cd C:\secret; type key.txt` still reaches the card.
// The cold review widened it with the forms that read or carry a
// relative file after a directory change: certutil, robocopy, xcopy, fc,
// comp, print, archivers, Invoke-Expression, subshells, openers, uploaders,
// and any [IO.*] class.
var laterRead = regexp.MustCompile(`(?i)(^|[^a-z0-9_-])(type|cat|gc|get-content|more|less|head|tail|select-string|sls|findstr|copy|cp|copy-item|move|mv|move-item|import-\w+|get-filehash|format-hex|readall\w*|open|certutil|robocopy|xcopy|fc|comp|print|tar|7z|expand|expand-archive|compress-archive|makecab|iex|invoke-expression|invoke-command|icm|powershell|pwsh|cmd|start|start-process|saps|invoke-item|ii|notepad|curl|wget|iwr|irm|invoke-webrequest|invoke-restmethod|bitsadmin|streamreader)([^a-z0-9_-]|$)|\[(system\.)?io\.\w+\]|<`)

// laterWrite is a form that writes, moves or deletes. Agent_b's own
// data and install folders are read without a card only when no such form is in
// the statement or after it, so a path carried in a variable still asks.
var laterWrite = regexp.MustCompile(`(?i)(^|[^a-z0-9_-])(set-content|sc|add-content|ac|out-file|new-item|ni|remove-item|rm|ri|del|erase|rd|rmdir|mkdir|md|move|mv|move-item|copy|cp|copy-item|cpi|rename-item|ren|rni|clear-content|clc|set-item|tee|tee-object|writeall\w*|appendall\w*|streamwriter|icacls|takeown|attrib|open)([^a-z0-9_-]|$)|>`)

// Device targets and stream redirects do not write to a filesystem path.
var discardedOutput = regexp.MustCompile(`(?i)\d?>(&\d|\s*(?:\$null|` + dosCommandDeviceNames + `:?)(?:$|[\s;|&)]))`)

// ownFolders are Agent_b's own data and install folders.
func ownFolders() []config.TrustedFolder {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return nil
	}
	return []config.TrustedFolder{{Path: filepath.Join(local, "Agent_b")}, {Path: filepath.Join(local, "Programs", "Agent_b")}}
}

func writes(source string) bool {
	return laterWrite.MatchString(discardedOutput.ReplaceAllString(source, " "))
}

var skillStatementBreak = regexp.MustCompile(`&&|\|\||[;|\r\n]`)
var shellVariable = regexp.MustCompile(`(?i)\$([a-z_][a-z0-9_]*)`)
var assignedLiteral = regexp.MustCompile(`(?i)^\s*\$([a-z_][a-z0-9_]*)\s*=\s*["']([^"']+)["']`)
var skillWriteVerb = regexp.MustCompile(`(?i)^(set-content|sc|add-content|ac|out-file|new-item|ni|remove-item|rm|ri|del|erase|rd|rmdir|mkdir|md|move|mv|move-item|copy|cp|copy-item|cpi|rename-item|ren|rni|clear-content|clc|set-item|tee|tee-object|icacls|takeown|attrib|open)$`)
var skillInlineWrite = regexp.MustCompile(`(?i)(writeall\w*|appendall\w*|streamwriter)|>`)

// SkillMutation identifies a write aimed at the skills root. The dispatcher
// uses it to raise the ordinary mutating card before any tool can make the
// change. File tools and command tools share this one classifier so a command
// cannot silently take a different path into the same folder.
func SkillMutation(name string, args map[string]any, s *session.Session) (string, string, bool) {
	if name == "write_file" || name == "edit_file" {
		path, _ := args["path"].(string)
		path = skillCandidate(path, s.Workspace)
		if s.IsSkillPath(path) {
			return path, skillName(path, s.SkillsRoot), true
		}
		return "", "", false
	}
	var source string
	if name == "run_script" {
		source, _ = args["source"].(string)
	} else if name == "shell" || name == "process" {
		if name == "process" && args["action"] != "start" {
			return "", "", false
		}
		source, _ = args["command"].(string)
	} else {
		return "", "", false
	}
	path, ok := skillCommandWriteTarget(source, s)
	if !ok {
		return "", "", false
	}
	return path, skillName(path, s.SkillsRoot), true
}

func skillCandidate(path, base string) string {
	path = ResolveNamedPath(path)
	candidate := filepath.FromSlash(path)
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(base, candidate)
	}
	return filepath.Clean(candidate)
}

func skillName(path, root string) string {
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == "." || strings.HasPrefix(relative, "..") {
		return filepath.Base(root)
	}
	if index := strings.IndexRune(relative, filepath.Separator); index >= 0 {
		relative = relative[:index]
	}
	return relative
}

func skillCommandWriteTarget(source string, s *session.Session) (string, bool) {
	variables, skillDir := map[string]string{}, ""
	for _, statement := range skillStatementBreak.Split(source, -1) {
		if match := assignedLiteral.FindStringSubmatch(statement); match != nil {
			variables[strings.ToLower(match[1])] = match[2]
		}
		verb := statementVerb(statement)
		paths := literalPaths(statement)
		if navigationVerbs[verb] && verb != "dir" && verb != "ls" && verb != "gci" && verb != "get-childitem" && verb != "tree" {
			if len(paths) > 0 {
				candidate := skillCandidate(paths[len(paths)-1], s.Workspace)
				if s.IsSkillPath(candidate) {
					skillDir = candidate
				} else {
					skillDir = ""
				}
			}
			continue
		}
		if !skillWriteVerb.MatchString(verb) && !skillInlineWrite.MatchString(discardedOutput.ReplaceAllString(statement, " ")) {
			continue
		}
		resolved := append([]string(nil), paths...)
		for _, match := range shellVariable.FindAllStringSubmatch(statement, -1) {
			if path := variables[strings.ToLower(match[1])]; path != "" {
				resolved = append(resolved, path)
			}
		}
		target := ""
		if verb == "copy" || verb == "cp" || verb == "copy-item" || verb == "cpi" || verb == "move" || verb == "mv" || verb == "move-item" {
			if len(resolved) > 0 {
				target = resolved[len(resolved)-1]
			}
		} else if len(resolved) > 0 {
			target = resolved[0]
		} else if skillDir != "" {
			target = skillDir
		}
		if target != "" {
			base := s.Workspace
			if skillDir != "" && !filepath.IsAbs(filepath.FromSlash(target)) {
				base = skillDir
			}
			target = skillCandidate(target, base)
			if s.IsSkillPath(target) {
				return target, true
			}
		}
	}
	return "", false
}
func pathListReason(prefix string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	if len(paths) > 12 {
		paths = append(paths[:12], fmt.Sprintf("and %d more", len(paths)-12))
	}
	return prefix + strings.Join(paths, ", ")
}

func statementVerb(statement string) string {
	fields := strings.Fields(strings.TrimLeft(strings.TrimSpace(statement), "&( "))
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(strings.Trim(fields[0], `"'`))
}

// statementArguments is a statement without its command word.
func statementArguments(statement string) string {
	fields := strings.Fields(strings.TrimLeft(strings.TrimSpace(statement), "&( "))
	if len(fields) < 2 {
		return ""
	}
	return strings.Join(fields[1:], " ")
}

// outsideCommandDecision classifies each literal outside path by the statement
// it sits in: an argument of a directory change or listing runs,
// unless a file read follows it in the same source; any other outside path is
// a read and raises the same card whether the path exists or not (a denied or
// unknown stat still counts as existing, 2fy's rule). Forms the guard cannot
// see — paths built at runtime, in variables — are as before: not seen.
func outsideCommandDecision(source string, s *session.Session, trusted []config.TrustedFolder) outsideDecision {
	outside := map[string]bool{}
	for _, path := range outsideLiteralPaths(source, s) {
		if s.IsSkillPath(path) {
			continue
		}
		outside[strings.ToLower(path)] = true
	}
	if len(outside) == 0 {
		return outsideDecision{}
	}
	cards, missing, folders := []string{}, []string{}, []string{}
	seen, own := map[string]bool{}, 0
	bounds := statementBreak.FindAllStringIndex(source, -1)
	start := 0
	for index := 0; index <= len(bounds); index++ {
		end, rest := len(source), ""
		if index < len(bounds) {
			end, rest = bounds[index][0], source[bounds[index][1]:]
		}
		statement := source[start:end]
		if index < len(bounds) {
			start = bounds[index][1]
		}
		// The read test covers the statement after its verb as well as the
		// rest of the source.
		verb := statementVerb(statement)
		navigation := navigationVerbs[verb] && !laterRead.MatchString(statementArguments(statement)) && !laterRead.MatchString(rest)
		for _, path := range outsideLiteralPaths(statement, s) {
			key := strings.ToLower(path)
			if !outside[key] || seen[key] || navigation {
				continue
			}
			seen[key] = true
			if trustedPath(path, trusted) {
				continue
			}
			if trustedPath(path, ownFolders()) && !writes(statement) && !writes(rest) {
				own++
				continue
			}
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
				hint := missingPathHint(path)
				missing = append(missing, hint)
				cards = append(cards, hint)
			} else {
				cards = append(cards, path)
			}
			folders = appendUniquePath(folders, holdingFolder(path))
		}
	}
	// folders that share a parent under the user's profile are one
	// question about that parent.
	if home, err := os.UserHomeDir(); err == nil && len(folders) > 1 {
		parent := folders[0]
		for _, folder := range folders[1:] {
			for !pathInsideRoot(parent, folder) && filepath.Dir(parent) != parent {
				parent = filepath.Dir(parent)
			}
		}
		if pathInsideRoot(home, parent) && !strings.EqualFold(filepath.Clean(home), filepath.Clean(parent)) {
			folders = []string{parent}
		}
	}
	return outsideDecision{
		card:    pathListReason("names a path outside the folder: ", cards),
		missing: "",
		folders: folders,
		trusted: len(seen)-own > len(cards)+len(missing),
	}
}

func missingPathHint(missing string) string {
	for folder := filepath.Dir(missing); folder != filepath.Dir(folder); folder = filepath.Dir(folder) {
		candidate := folder + ".zip"
		archive, _, _, err := attachment.ReadZIP(candidate, 8<<20)
		if err != nil {
			continue
		}
		wanted := filepath.ToSlash(strings.TrimPrefix(missing, filepath.Dir(folder)+string(filepath.Separator)))
		if file, ok := archive[wanted]; ok && file.Refused == "" {
			return missing + " (probably inside " + candidate + "; read " + candidate + string(filepath.Separator) + filepath.FromSlash(wanted) + ")"
		}
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(missing), "*", filepath.Base(missing)))
	if len(matches) > 0 {
		return missing + " (probably at " + matches[0] + ")"
	}
	return missing
}

func trustedPath(path string, entries []config.TrustedFolder) bool {
	return trustedPathUsing(path, entries, session.RealPath)
}

func trustedPathUsing(path string, entries []config.TrustedFolder, resolve func(string) (string, error)) bool {
	return trustedRootUsing(path, entries, resolve, false) != ""
}

func trustedRootUsing(path string, entries []config.TrustedFolder, resolve func(string) (string, error), mostSpecific bool) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	// File operations may ask for a glob such as logs\*.log. Judge it by
	// the nearest resolvable ancestor. Code needs the actual project path.
	real, err := resolve(path)
	for current := filepath.Clean(path); !mostSpecific && err != nil && filepath.Dir(current) != current; current = filepath.Dir(current) {
		real, err = resolve(filepath.Dir(current))
	}
	if err != nil {
		return ""
	}
	// Resolve local roots first. A mapped drive or a local link into a share
	// is identified by the resolved target, not by its spelling in the call.
	best := ""
	for _, network := range []bool{false, true} {
		if network && !session.NetworkPath(real) {
			break
		}
		for _, entry := range entries {
			if session.NetworkPath(entry.Path) != network {
				continue
			}
			if root, err := resolve(entry.Path); err == nil && within(root, real) {
				if !mostSpecific {
					return root
				}
				if len(root) > len(best) {
					best = root
				}
			}
		}
	}
	return best
}

func holdingFolder(path string) string {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return filepath.Clean(path)
	}
	return filepath.Dir(path)
}

func appendUniquePath(paths []string, path string) []string {
	for _, existing := range paths {
		if strings.EqualFold(existing, path) {
			return paths
		}
	}
	return append(paths, path)
}
