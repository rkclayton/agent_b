package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/session"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestBasicService527(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI")
	}
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("cross-origin request received") }))
	defer foreign.Close()
	const username = "fixture-key-527"
	const password = "fixture-password-527"
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != username || p != password {
			t.Error("wrong Basic credential")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, foreign.URL, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("ETag", p)
		if r.URL.Path == "/denied" {
			w.WriteHeader(http.StatusForbidden)
		}
		fmt.Fprint(w, u, " ", p, " ", strings.TrimPrefix(r.Header.Get("Authorization"), "Basic "))
	}))
	defer api.Close()
	root := t.TempDir()
	vault := credential.NewVault(root)
	if err := vault.Put("old", api.URL, "", username); err != nil {
		t.Fatal(err)
	}
	save := func(name string, commit func() error) error {
		return vault.SaveKey("old", name, []string{api.URL}, "basic", "", "", password, commit)
	}
	if err := save("new", func() error { return errors.New("fixture save failure") }); err == nil || vault.Has("new") || !vault.Has("old") {
		t.Fatal("partial failed rename")
	}
	if err := vault.Put("occupied", "https://other.example.test", "", "fixture-other"); err != nil {
		t.Fatal(err)
	}
	if err := save("occupied", nil); err == nil || !vault.Has("old") {
		t.Fatal("duplicate rename succeeded")
	}
	if err := save("new", nil); err != nil {
		t.Fatal(err)
	}
	services := map[string]config.Service{"fixture": {BaseURL: api.URL, Auth: "stored:new", AllowedMethods: []string{"GET"}, TimeoutS: 5, MaxBodyKB: 16}}
	tool := NewCallService(services)
	tool.SetVault(credential.NewVault(root))
	tool.SetHTTPClientForTest(api.Client())
	call := func(ctx context.Context, name, path string) CallDetail {
		return tool.CallDetailed(ctx, &session.Session{}, map[string]any{"service": name, "method": "GET", "path": path})
	}
	for _, name := range []string{"fixture", api.URL} {
		d := call(t.Context(), name, "/read")
		if d.Err != nil {
			t.Fatal(d.Err)
		}
		r := d.Metadata["authentication"].(serviceAuthReceipt)
		if !r.Attached || r.State != "applied" || r.Name != "new" || r.Scheme != "basic" {
			t.Fatalf("receipt=%+v", r)
		}
		meta, _ := json.Marshal(d.Metadata)
		req := http.Request{Header: http.Header{}}
		req.SetBasicAuth(username, password)
		for _, secret := range []string{username, password, strings.TrimPrefix(req.Header.Get("Authorization"), "Basic ")} {
			if strings.Contains(d.Content+string(meta), secret) {
				t.Fatal("reflected credential")
			}
		}
	}
	d := call(t.Context(), "fixture", "/denied")
	if d.Err != nil || d.Metadata["status"] != 403 || !d.Metadata["authentication"].(serviceAuthReceipt).Attached {
		t.Fatal("denied HTTP response lost its receipt")
	}
	missing := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential")
		}
		fmt.Fprint(w, "ok")
	}))
	defer missing.Close()
	tool.SetHTTPClientForTest(missing.Client())
	d = call(t.Context(), missing.URL, "/")
	if d.Err != nil || d.Metadata["authentication"].(serviceAuthReceipt).State != "no_match" {
		t.Fatal("unbound HTTPS request receipt")
	}
	d = call(t.Context(), "fixture", "https://other.example.test/")
	if d.Err == nil || d.Metadata["authentication"].(serviceAuthReceipt).State != "never_sent" {
		t.Fatal("invalid request receipt")
	}
	tool.SetHTTPClientForTest(api.Client())
	if d := call(t.Context(), "fixture", "/redirect"); d.Err == nil {
		t.Fatal("redirect followed")
	}
	denied := WithCredentialApproval(t.Context(), func(context.Context, credential.Entry, string) error { return errors.New("denied") })
	d = call(denied, "fixture", "/read")
	if d.Err == nil || d.Metadata["authentication"].(serviceAuthReceipt).State != "withheld" {
		t.Fatal("withheld receipt")
	}
}

func TestCommandOutputStop527(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell process tree")
	}
	root := t.TempDir()
	cfg := config.Defaults(root)
	cfg.Shell.OperatorContext = true
	shell := NewShell(cfg.Shell)
	shell.Configure(cfg)
	script := NewRunScript(shell)
	item := &session.Session{ID: "fixture", Workspace: root}
	for _, which := range []string{"shell", "script"} {
		var d CallDetail
		if which == "shell" {
			d = shell.CallDetailed(t.Context(), item, map[string]any{"command": "node -e \"const write=()=>{while(process.stdout.write(Buffer.alloc(65536,65))){} process.stdout.once('drain',write)};write()\"", "timeout_s": 30})
		} else {
			d = script.CallDetailed(t.Context(), item, map[string]any{"language": "powershell", "source": "$chunk='a'*32768\nwhile($true){[Console]::Error.WriteLine($chunk)}", "timeout_s": 30})
		}
		if d.Err == nil || d.Metadata["reason"] != "output_limit" || d.Metadata["observed_bytes"].(int64) <= shellOutputStopBytes {
			t.Fatalf("%s did not stop on limit: %v", which, d.Metadata)
		}
	}
	for _, cmd := range []string{"[Console]::Write(('a'*1048576)+'end')", "Write-Output 'end'"} {
		d := script.CallDetailed(t.Context(), item, map[string]any{"language": "powershell", "source": cmd})
		if d.Err != nil || !strings.Contains(d.Content, "end") {
			t.Fatal("finite command failed")
		}
	}
}
