package skills

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"harness/internal/config"
)

const ownedSkillLimit = 64
const ownedSkillBytes = 64 * 1024
const OwnedSettingPrefix = "owned/"

// OwnerRoot is beside the stable owner's memory file.
func OwnerRoot(owners, owner string) string {
	if owners == "" || !config.ValidAgentOwnerID(owner) {
		return ""
	}
	return filepath.Join(owners, owner, "skills")
}

func OwnedCatalog(root string) ([]Skill, string) {
	list, block, _ := ReadOwnedCatalog(root, nil)
	return list, block
}

func ReadOwnedCatalog(root string, settings map[string]Setting) ([]Skill, string, error) {
	if root == "" {
		return nil, "", nil
	}
	owned, err := openOwnedDirectory(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	defer owned.Close()
	directory, err := owned.Open(".")
	if err != nil {
		return nil, "", err
	}
	entries, readErr := directory.ReadDir(ownedSkillLimit + 1)
	_ = directory.Close()
	if errors.Is(readErr, io.EOF) {
		readErr = nil
	}
	var list []Skill
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !ValidName(name) || len(list) >= ownedSkillLimit {
			continue
		}
		relative := filepath.Join(name, "SKILL.md")
		file, err := owned.Open(relative)
		if err != nil {
			readErr = errors.Join(readErr, err)
			continue
		}
		body, err := io.ReadAll(io.LimitReader(file, ownedSkillBytes+1))
		_ = file.Close()
		declared, description, exclusion, _, reason := frontmatter(string(body))
		if err == nil && len(body) <= ownedSkillBytes && declared == name && reason == "" {
			setting, configured := settings[OwnedSettingPrefix+name]
			list = append(list, Skill{Name: name, Description: description, Exclusion: exclusion, Path: filepath.Join(root, relative), Valid: true, Enabled: !configured || setting.Enabled, Source: "written by this agent"})
		} else {
			readErr = errors.Join(readErr, errors.New("invalid owned skill"))
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	var lines []string
	for index := range list {
		skill := &list[index]
		if !skill.Enabled {
			continue
		}
		line := strings.Replace(promptIndexLine(*skill), "skill:/"+skill.Name+"/SKILL.md", filepath.ToSlash(skill.Path), 1)
		skill.IndexTokens = estimateTokens(line)
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return list, "", readErr
	}
	return list, "## Your skills\n" + strings.Join(lines, "\n"), readErr
}

// WriteOwned changes only the named SKILL.md. The owning server serializes
// its writes with removal and promotion to shared.
func WriteOwned(root, name, body string) (string, error) {
	if root == "" || !ValidName(name) || len(body) > ownedSkillBytes {
		return "", errors.New("invalid skill name or text longer than 64 KiB")
	}
	declared, _, _, _, reason := frontmatter(body)
	if declared != name || reason != "" {
		return "", errors.New("SKILL.md needs matching name and description in its front matter")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	owned, err := openOwnedDirectory(root)
	if err != nil {
		return "", err
	}
	defer owned.Close()
	target := filepath.Join(name, "SKILL.md")
	change := "Updated"
	if _, err := owned.Stat(target); os.IsNotExist(err) {
		directory, err := owned.Open(".")
		if err != nil {
			return "", err
		}
		names, readErr := directory.Readdirnames(ownedSkillLimit + 1)
		_ = directory.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return "", readErr
		}
		count := len(names)
		for _, entry := range names {
			if entry == ".versions" {
				count--
			}
		}
		if count >= ownedSkillLimit {
			return "", errors.New("this agent has reached its 64-skill limit")
		}
		change = "Created"
	} else if err != nil {
		return "", err
	}
	if err := owned.MkdirAll(name, 0700); err != nil {
		return "", err
	}
	return change, writeSkillFile(owned, name, body)
}

func writeSkillFile(root *os.Root, name, body string) error {
	temporary := filepath.Join(name, ".skill-"+rand.Text())
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, writeErr := file.WriteString(body)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(temporary, filepath.Join(name, "SKILL.md"))
}

func RemoveOwned(root, name string) error {
	if root == "" || !ValidName(name) {
		return errors.New("invalid owned skill")
	}
	owned, err := openOwnedDirectory(root)
	if err != nil {
		return err
	}
	defer owned.Close()
	if err := owned.Remove(filepath.Join(name, "SKILL.md")); err != nil {
		return err
	}
	_ = owned.Remove(name)
	return nil
}

func OpenOwned(root, name string) (*os.File, error) {
	if root == "" || !ValidName(name) {
		return nil, errors.New("invalid owned skill")
	}
	owned, err := openOwnedDirectory(root)
	if err != nil {
		return nil, err
	}
	defer owned.Close()
	return owned.Open(filepath.Join(name, "SKILL.md"))
}

func openOwnedDirectory(root string) (*os.Root, error) {
	owner := filepath.Dir(root)
	owners, err := filepath.EvalSymlinks(filepath.Dir(owner))
	if err != nil {
		return nil, err
	}
	actual, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if relative, err := filepath.Rel(owners, actual); err != nil || relative != filepath.Join(filepath.Base(owner), "skills") {
		return nil, errors.New("owned skill directory points outside its owner")
	}
	return os.OpenRoot(actual)
}

// ShareOwned refuses collisions, including the bundled skills, and removes
// the private file only after the shared copy has been written.
func ShareOwned(root, shared, name string) error {
	file, err := OpenOwned(root, name)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, ownedSkillBytes+1))
	_ = file.Close()
	if err != nil || len(data) > ownedSkillBytes {
		return errors.New("could not read the owned skill")
	}
	if _, err := os.Lstat(filepath.Join(shared, ".included", name)); !os.IsNotExist(err) {
		return errors.New("a bundled skill already uses this name")
	}
	if err := os.MkdirAll(shared, 0700); err != nil {
		return err
	}
	directory, err := os.OpenRoot(shared)
	if err != nil {
		return err
	}
	defer directory.Close()
	target := filepath.Join(name, "SKILL.md")
	if err := directory.Mkdir(name, 0700); err != nil {
		if !os.IsExist(err) {
			return err
		}
		prior, err := directory.Open(target)
		if err != nil {
			return errors.New("a shared skill folder already uses this name")
		}
		saved, err := io.ReadAll(io.LimitReader(prior, ownedSkillBytes+1))
		_ = prior.Close()
		if err != nil || !bytes.Equal(saved, data) {
			return errors.New("a different shared skill already uses this name")
		}
		return RemoveOwned(root, name)
	}
	if err := writeSkillFile(directory, name, string(data)); err != nil {
		_ = directory.Remove(name)
		return err
	}
	if err := RemoveOwned(root, name); err != nil {
		_ = directory.Remove(target)
		_ = directory.Remove(name)
		return err
	}
	return nil
}
