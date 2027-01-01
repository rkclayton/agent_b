package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/config"
	"harness/internal/phoneaccess"
	"harness/internal/quietproc"
	"harness/internal/testdrive"
)

type phoneAccessFixture struct {
	t      *testing.T
	server *Server
	clock  time.Time
	serial int
	stream *phoneStreamState
}

func newPhoneAccessFixture(t *testing.T) *phoneAccessFixture {
	// The fixture's temporary data is independent of the Windows operator directories.
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("APPDATA", "")
	s := dispatchServer(t)
	s.cfg.Connections[1].Credential = "fixture-remote"
	s.operatorState.request = func(*http.Request) error { return nil }
	s.phone.Access.SetPeer("fixture-phone")
	f := &phoneAccessFixture{t: t, server: s, clock: time.Now(), stream: newPhoneStreamState()}
	s.phone.Access.Now = func() time.Time { return f.clock }
	return f
}

func (f *phoneAccessFixture) request(route string, body any, status int) map[string]any {
	f.t.Helper()
	f.serial++
	return f.requestID(fmt.Sprint(f.serial), route, body, status)
}

func (f *phoneAccessFixture) requestID(id, route string, body any, status int) map[string]any {
	f.t.Helper()
	encoded, _ := json.Marshal(body)
	unit, _ := json.Marshal(appRequestUnit{V: 1, Kind: "request", ID: id, Route: route, Body: encoded})
	var response appResponseUnit
	if err := json.Unmarshal(f.server.dispatchAppMessage("fixture-phone", unit, f.stream), &response); err != nil || response.Status != status {
		f.t.Fatalf("%s status %d; want %d (%s)", route, response.Status, status, response.Body)
	}
	var value map[string]any
	if err := json.Unmarshal(response.Body, &value); err != nil {
		f.t.Fatal(err)
	}
	return value
}

func (f *phoneAccessFixture) local(body map[string]any, want int) map[string]any {
	f.t.Helper()
	encoded, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/phone-access", bytes.NewReader(encoded))
	r.Header.Set("X-AgentB-Mutation-Token", f.server.mutationToken)
	r.AddCookie(&http.Cookie{Name: browserSessionCookie, Value: f.server.browserSession})
	w := httptest.NewRecorder()
	f.server.Handler().ServeHTTP(w, r)
	if w.Code != want {
		f.t.Fatalf("PC scope status %d; want %d (%s)", w.Code, want, w.Body)
	}
	var value map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		f.t.Fatal(err)
	}
	return value
}

func (f *phoneAccessFixture) folder(path string) string {
	f.t.Helper()
	f.request("chat.folder.add", map[string]string{"path": path}, 200)
	f.t.Cleanup(func() { f.server.phone.Access.SetPeer("") })
	for _, value := range f.request("phone.access", map[string]any{}, 200)["folders"].([]any) {
		row := value.(map[string]any)
		if row["label"] == filepath.Base(path) && row["writable"] == true {
			return row["id"].(string)
		}
	}
	f.t.Fatal("missing workspace heading")
	return ""
}

