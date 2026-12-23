package modelinstall

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxRuntimeArchiveRetryAndLinks(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "runtime.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	w := tar.NewWriter(gz)
	for _, h := range []*tar.Header{
		{Name: "bin/llama-server", Typeflag: tar.TypeReg, Mode: 0755, Size: 3},
		{Name: "bin/libllama.so", Typeflag: tar.TypeSymlink, Linkname: "llama-server"},
	} {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := w.Write([]byte("run")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		files, err := extractRuntime(archive, root, 100)
		if err != nil || len(files) != 2 {
			t.Fatalf("extract: %v, %v", files, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "llama-server"), []byte("bad"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := extractRuntime(archive, root, 100); err == nil {
		t.Fatal("altered existing runtime accepted")
	}
}
