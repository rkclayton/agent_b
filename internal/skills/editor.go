package skills

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const editBytes = 1 << 20
const versionLayout = "20060102T150405.000000000Z"

type EditRequest struct {
	Action, Name, Revision, Version string
	Description                     *string
	Files                           map[string]string
}
type EditFile struct {
	Name   string
	Size   int
	Text   *string `json:",omitempty"`
	Script bool
}
type Document struct {
	Name, Description, Instructions, Revision, Modified string
	Included, Override                                  bool
	Files                                               []EditFile
	Versions                                            []string
	Fields                                              []CaptureField
	Folder                                              string `json:"-"`
}
type skillTree struct {
	data     map[string][]byte
	modes    map[string]fs.FileMode
	paths    []string
	modified time.Time
}

func realDir(root *os.Root, path string) error {
	st, err := root.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s must be a directory, not a file or link", path)
	}
	return nil
}

func readTree(root *os.Root, path string) (skillTree, error) {
	t := skillTree{data: map[string][]byte{}, modes: map[string]fs.FileMode{}}
	if err := realDir(root, path); err != nil {
		return t, err
	}
	dir, err := root.OpenRoot(path)
	if err != nil {
		return t, err
	}
	defer dir.Close()
	total := 0
	err = fs.WalkDir(dir.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if len(t.paths) >= 512 {
			return errors.New("skill exceeds 512 entries")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		t.paths = append(t.paths, name)
		t.modes[name] = info.Mode()
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("links and special files cannot be opened")
		}
		f, err := dir.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		if !singleLink(f, info) {
			return errors.New("linked files cannot be opened")
		}
		b, err := io.ReadAll(io.LimitReader(f, editBytes+1))
		if err != nil {
			return err
		}
		total += len(b)
		if len(b) > editBytes || total > 8*editBytes {
			return errors.New("file exceeds 1 MiB or skill exceeds 8 MiB")
		}
		t.data[name] = b
		if name == "SKILL.md" {
			t.modified = info.ModTime()
		}
		return nil
	})
	if err == nil && t.data["SKILL.md"] == nil {
		err = errors.New("SKILL.md is missing")
	}
	return t, err
}

var headerEnd = regexp.MustCompile("(?m)^---[ \\t]*\\r?(?:\\n|$)")
var descriptionLine = regexp.MustCompile("(?m)^[ \\t]*description[ \\t]*:[^\\r\\n]*")
var scriptName = regexp.MustCompile(`(?i)\.(ps1|psm1|bat|cmd|sh|bash|py|js|mjs|vbs|rb|pl|exe|com)$`)

func splitSkill(body string) (string, string) {
	marks := headerEnd.FindAllStringIndex(body, 2)
	if len(marks) < 2 || marks[0][0] != 0 {
		return "", body
	}
	return body[:marks[1][1]], body[marks[1][1]:]
}
func editable(name string, b []byte) bool {
	return !strings.EqualFold(name, "destination.json") && !strings.EqualFold(name, "fields.json") && utf8.Valid(b) && !bytes.ContainsRune(b, 0)
}
func (t skillTree) document(path, name string, included, override bool) Document {
	body := string(t.data["SKILL.md"])
	_, desc, _, _, _ := frontmatter(body)
	_, instructions := splitSkill(body)
	doc := Document{Name: name, Folder: path, Description: desc, Instructions: instructions, Modified: t.modified.UTC().Format(time.RFC3339), Included: included, Override: override}
	hash := sha256.New()
	fmt.Fprintln(hash, included)
	for _, p := range t.paths {
		b := t.data[p]
		fmt.Fprintf(hash, "%q %d %d\n", p, t.modes[p], len(b))
		hash.Write(b)
		if t.modes[p].IsDir() || p == "SKILL.md" {
			continue
		}
		file := EditFile{Name: p, Size: len(b), Script: scriptName.MatchString(p) || bytes.HasPrefix(b, []byte("#!"))}
		if editable(p, b) {
			text := string(b)
			file.Text = &text
		}
		doc.Files = append(doc.Files, file)
	}
	doc.Revision = fmt.Sprintf("%x", hash.Sum(nil))
	if kind, why := captureKind(body, filepath.Join(path, "SKILL.md")); kind != nil && why == "" {
		doc.Fields = kind.Fields
	}
	return doc
}
func (t skillTree) change(q EditRequest, owned bool) error {
	head, body := splitSkill(string(t.data["SKILL.md"]))
	if head == "" || !strings.HasSuffix(head, "\n") {
		return errors.New("SKILL.md frontmatter needs opening and closing --- lines")
	}
	if q.Description != nil {
		desc := strings.TrimSpace(*q.Description)
		if strings.ContainsAny(desc, "\r\n\x00") || desc == "" || len(desc) > 1024 {
			return errors.New("description must be one line of 1–1024 bytes")
		}
		if !descriptionLine.MatchString(head) {
			head = strings.Replace(head, "\n", "\ndescription: "+desc+"\n", 1)
		} else {
			head = descriptionLine.ReplaceAllStringFunc(head, func(string) string { return "description: " + desc })
		}
	}
	for p, value := range q.Files {
		b, exists := t.data[p]
		if !exists || !editable(p, b) || strings.ContainsRune(value, 0) {
			return errors.New("only existing text files in this skill can be changed")
		}
		if p == "SKILL.md" {
			body = value
		} else {
			t.data[p] = []byte(value)
		}
	}
	text := head + body
	name, _, _, _, why := frontmatter(text)
	if why != "" {
		return errors.New(why)
	}
	if !ValidName(q.Name) || name != q.Name {
		return errors.New("frontmatter name must match the skill folder")
	}
	if owned && len(text) > ownedSkillBytes {
		return errors.New("agent skill exceeds 64 KiB")
	}
	t.data["SKILL.md"] = []byte(text)
	total := 0
	for _, b := range t.data {
		total += len(b)
		if len(b) > editBytes || total > 8*editBytes {
			return errors.New("file exceeds 1 MiB or skill exceeds 8 MiB")
		}
	}
	return nil
}

