package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/updater"
)

func TestLinuxDesktopPackageAuthorization(t *testing.T) {
	for _, test := range []struct {
		cause         error
		class, remedy string
	}{
		{&os.PathError{Op: "fork/exec", Path: "/usr/bin/pkexec", Err: syscall.ENOENT}, "settings", "Install pkexec"},
		{os.ErrPermission, "access", "authorization"},
		{exec.Command("/bin/sh", "-c", "exit 126").Run(), "access", "authorization"},
		{exec.Command("/bin/sh", "-c", "exit 127").Run(), "access", "authorization"},
		{exec.Command("/bin/sh", "-c", "exit 2").Run(), "process_exit", "verified"},
		{exec.Command("/bin/sh", "-c", "exit 3").Run(), "process_exit", "install"},
	} {
		got, ok := linuxPackageResult(test.cause, false).(*updater.InstallFailure)
		if !ok || got.Class != test.class || !strings.Contains(got.Message, test.remedy) {
			t.Fatalf("%v: %+v", test.cause, got)
		}
	}
}

func TestLinuxRestartReceipt(t *testing.T) {
	exited := exec.Command("/bin/true")
	if err := exited.Run(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		child *exec.Cmd
		err   error
		class string
	}{
		{nil, os.ErrPermission, "access"},
		{nil, os.ErrNotExist, "settings"},
		{nil, nil, "timeout"},
		{exited, nil, "process_exit"},
	} {
		u := linuxUpdate{Data: t.TempDir(), From: "v1.96.3", Version: "v1.101.0", Started: time.Now()}
		u.failure("restarting", linuxRestartClass(test.child, test.err), "local recovery detail")
		m := updater.New(updater.Options{DataRoot: u.Data, CurrentVersion: u.From})
		outcome := m.InstallOutcome()
		m.Close()
		if outcome == nil || outcome.OK || outcome.Phase != "restarting" || outcome.Error != "local recovery detail" {
			t.Fatal(outcome)
		}
		if !updater.ReplayAttempts(u.Data, func(kind, at string, data map[string]any, ack func()) bool {
			if kind != "install.result" || data["failure_class"] != test.class || data["stage"] != "start" || data["from"] != u.From || data["to"] != u.Version || len(data) != 7 {
				t.Fatal(kind, data)
			}
			ack()
			return true
		}) {
			t.Fatal("no restart receipt")
		}
	}
}

func TestLinuxHeadlessSignedUpdateJourney(t *testing.T) {
	if os.Getenv("AGENTB_TEST_LINUX_UPDATE") != "1" {
		t.Skip("builds and runs two disposable Linux candidates")
	}
	testLinuxSignedUpdateJourney(t, false, false)
}

func TestLinuxDesktopSignedUpdateJourney(t *testing.T) {
	if os.Getenv("AGENTB_TEST_LINUX_DESKTOP_UPDATE") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("requires a disposable hosted Linux runner with a virtual display")
	}
	if _, err := os.Lstat(linuxDesktopExecutable); !os.IsNotExist(err) {
		t.Fatal("the hosted runner must start without a desktop package")
	}
	testLinuxSignedUpdateJourney(t, true, false)
}

func TestLinuxServiceSignedUpdateJourney(t *testing.T) {
	if os.Getenv("AGENTB_TEST_LINUX_SERVICE_UPDATE") != "1" {
		t.Skip("requires a disposable systemd user manager")
	}
	testLinuxSignedUpdateJourney(t, false, true)
}

