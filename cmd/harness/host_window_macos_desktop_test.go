//go:build darwin && cgo && macdesktop

package main

import (
	"bufio"
	"bytes"
	"context"
	"harness/internal/config"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMacDesktopPackagedApp(t *testing.T) {
	binary := os.Getenv("AGENTB_MAC_DESKTOP_TEST_BIN")
	if binary == "" {
		t.Skip("requires the desktop package on an isolated Mac")
	}
	dir := t.TempDir()
	cfg := config.Defaults(filepath.Join(dir, "work"))
	cfg.Listen = "127.0.0.1:0"
	cfg.Connections[0].Model = "fixture-model"
	cfg.Connections[0].ProbeMode = "off"
	cfg.Telemetry.Enabled = false
	if err := cfg.Save(filepath.Join(dir, "harness.json")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--data-root", dir, "--window")
	cmd.Env = append(os.Environ(), "AGENTB_CONFIG=", "AGENTB_FIXTURE_TELEMETRY=1")
	cmd.Dir = dir
	stderr, err := os.Create(filepath.Join(dir, "desktop-stderr.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "agent_b listening on ") {
		t.Fatal("desktop server did not listen", err)
	}
	base, _, _ := strings.Cut(strings.TrimPrefix(line, "agent_b listening on "), ". Forward")
	_, token, _ := strings.Cut(strings.TrimSpace(line), "#agentb-bootstrap=")
	if token == "" {
		t.Fatal("missing secure bootstrap")
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	bootstrap, err := http.NewRequestWithContext(ctx, "POST", base+"/api/browser-session", strings.NewReader("null"))
	if err != nil {
		t.Fatal(err)
	}
	bootstrap.Header.Set("Origin", base)
	bootstrap.Header.Set("Content-Type", "application/json")
	bootstrap.Header.Set("X-AgentB-Mutation-Token", token)
	response, err := client.Do(bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 204 {
		t.Fatalf("bootstrap status %d", response.StatusCode)
	}
	response, err = client.Get(base + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	state, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !bytes.Contains(state, []byte(`"native_desktop":true`)) {
		t.Fatal("desktop capability missing", err)
	}
	response, err = client.Get(base + "/api/sign-in-start")
	if err != nil {
		t.Fatal(err)
	}
	signIn, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !bytes.Contains(signIn, []byte(`"supported":true`)) {
		t.Fatalf("login item status unavailable: HTTP %d, %s, %v", response.StatusCode, signIn, err)
	}
	response, err = client.Get(base + "/chat?setup=skip")
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !bytes.Contains(page, []byte(`id="settings-page"`)) {
		t.Fatal("shared app page missing", err)
	}
	for ctx.Err() == nil {
		tree, _ := os.ReadFile(stderr.Name())
		if bytes.Contains(tree, []byte("WKWebView window visible")) && bytes.Contains(tree, []byte("WKWebView shared app page loaded")) {
			if capture := os.Getenv("AGENTB_MAC_DESKTOP_CAPTURE"); capture != "" {
				if err := exec.CommandContext(ctx, "screencapture", "-x", capture).Run(); err != nil {
					t.Logf("native capture unavailable: %v", err)
				}
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("native package did not open its own window")
}