func TestPairedDriveAndSettings(t *testing.T) {
	root := t.TempDir()
	drive := testdrive.Subst(t, root)
	f := newPhoneAccessFixture(t)
	defer f.server.phone.Access.SetPeer("")
	if err := os.WriteFile(filepath.Join(root, "original.txt"), []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	catalog := f.request("phone.access", map[string]any{}, 200)
	var id string
	home := false
	for _, v := range catalog["folders"].([]any) {
		row := v.(map[string]any)
		if row["label"] == "Home" {
			home = true
		}
		if row["label"] == drive && row["writable"] == true {
			id = row["id"].(string)
		}
	}
	if !home || id == "" {
		t.Fatal("missing home or drive")
	}
	listed := f.request("phone.folder.list", map[string]any{"folder": id}, 200)
	if len(listed["entries"].([]any)) != 1 {
		t.Fatal("drive listing")
	}
	data := f.request("phone.file.pull", map[string]any{"folder": id, "path": "original.txt"}, 200)
	if data["content"] != "ZGVtbw" {
		t.Fatal("drive data")
	}
	f.clock = f.clock.Add(48 * time.Hour)
	f.request("phone.file.send", map[string]any{"folder": id, "name": "written.txt", "content": data["content"], "bytes": 4}, 200)
	if b, err := os.ReadFile(filepath.Join(root, "written.txt")); err != nil || string(b) != "demo" {
		t.Fatal("drive write", err)
	}
	f.request("phone.setting.set", map[string]any{"setting": "chat.text_size", "value": 17}, 200)
	if px, _ := config.ChatTextPixels(f.server.ConfigSnapshot().Chat.TextSize); px != 17 {
		t.Fatal("setting")
	}
	missing := f.request("phone.file.pull", map[string]any{"folder": id, "path": "absent.txt"}, 403)
	if message, _ := missing["message"].(string); message == "" || strings.Contains(message, "absent.txt") {
		t.Fatal("missing OS reason or leaked path")
	}
}

func TestPhoneSettingsAfterPairing(t *testing.T) {
	f := newPhoneAccessFixture(t)
	setting := map[string]any{"setting": "chat.text_size", "value": 16}
	fields := f.request("phone.access", map[string]any{}, 200)["settings"].([]any)
	if len(fields) != 4 {
		t.Fatalf("setting count %d", len(fields))
	}
	for _, field := range fields {
		if field.(map[string]any)["writable"] != true {
			t.Fatal("setting not writable")
		}
	}
	if got := f.request("phone.access", map[string]any{"unlocked": true}, 400); got["error"] != "phone_access_required" {
		t.Fatal("client-supplied authority was accepted")
	}
	f.request("phone.setting.set", setting, 200)
	invalid := f.request("phone.setting.set", map[string]any{"setting": "chat.text_size", "value": 33}, 400)
	if text, _ := invalid["error"].(string); !strings.Contains(text, "chat.text_size") {
		t.Fatalf("PC validation did not supply its error: %v", invalid)
	}
	f.request("phone.setting.set", map[string]any{"setting": "background_color", "value": "black"}, 200)
	f.request("phone.setting.set", map[string]any{"setting": "updates.auto_check", "value": false}, 200)
	current := f.server.ConfigSnapshot()
	if size, _ := config.ChatTextPixels(current.Chat.TextSize); size != 16 || current.BackgroundColor != "black" || current.Updates.AutoCheck {
		t.Fatalf("PC save did not apply offered fields: %v %q %v", current.Chat.TextSize, current.BackgroundColor, current.Updates.AutoCheck)
	}
	if current.Connections[1].APIKey != "PLANTED-SECRET" || current.Connections[1].Credential != "fixture-remote" {
		t.Fatal("a scoped setting change altered the connection's credential")
	}
	f.server.mu.Lock()
	f.server.cfg.Connections[1].Credential = ""
	f.server.mu.Unlock()
	if got := f.request("phone.setting.set", setting, 409); got["error"] != "the PC could not save this setting" {
		t.Fatalf("a scoped save exposed another field's error: %v", got)
	}
	f.request("phone.setting.set", map[string]any{"setting": "credentials.api_key", "value": "fixture"}, 403)
	f.server.phone.Access.SetPeer("")
	f.request("phone.access", map[string]any{}, 403)
}

func TestPhoneFolderPagesAndScope36b(t *testing.T) {
	f := newPhoneAccessFixture(t)
	root := t.TempDir()
	started := time.Now()
	for i := 0; i < 5000; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("fixture-%04d.txt", i)), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	link := filepath.Join(root, "fixture-link")
	if runtime.GOOS == "windows" {
		command := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, outside)
		quietproc.Quiet(command)
		if result, err := command.CombinedOutput(); err != nil {
			t.Fatalf("fixture junction: %v %s", err, result)
		}
	} else if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	folderID := f.folder(root)
	f.request("phone.folder.list", map[string]any{"folder": "other", "path": ""}, 403)
	f.request("phone.folder.list", map[string]any{"folder": folderID, "path": "../"}, 403)
	if got := f.request("phone.folder.list", map[string]any{"folder": folderID, "path": "fixture-link"}, 403); got["error"] != "phone_path_refused" {
		t.Fatalf("wrong junction response: %v", got)
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		page := f.request("phone.folder.list", map[string]any{"folder": folderID, "cursor": cursor}, 200)
		for _, raw := range page["entries"].([]any) {
			entry := raw.(map[string]any)
			name := entry["name"].(string)
			if seen[name] || entry["kind"] != "file" || entry["bytes"] != float64(4) || entry["modified"] == nil {
				t.Fatalf("unexpected listing entry: %v", entry)
			}
			seen[name] = true
		}
		if cursor, _ = page["next"].(string); cursor == "" {
			break
		}
	}
	if len(seen) != 5000 {
		t.Fatalf("got %d file entries", len(seen))
	}
	t.Logf("5,000 entries in bounded pages, fixture and listing together %s", time.Since(started))
	f.clock = f.clock.Add(time.Hour)
	f.request("phone.folder.list", map[string]any{"folder": folderID}, 200)
}