func testLinuxSignedUpdateJourney(t *testing.T, desktop, service bool) {
	t.Helper()
	staged := t.TempDir()
	dir := filepath.Join(staged, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	old, next := filepath.Join(staged, "agentb"), filepath.Join(staged, "candidate")
	const from, to = "v1.91.1", "v1.91.2"
	commit := strings.Repeat("a", 40)
	build := func(path, tag string) {
		t.Helper()
		flags := "-X harness/internal/buildinfo.Tag=" + tag + " -X harness/internal/buildinfo.Commit=" + commit +
			" -X harness/internal/buildinfo.PortableReleaseKey=" + hex.EncodeToString(key)
		args := []string{"build"}
		if desktop {
			args = append(args, "-tags=linuxdesktop")
			flags += " -X harness/internal/buildinfo.PortableUpdateFixture=true"
		}
		command := exec.Command("go", append(args, "-ldflags="+flags, "-o", path, ".")...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("build fixture: %v\n%s", err, output)
		}
	}
	build(old, from)
	build(next, to)
	var archive []byte
	kind := "headless"
	executable := old
	if desktop {
		kind = "desktop"
		previousPackage := linuxTestPackage(t, old, from)
		pkg := filepath.Join(staged, "previous.deb")
		if err := os.WriteFile(pkg, previousPackage, 0o600); err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command("sudo", "-n", "/usr/bin/dpkg", "--install", pkg).CombinedOutput(); err != nil {
			t.Fatalf("install older desktop fixture: %v\n%s", err, output)
		}
		t.Cleanup(func() { _ = exec.Command("sudo", "-n", "/usr/bin/dpkg", "--remove", "agentb-desktop").Run() })
		executable = linuxDesktopExecutable
		archive = linuxTestPackage(t, next, to)
	} else {
		archive = linuxTestArchive(t, next)
	}
	sum := sha256.Sum256(archive)
	asset := "agentb-linux-" + runtime.GOARCH + ".tar.gz"
	if desktop {
		asset = "agentb-desktop-" + runtime.GOARCH + ".deb"
	}
	manifestName := "release-linux-" + runtime.GOARCH + "-" + kind + ".json"
	manifest, err := json.Marshal(map[string]any{
		"version": to, "commit": commit, "platform": "linux", "arch": runtime.GOARCH, "kind": kind, "file": asset,
		"bytes": len(archive), "sha256": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(signer, manifest)
	var tampered atomic.Bool
	tampered.Store(true)
	var feed *httptest.Server
	feed = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			assets := []map[string]string{}
			for _, name := range []string{manifestName, manifestName + ".sig", asset} {
				assets = append(assets, map[string]string{"name": name, "browser_download_url": feed.URL + "/" + name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": to, "assets": assets})
		case "/releases":
			_, _ = io.WriteString(w, "[]")
		case "/" + manifestName:
			_, _ = w.Write(manifest)
		case "/" + manifestName + ".sig":
			_, _ = w.Write(signature)
		case "/" + asset:
			content := archive
			if tampered.Load() {
				content = bytes.Clone(archive)
				content[len(content)-1] ^= 1
			}
			_, _ = w.Write(content)
		default:
			http.NotFound(w, r)
		}
	}))
	defer feed.Close()
	var replies atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		replies.Add(1)
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Error(err)
			return
		}
		reply := 1
		if bytes.Contains(body, []byte("fixture message 2")) {
			reply = 2
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fixture answer %d\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply)
	}))
	defer model.Close()
	cfg := config.Defaults(filepath.Join(staged, "work"))
	cfg.Listen, cfg.Updates.AutoCheck, cfg.Telemetry.Enabled = "127.0.0.1:0", false, false
	cfg.Broker.URL = "ws://127.0.0.1:1/v1/connect"
	cfg.Connections[0].BaseURL, cfg.Connections[0].Model = model.URL, "update-fixture"
	cfg.Connections[0].ProbeMode = "off"
	cfg.Connections[0].Context.NCtx = 32768
	cfg.Connections[0].Capabilities.Streaming = true
	cfg.Context.Accounting = "estimated"
	cfg.Agents[0].ModelAssignment = &config.AgentModelAssignment{ConnectionID: "local"}
	if err := cfg.Save(filepath.Join(dir, "harness.json")); err != nil {
		t.Fatal(err)
	}
	pairingStore, err := credential.NewPairingStore(dir, "broker-pairing")
	if err != nil {
		t.Fatal(err)
	}
	phone := broker.Identity{SigningSeed: bytes.Repeat([]byte{7}, 32), Agreement: bytes.Repeat([]byte{8}, 32)}
	pairing, err := json.Marshal(map[string]any{"version": 1, "pairing_id": bytes.Repeat([]byte{9}, 16),
		"device_key_id": phone.KeyID(), "device_signing": phone.SigningPublic(), "device_agreement": phone.AgreementPublic()})
	if err != nil || pairingStore.Write(pairing) != nil {
		t.Fatal("could not store the disposable pairing")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	args := []string{"--data-root", dir}
	if desktop {
		args = append(args, "--window")
	}
	log, err := os.Create(filepath.Join(staged, "fixture.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	var read *os.File
	var unit string
	fixtureEnv := []string{"AGENTB_CONFIG=", "AGENTB_UPDATE_SOURCE_URL=", "AGENTB_UPDATE_FIXTURE_URL=" + feed.URL + "/releases/latest", "AGENTB_FIXTURE_TELEMETRY=1"}
	if service {
		unit = fmt.Sprintf("agentb-update-fixture-%d.service", time.Now().UnixNano())
		read, err = os.Create(filepath.Join(staged, "listener.log"))
		if err != nil {
			t.Fatal(err)
		}
		serviceArgs := []string{"--user", "--quiet", "--unit=" + unit, "--property=Restart=always", "--property=RestartSec=1",
			"--property=WorkingDirectory=" + staged, "--property=StandardOutput=append:" + read.Name(), "--property=StandardError=append:" + log.Name()}
		for _, env := range fixtureEnv {
			serviceArgs = append(serviceArgs, "--setenv="+env)
		}
		serviceArgs = append(serviceArgs, executable)
		if output, err := exec.CommandContext(ctx, "/usr/bin/systemd-run", append(serviceArgs, args...)...).CombinedOutput(); err != nil {
			_ = read.Close()
			t.Fatalf("start the fixture user service: %v\n%s", err, output)
		}
		defer func() {
			if err := exec.Command("/usr/bin/systemctl", "--user", "stop", unit).Run(); err != nil {
				t.Errorf("stop the fixture user service: %v", err)
			}
		}()
	} else {
		command := exec.CommandContext(ctx, executable, args...)
		command.Dir = staged
		command.Env = append(append(os.Environ(), fixtureEnv...), "INVOCATION_ID=")
		if !desktop {
			command.Env = append(command.Env, "DISPLAY=", "WAYLAND_DISPLAY=")
		}
		var write *os.File
		read, write, err = os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		command.Stdout, command.Stderr = write, log
		if err := command.Start(); err != nil {
			_ = write.Close()
			_ = read.Close()
			t.Fatal(err)
		}
		_ = write.Close()
		defer linuxStopUpdateFixture(t, executable, dir)
		go func() { _ = command.Wait() }()
	}
	defer read.Close()

	type browser struct{ base, token string }
	boot := make(chan browser, 2)
	go func() {
		defer close(boot)
		reader := bufio.NewReader(read)
		var partial string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				if !service || err != io.EOF {
					return
				}
				partial += line
				select {
				case <-ctx.Done():
					return
				case <-time.After(25 * time.Millisecond):
				}
				continue
			}
			line, partial = strings.TrimSpace(partial+line), ""
			base, _, _ := strings.Cut(strings.TrimPrefix(line, "agent_b listening on "), ". Forward")
			_, token, ok := strings.Cut(line, "#agentb-bootstrap=")
			if strings.HasPrefix(line, "agent_b listening on ") && ok {
				select {
				case boot <- browser{base, token}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	waitBrowser := func() browser {
		t.Helper()
		select {
		case opened := <-boot:
			if opened.token != "" {
				return opened
			}
		case <-ctx.Done():
		}
		t.Fatal("the Linux fixture did not offer a browser session")
		return browser{}
	}
	jar, _ := cookiejar.New(nil)
	httpClient := &http.Client{Jar: jar, Timeout: 35 * time.Second}
	app := waitBrowser()
	servicePID := func() string {
		t.Helper()
		raw, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "--user", "show", "--property=MainPID", "--value", unit).Output()
		if err != nil || len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "0" {
			t.Fatalf("the fixture service has no main process: %v", err)
		}
		return strings.TrimSpace(string(raw))
	}
	var beforePID string
	if service {
		beforePID = servicePID()
	}
	call := func(method, route string, body any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequestWithContext(ctx, method, app.base+route, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Origin", app.base)
			request.Header.Set("X-AgentB-Mutation-Token", app.token)
		}
		response, err := httpClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s %s: status %d, expected %d: %s", method, route, response.StatusCode, status, data)
		}
		return data
	}
	call("POST", "/api/browser-session", nil, http.StatusNoContent)
	identityStore, err := credential.NewPairingStore(dir, "broker-identity")
	if err != nil {
		t.Fatal(err)
	}
	identity, err := identityStore.Read()
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Session struct{ ID string } `json:"session"`
	}
	if err := json.Unmarshal(call("POST", "/api/sessions", map[string]string{"agent_id": cfg.DefaultAgentID()}, http.StatusCreated), &created); err != nil || created.Session.ID == "" {
		t.Fatal("could not start the stand-in chat")
	}
	chat := func(number int) {
		t.Helper()
		call("POST", "/api/message", map[string]string{"session_id": created.Session.ID, "text": fmt.Sprintf("fixture message %d", number)}, http.StatusAccepted)
		for {
			state := call("GET", "/api/state?session="+created.Session.ID, nil, http.StatusOK)
			if bytes.Contains(state, []byte(fmt.Sprintf("fixture answer %d", number))) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("stand-in chat %d did not answer after %d model calls", number, replies.Load())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	chat(1)
	if state := call("POST", "/api/update", map[string]string{"action": "check"}, http.StatusOK); !bytes.Contains(state, []byte(`"available":true`)) {
		t.Fatalf("signed update was not offered: %s", state)
	}
	if result := call("POST", "/api/update", map[string]string{"action": "install"}, http.StatusBadGateway); !bytes.Contains(result, []byte("SHA-256 mismatch")) {
		t.Fatalf("tampered asset was not refused: %s", result)
	}
	if state := call("GET", "/api/state", nil, http.StatusOK); !bytes.Contains(state, []byte(from)) {
		t.Fatal("tampered download replaced the previous version")
	}
	tampered.Store(false)
	call("POST", "/api/update", map[string]string{"action": "install"}, http.StatusAccepted)
	app = waitBrowser()
	call("POST", "/api/browser-session", nil, http.StatusNoContent)
	if state := call("GET", "/api/state", nil, http.StatusOK); !bytes.Contains(state, []byte(to)) {
		t.Fatal("the restarted fixture did not run the signed version")
	}
	if stored, err := identityStore.Read(); err != nil || !bytes.Equal(identity, stored) {
		t.Fatal("the broker identity changed during update")
	}
	if stored, err := pairingStore.Read(); err != nil || !bytes.Equal(pairing, stored) {
		t.Fatal("the pairing changed during update")
	}
	chat(2)
	if service {
		if servicePID() == beforePID {
			t.Fatal("systemd did not replace the main process in the same unit")
		}
	} else {
		call("POST", "/api/app-close", map[string]string{"action": "request"}, http.StatusAccepted)
	}
	t.Logf("signed %s update restarted the same install, retained the pairing and chat, and rejected a tampered download", kind)
}

func linuxTestArchive(t *testing.T, executable string) []byte {
	t.Helper()
	raw, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	compressed := gzip.NewWriter(&data)
	archive := tar.NewWriter(compressed)
	if err := archive.WriteHeader(&tar.Header{Name: "agentb", Mode: 0o755, Size: int64(len(raw))}); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func linuxTestPackage(t *testing.T, executable, version string) []byte {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "DEBIAN"), 0o755); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "usr", "bin", "agentb-desktop"), binary, 0o755); err != nil {
		t.Fatal(err)
	}
	control := fmt.Sprintf("Package: agentb-desktop\nVersion: %s\nArchitecture: %s\nMaintainer: Agent_b\nDescription: Disposable update fixture\n", strings.TrimPrefix(version, "v"), runtime.GOARCH)
	if err := os.WriteFile(filepath.Join(root, "DEBIAN", "control"), []byte(control), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "fixture.deb")
	if output, err := exec.Command("dpkg-deb", "--root-owner-group", "--build", root, archive).CombinedOutput(); err != nil {
		t.Fatalf("build desktop fixture package: %v\n%s", err, output)
	}
	contents, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	return contents
}

func linuxStopUpdateFixture(t *testing.T, executable, root string) {
	t.Helper()
	fixturePIDs := func() []int {
		var pids []int
		processes, _ := os.ReadDir("/proc")
		for _, process := range processes {
			if name, err := os.Readlink(filepath.Join("/proc", process.Name(), "exe")); err != nil || strings.TrimSuffix(name, " (deleted)") != executable {
				continue
			}
			args, err := os.ReadFile(filepath.Join("/proc", process.Name(), "cmdline"))
			if err != nil || !bytes.Contains(args, []byte("\x00--data-root\x00"+root+"\x00")) {
				continue
			}
			var pid int
			if _, err := fmt.Sscanf(process.Name(), "%d", &pid); err == nil && pid > 1 {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	for _, pid := range fixturePIDs() {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(fixturePIDs()) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, pid := range fixturePIDs() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	t.Error("the isolated update fixture did not close gracefully")
}
