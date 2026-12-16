package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"harness/internal/modelinstall"
)

func TestKokoroPackPublishesOnlyVerifiedFiles(t *testing.T) {
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	f, err := z.Create(kokoroRuntime + "/LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("fixture license")); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	model := []byte("fixture weights")
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runtime.zip":
			_, _ = w.Write(archive.Bytes())
		case "/model":
			_, _ = w.Write(model)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()
	assets := []modelinstall.Artifact{
		{Name: "runtime.zip", URL: origin.URL + "/runtime.zip", Bytes: int64(archive.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))},
		{Name: "model", URL: origin.URL + "/model", Bytes: int64(len(model)), SHA256: kokoroAssets[1].SHA256},
	}
	parent := t.TempDir()
	target := filepath.Join(parent, "pack")
	var received int64
	progress := func(n int64) { received += n }
	if failure := installKokoro(t.Context(), target, origin.Client(), assets, progress); failure != "Download failed for model (hash mismatch)." {
		t.Fatalf("invalid pack: %q", failure)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("failed download left files: %v, %v", entries, err)
	}
	assets[1].SHA256 = fmt.Sprintf("%x", sha256.Sum256(model))
	received = 0
	if failure := installKokoro(t.Context(), target, origin.Client(), assets, progress); failure != "" {
		t.Fatal(failure)
	}
	if received != assets[0].Bytes+assets[1].Bytes || kokoroSize(target) != int64(len(model)+len("fixture license")+2) {
		t.Fatalf("downloaded %d, installed %d", received, kokoroSize(target))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if failure := installKokoro(ctx, filepath.Join(parent, "cancelled"), origin.Client(), assets, progress); failure == "" {
		t.Fatal("cancelled download reported success")
	}
}