func TestPhonePullResumesFiftyMegabytes36b(t *testing.T) {
	f := newPhoneAccessFixture(t)
	root := t.TempDir()
	const size = 50 * 1024 * 1024
	block := bytes.Repeat([]byte("fixture-file-data"), phoneaccess.PartSize/17+1)[:phoneaccess.PartSize]
	file, err := os.Create(filepath.Join(root, "fixture.bin"))
	if err != nil {
		t.Fatal(err)
	}
	original := sha256.New()
	for n := 0; n < size; n += len(block) {
		original.Write(block)
		if _, err := file.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	file.Close()
	folderID := f.folder(root)
	const route = "phone.file.pull"
	var transfer string
	var offset int64
	receipt := sha256.New()
	started := time.Now()
	for offset < size {
		if offset == 10*1024*1024 || offset == 35*1024*1024 {
			f.stream = newPhoneStreamState()
		}
		part := f.request(route, map[string]any{"folder": folderID, "path": "fixture.bin", "offset": offset, "transfer": transfer}, 200)
		transfer = part["transfer"].(string)
		content, err := base64.RawURLEncoding.DecodeString(part["content"].(string))
		if err != nil || int64(len(content))+offset != int64(part["next"].(float64)) || part["sha256"] != hex.EncodeToString(original.Sum(nil)) {
			t.Fatal("pull part or digest did not match the transfer")
		}
		receipt.Write(content)
		offset += int64(len(content))
	}
	if !bytes.Equal(original.Sum(nil), receipt.Sum(nil)) {
		t.Fatal("resumed file digest differs")
	}
	t.Logf("resumed %d bytes in %s", offset, time.Since(started))
	lastID := fmt.Sprint(f.serial)
	repeat := map[string]any{"folder": folderID, "path": "fixture.bin", "transfer": transfer, "offset": offset - phoneaccess.PartSize}
	f.clock = f.clock.Add(time.Hour)
	f.requestID(lastID, route, repeat, 409)
	f.server.phone.Access.SetPeer("")
	f.requestID(lastID, route, repeat, 403)
}

func TestPhoneSendCollisionAwaitsAnswer36b(t *testing.T) {
	f := newPhoneAccessFixture(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "third.txt"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderID := f.folder(root)
	const route = "phone.file.send"
	for _, name := range []string{"first.txt", "second.txt"} {
		body := map[string]any{"folder": folderID, "name": name, "content": "ZGF0YQ", "bytes": 4, "offset": 0}
		f.requestID(name, route, body, 200)
		f.requestID(name, route, body, 200)
	}
	collision := f.request(route, map[string]any{"folder": folderID, "name": "third.txt", "content": "ZGF0YQ", "bytes": 4}, 409)
	if collision["error"] != "phone_name_in_use" {
		t.Fatalf("missing collision response: %v", collision)
	}
	if original, _ := os.ReadFile(filepath.Join(root, "third.txt")); string(original) != "original" {
		t.Fatal("collision modified the existing file")
	}
	f.request(route, map[string]any{"folder": folderID, "transfer": collision["transfer"], "choice": "rename", "new_name": "fourth.txt"}, 200)
	for _, name := range []string{"first.txt", "second.txt", "fourth.txt"} {
		if got, _ := os.ReadFile(filepath.Join(root, name)); string(got) != "data" {
			t.Fatalf("missing published file %s", name)
		}
	}
}

func TestPhoneRelayCarriedAndWaitingRoutes36b(t *testing.T) {
	for route, direct := range map[string]bool{"phone.access": false, "phone.setting.set": false, "phone.folder.list": false, "phone.file.pull": true, "phone.file.send": true} {
		unit, _ := json.Marshal(appRequestUnit{V: 1, Kind: "request", ID: "fixture", Route: route, Body: json.RawMessage(`{}`)})
		if broker.WaitsForDirect(unit) != direct {
			t.Fatalf("relay classification for %s", route)
		}
	}
}

func TestPhonePublishPreservesALateArrival36b(t *testing.T) {
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	stage, err := phoneaccess.CreateStage(root, dir, "pending")
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if _, err := stage.WriteString("from phone"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "received"), []byte("local file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := phoneaccess.PublishFile(dir, stage, path, "pending", "received"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publish should report the collision: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(path, "received")); err != nil || string(data) != "local file" {
		t.Fatalf("late arrival changed: %q, %v", data, err)
	}
}
