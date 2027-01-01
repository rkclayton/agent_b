package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinuxKeptBrowserInstalledOrNamesMissingBrowser(t *testing.T) {
	b := &keptBrowser{root: t.TempDir()}
	defer b.Close()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<body>initial<script>document.body.innerText='linux rendered fixture'</script></body>`)
	}))
	defer fixture.Close()
	_, lookupErr := findEdge()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	text, err := b.Fetch(ctx, fixture.URL)
	if lookupErr != nil {
		if err == nil || !strings.Contains(err.Error(), "Install a Chromium-family browser") {
			t.Fatalf("missing-browser answer: %v", err)
		}
		t.Log("No installed Chromium-family browser; verified the actionable failure.")
		return
	}
	if err != nil || !strings.Contains(text, "linux rendered fixture") {
		t.Fatalf("browser render failed: %v", err)
	}
	if b.state.Port != 0 || b.state.Created == 0 || !processRunning(b.state.PID, b.state.Created) {
		t.Fatal("missing private live browser pipe")
	}
}

// The restart-once fix must not paper over a really broken browser: one that starts, stays
// alive and never answers its pipe still fails after the one restart, and says so.
func TestLinuxKeptBrowserNeverAnsweringStillFails(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "silent-browser")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realFindEdge, realTimeout := findEdge, keptBrowserHandshakeTimeout
	findEdge = func() (string, error) { return script, nil }
	keptBrowserHandshakeTimeout = 2 * time.Second
	t.Cleanup(func() { findEdge, keptBrowserHandshakeTimeout = realFindEdge, realTimeout })

	statePath := filepath.Join(dir, "state.json")
	started := time.Now()
	_, pipe, err := startKeptBrowser(statePath, filepath.Join(dir, "profile"), dir)
	if pipe != nil {
		pipe.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), "one restart") {
		t.Fatalf("a never-answering browser must still fail after one restart and say so: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Fatalf("the never-answers path took %s; it must fail after one restart, not hang", elapsed)
	}
	if _, statErr := os.Stat(statePath); !os.IsNotExist(statErr) {
		t.Fatal("the failed start left its state behind")
	}
}
