package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"harness/internal/config"
	"harness/internal/session"
	"harness/internal/skills"
)

func makeZip(path string, files map[string]string) {
	file, _ := os.Create(path)
	writer := zip.NewWriter(file)
	for name, body := range files {
		entry, _ := writer.Create(name)
		_, _ = entry.Write([]byte(body))
	}
	_ = writer.Close()
	_ = file.Close()
	if files["huge.txt"] == "1GB" {
		data, _ := os.ReadFile(path)
		at := bytes.LastIndex(data, []byte("PK\x01\x02"))
		binary.LittleEndian.PutUint32(data[at+24:], 1<<30)
		_ = os.WriteFile(path, data, 0o600)
	}
}
func TestReadZipSafetyHintsAndSkillImport(t *testing.T) {
	requireWindowsPathFixture(t)
	require := func(ok bool, format string, args ...any) {
		if !ok {
			t.Fatalf(format, args...)
		}
	}
	root := t.TempDir()
	archive := filepath.Join(root, "report-kit.zip")
	skill := "---\nname: report-kit\ndescription: Builds invented fixture reports.\n---\nProcedure.\n"
	makeZip(archive, map[string]string{"report-kit/SKILL.md": skill, "report-kit/scripts/build.ps1": "'fixture'", "report-kit/README.md": "fixture", "report-kit/openapi.json": "{}"})
	preview, previewBody, previewFiles, previewErr := skills.InspectSource(archive, config.Defaults(root).Tools.Attachments.MaxBytes)
	require(previewErr == nil && preview.Name == "report-kit" && preview.Valid && previewBody == skill && len(previewFiles) == 4, "preview=%+v files=%v err=%v", preview, previewFiles, previewErr)
	read := NewReadFile(config.Defaults(root).Tools.ReadFile)
	chat := &session.Session{Workspace: root, LastSeen: map[string]time.Time{}}
	listing, err := read.Call(context.Background(), chat, map[string]any{"path": archive})
	listingLines := strings.Split(listing, "\n")
	require(err == nil && strings.Count(strings.Join(listingLines[:len(listingLines)-1], "\n"), "report-kit/") == 4, "listing=%q err=%v", listing, err)
	body, err := read.Call(context.Background(), chat, map[string]any{"path": archive + "/report-kit/SKILL.md"})
	require(err == nil && strings.Contains(body, "Builds invented fixture reports"), "body=%q err=%v", body, err)
	makeZip(filepath.Join(root, "evil.zip"), map[string]string{"../../evil.txt": "no", "/absolute.txt": "no"})
	listing, err = read.Call(context.Background(), chat, map[string]any{"path": filepath.Join(root, "evil.zip")})
	require(err == nil && strings.Count(listing, "refused") == 2, "unsafe=%q err=%v", listing, err)
	makeZip(filepath.Join(root, "bomb.zip"), map[string]string{"huge.txt": "1GB"})
	files := map[string]string{}
	for i := 0; i < 10000; i++ {
		files[fmt.Sprintf("f/%05d", i)] = ""
	}
	makeZip(filepath.Join(root, "many.zip"), files)
	for _, refused := range []string{filepath.Join(root, "bomb.zip"), filepath.Join(root, "many.zip")} {
		_, err = read.Call(context.Background(), chat, map[string]any{"path": refused})
		require(err != nil && !strings.Contains(err.Error(), "\n"), "refusal=%v", err)
	}
	decision := outsideCommandDecision(`Get-Content "`+filepath.Join(root, "report-kit", "SKILL.md")+`"`, &session.Session{Workspace: t.TempDir()}, nil)
	require(strings.Contains(decision.card, archive+string(filepath.Separator)+"report-kit"), "hint=%q", decision.card)
	setting, err := skills.Import(filepath.Join(root, "skills"), archive, config.Defaults(root).Tools.Attachments.MaxBytes)
	require(err == nil && !setting.Enabled, "import=%+v err=%v", setting, err)
	data, err := os.ReadFile(filepath.Join(root, "skills", "report-kit", "SKILL.md"))
	require(err == nil && string(data) == skill, "imported=%q err=%v", data, err)
}

func TestZIPListingMemberPathRoundTrips35g(t *testing.T) {
	root := t.TempDir()
	file, err := os.Create(filepath.Join(root, "report kit.zip"))
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	for _, name := range []string{"notes/", "notes/section one.txt", "notes/second.txt"} {
		member, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := member.Write([]byte("Read this member: " + name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	read := NewReadFile(config.Defaults(root).Tools.ReadFile)
	chat := testSession(root, "a", "A")
	listing, err := read.Call(context.Background(), chat, map[string]any{"path": "report kit.zip"})
	if err != nil {
		t.Fatal(err)
	}
	memberPath := listing[strings.LastIndex(listing, "\n")+1:]
	if memberPath != "report kit.zip/notes/section one.txt" {
		t.Fatalf("unexpected member path %q in %q", memberPath, listing)
	}
	body, err := read.Call(context.Background(), chat, map[string]any{"path": memberPath})
	if err != nil || !strings.Contains(body, "Read this member: notes/section one.txt") {
		t.Fatalf("member read returned %q, %v", body, err)
	}
}
