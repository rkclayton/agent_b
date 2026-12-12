package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
)

func BenchmarkProjectGuidanceAtReadLimit(b *testing.B) {
	root := b.TempDir()
	cfg := config.Defaults(root)
	cfg.Memory.Dir = filepath.Join(root, "memory")
	manager := New(root, func() config.Config { return cfg }, nil)
	file := manager.folderFile(root, "")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		b.Fatal(err)
	}
	row := "- another project tool documented here\n"
	within := "- Use fixture-tool for this project\n"
	notes := strings.Repeat(row, (projectHintReadLimit-len(within))/len(row)) + within
	notes += strings.Repeat(" ", projectHintReadLimit-len(notes)) + "\n- fixture-tool outside the read limit\n"
	if err := os.WriteFile(file, []byte(notes), 0o600); err != nil {
		b.Fatal(err)
	}
	valid := func(Prerequisite) bool { return false }
	if text, _ := manager.ProjectGuidance(root, "fixture-tool", valid); !strings.HasSuffix(text, "for this project") {
		b.Fatalf("bound used the wrong note: %q", text)
	}
	b.ReportAllocs()
	b.SetBytes(projectHintReadLimit)
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		manager.ProjectGuidance(root, "fixture-tool", valid)
	}
}
