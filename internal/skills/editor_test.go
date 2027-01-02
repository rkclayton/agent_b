package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSkillDocumentIncluded784(t *testing.T) {
	root := t.TempDir()
	if err := EnsureIncluded(root); err != nil {
		t.Fatal(err)
	}
	list, _ := Scan(root, "", nil)
	if len(list) == 0 {
		t.Fatal("empty catalog")
	}
	for _, s := range list {
		doc, err := Edit(root, false, EditRequest{Action: "open", Name: s.Name})
		if err != nil {
			t.Fatal(s.Name, err)
		}
		body, err := os.ReadFile(s.Path)
		if err != nil {
			t.Fatal(err)
		}
		_, instructions := splitSkill(string(body))
		if doc.Description != s.Description || doc.Instructions != instructions || !doc.Included || instructions == "" {
			t.Fatal(s.Name)
		}
		t.Log(s.Name, len(instructions), len(doc.Files))
	}
	name := "price-watch"
	run := func(q EditRequest) Document {
		q.Name = name
		doc, err := Edit(root, false, q)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	d := run(EditRequest{Action: "open"})
	if len(d.Files) == 0 || !d.Files[0].Script {
		t.Fatal(d.Files)
	}
	original, _, _, err := Load(root, "", name)
	if err != nil {
		t.Fatal(err)
	}
	desc := "Compare changes"
	d = run(EditRequest{Action: "save", Revision: d.Revision, Description: &desc, Files: map[string]string{"SKILL.md": "Check prices.\r\n", "compare.ps1": "# first\r\n"}})
	one, path, _, err := Load(root, "", name)
	if err != nil || !strings.HasSuffix(one, "Check prices.\r\n") || !d.Override {
		t.Fatal(err)
	}
	_, index := Scan(root, "", nil)
	if !strings.Contains(index, desc) {
		t.Fatal("stale prompt")
	}
	d = run(EditRequest{Action: "save", Revision: d.Revision, Files: map[string]string{"SKILL.md": "second", "compare.ps1": "# second"}})
	if len(d.Versions) != 2 {
		t.Fatal(d.Versions)
	}
	if prev := run(EditRequest{Action: "version", Version: d.Versions[0]}); prev.Instructions != "Check prices.\r\n" {
		t.Fatal(prev)
	}
	d = run(EditRequest{Action: "restore", Revision: d.Revision, Version: d.Versions[0]})
	restored, err := os.ReadFile(path)
	if err != nil || string(restored) != one || *d.Files[0].Text != "# first\r\n" {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; i < 12; i++ {
		d = run(EditRequest{Action: "save", Revision: d.Revision, Files: map[string]string{"SKILL.md": strings.Repeat("x", 64000) + string(rune(65+i))}})
	}
	if len(d.Versions) != 10 {
		t.Fatal(d.Versions)
	}
	t.Log("12 x 64001 bytes, 10 retained", time.Since(start))
	d = run(EditRequest{Action: "reset", Revision: d.Revision})
	body, _, _, err := Load(root, "", name)
	if err != nil || body != original || !d.Included {
		t.Fatal(err)
	}
}
func TestSkillEditorRefusals784(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "demo")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "SKILL.md")
	original := "---\nname: demo\ndescription: Original\n---\nText"
	write := func(body string) {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	attempt := func(body, description, field, text, reason string) {
		t.Helper()
		write(body)
		d, err := Edit(root, false, EditRequest{Name: "demo", Action: "open"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = Edit(root, false, EditRequest{Name: "demo", Action: "save", Revision: d.Revision, Description: &description, Files: map[string]string{field: text}})
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("%s: %v", reason, err)
		}
		t.Log(reason, err)
		b, err := os.ReadFile(file)
		if err != nil || string(b) != body {
			t.Fatal("original changed")
		}
	}
	attempt(original, "", "SKILL.md", "draft", "description")
	attempt(original, strings.Repeat("a", 1025), "SKILL.md", "draft", "description")
	attempt(strings.Replace(original, "demo", "BAD", 1), "ok", "SKILL.md", "draft", "name")
	attempt("bad", "ok", "SKILL.md", "draft", "frontmatter")
	attempt(original, "ok", "SKILL.md", strings.Repeat("a", editBytes), "1 MiB")
	attempt(original, "ok", "../other", "draft", "existing text")
	attempt(original, "ok", "destination.json", "draft", "existing text")
	if _, err := Edit(root, false, EditRequest{Name: "..", Action: "open"}); err == nil {
		t.Fatal("traversal")
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(path, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := Edit(root, false, EditRequest{Name: "demo", Action: "open"}); err == nil {
		t.Fatal("hard link")
	}
	if err := os.Remove(filepath.Join(path, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(path, "link")); err == nil {
		if _, err := Edit(root, false, EditRequest{Name: "demo", Action: "open"}); err == nil {
			t.Fatal("symlink")
		}
		if err := os.Remove(filepath.Join(path, "link")); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Log(err)
	}
	d, err := Edit(root, false, EditRequest{Name: "demo", Action: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".versions"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Edit(root, false, EditRequest{Name: "demo", Action: "save", Revision: d.Revision}); err == nil {
		t.Fatal("disk refusal")
	} else {
		t.Log(err)
	}
}