func (t skillTree) stage(root *os.Root, dir string) error {
	for _, p := range t.paths {
		dest := filepath.Join(dir, p)
		if t.modes[p].IsDir() {
			if err := root.Mkdir(dest, 0700); err != nil {
				return err
			}
			continue
		}
		if err := root.WriteFile(dest, t.data[p], t.modes[p].Perm()); err != nil {
			return err
		}
	}
	if _, why := captureKind(string(t.data["SKILL.md"]), filepath.Join(root.Name(), dir, "SKILL.md")); why != "" {
		return errors.New(why)
	}
	return nil
}

func history(root *os.Root, name string) ([]string, error) {
	var versions []string
	for _, p := range []string{".versions", filepath.Join(".versions", name)} {
		if err := realDir(root, p); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	dir, err := root.Open(filepath.Join(".versions", name))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(12)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) >= 12 {
		return nil, errors.New("unexpected files in skill history")
	}
	for _, e := range entries {
		if _, err := time.Parse(versionLayout, e.Name()); err == nil && e.IsDir() {
			versions = append(versions, e.Name())
		}
	}
	slices.Sort(versions)
	slices.Reverse(versions)
	return versions, nil
}

// Edit resolves only a catalog folder and server-listed version. Request file
// names are map keys and never become filesystem paths.
func Edit(base string, owned bool, q EditRequest) (Document, error) {
	var empty Document
	name := q.Name
	if strings.TrimRight(name, " .") != name || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\:") {
		return empty, errors.New("invalid skill folder name")
	}
	open := os.OpenRoot
	if owned {
		open = openOwnedDirectory
	}
	info, err := os.Lstat(base)
	if err != nil {
		return empty, err
	}
	if !info.IsDir() {
		return empty, errors.New("invalid skills root")
	}
	root, err := open(base)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	path := name
	bundled := filepath.Join(".included", name)
	hasBundle := !owned && realDir(root, ".included") == nil && realDir(root, bundled) == nil
	if err := realDir(root, name); errors.Is(err, os.ErrNotExist) && hasBundle {
		path = bundled
	} else if err != nil {
		return empty, err
	}
	versions, err := history(root, name)
	if err != nil {
		return empty, err
	}
	hist := filepath.Join(".versions", name)
	past := filepath.Join(hist, q.Version)
	if q.Action == "version" || q.Action == "restore" {
		if !slices.Contains(versions, q.Version) {
			return empty, errors.New("version no longer available")
		}
		if q.Action == "version" {
			path = past
		}
	}
	tree, err := readTree(root, path)
	if err != nil {
		return empty, err
	}
	doc := tree.document(filepath.Join(base, path), name, path == bundled, hasBundle && path == name)
	doc.Versions = versions
	if q.Action == "open" || q.Action == "folder" || q.Action == "version" {
		return doc, nil
	}
	if doc.Revision != q.Revision {
		return empty, errors.New("the skill changed on disk. Reopen it before saving")
	}
	if !ValidName(name) {
		return empty, errors.New("invalid skill name")
	}
	switch q.Action {
	case "reset":
		if !doc.Override {
			return empty, errors.New("no included copy to return to")
		}
		if _, err := readTree(root, bundled); err != nil {
			return empty, err
		}
	case "restore":
		old, err := readTree(root, past)
		if err != nil {
			return empty, err
		}
		for p, b := range old.data {
			if _, ok := tree.data[p]; ok && editable(p, b) {
				tree.data[p] = b
			}
		}
		q.Files = nil
		q.Description = nil
	case "save":
	default:
		return empty, errors.New("unknown skill editor action")
	}
	if q.Action != "reset" {
		if err := tree.change(q, owned); err != nil {
			return empty, err
		}
	}
	if err := root.MkdirAll(hist, 0700); err != nil {
		return empty, fmt.Errorf("cannot create skill history: %w", err)
	}
	dest := filepath.Join(hist, time.Now().UTC().Format(versionLayout))
	if doc.Included {
		original, err := readTree(root, path)
		if err != nil {
			return empty, err
		}
		if err = root.Mkdir(dest, 0700); err != nil {
			return empty, err
		}
		if err = original.stage(root, dest); err != nil {
			return empty, errors.Join(err, root.RemoveAll(dest))
		}
	}
	if err = tree.install(root, name, dest, doc.Included, q.Action == "reset"); err != nil {
		if doc.Included {
			err = errors.Join(err, root.RemoveAll(dest))
		}
		return empty, fmt.Errorf("cannot write skill: %w", err)
	}
	for i := 10; i <= len(versions); i++ {
		if err = root.RemoveAll(filepath.Join(hist, versions[i-1])); err != nil {
			return empty, fmt.Errorf("saved but could not trim history: %w", err)
		}
	}
	return Edit(base, owned, EditRequest{Action: "open", Name: name})
}

func (t skillTree) install(root *os.Root, name, dest string, included, reset bool) error {
	if reset {
		return root.Rename(name, dest)
	}
	stage := ".editing-" + rand.Text()
	if err := root.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	if err := t.stage(root, stage); err != nil {
		return err
	}
	if !included {
		if err := root.Rename(name, dest); err != nil {
			return err
		}
	}
	if err := root.Rename(stage, name); err != nil {
		if !included {
			return errors.Join(err, root.Rename(dest, name))
		}
		return err
	}
	return nil
}
