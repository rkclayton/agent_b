package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPortableUpdateVerifiesBeforeHandoff(t *testing.T) {
	key, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const filename = "agentb-macos-headless-arm64"
	const name = "release-macos-arm64-headless.json"
	const payload = "signed fixture"
	manifest := portableManifest{
		Version: "v1.2.0", Commit: strings.Repeat("a", 40), Platform: "macos",
		Arch: "arm64", Kind: "headless", File: filename, Bytes: int64(len(payload)),
	}
	hash := sha256.Sum256([]byte(payload))
	manifest.SHA256 = hex.EncodeToString(hash[:])
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name                              string
		signature                         []byte
		payload, checkError, installError string
	}{
		{name: "verified", signature: ed25519.Sign(signer, encoded), payload: payload},
		{name: "unsigned", checkError: "signature"},
		{name: "tampered", signature: ed25519.Sign(signer, encoded), payload: "signed fixturE", installError: "SHA-256 mismatch"},
		{name: "oversized", signature: ed25519.Sign(signer, encoded), payload: payload + "x", installError: "size mismatch"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/releases/latest":
					assets := []releaseAsset{
						{Name: name, URL: server.URL + "/" + name},
						{Name: name + ".sig", URL: server.URL + "/" + name + ".sig"},
						{Name: filename, URL: server.URL + "/" + filename},
					}
					_ = json.NewEncoder(w).Encode(releaseResponse{Tag: manifest.Version, Assets: assets})
				case "/releases":
					_, _ = w.Write([]byte("[]"))
				case "/" + name:
					_, _ = w.Write(encoded)
				case "/" + name + ".sig":
					_, _ = w.Write(test.signature)
				case "/" + filename:
					_, _ = w.Write([]byte(test.payload))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			var installed PortableAsset
			var staged []byte
			manager := New(Options{
				CurrentVersion: "v1.1.0", DataRoot: t.TempDir(), LatestURL: server.URL + "/releases/latest",
				Enabled:  func() bool { return false },
				Portable: &PortableTarget{Platform: "macos", Arch: "arm64", Kind: "headless", File: filename, PublicKey: key},
				ApplyPortable: func(asset PortableAsset) error {
					installed = asset
					var err error
					staged, err = os.ReadFile(asset.Path)
					return err
				},
			})
			err := manager.CheckNow(context.Background())
			if test.checkError != "" {
				if err == nil || !strings.Contains(err.Error(), test.checkError) || manager.State().Available {
					t.Fatalf("unverifiable update offered: %v, %+v", err, manager.State())
				}
				return
			}
			if err != nil || !manager.State().Available || manager.State().Enabled {
				t.Fatalf("manual check: %v, %+v", err, manager.State())
			}
			if manager.TriggerIfStale(context.Background(), 0) || !manager.State().Available {
				t.Fatal("attaching a window while automatic checks are off cleared the manual offer")
			}
			_, err = manager.Install(context.Background(), "")
			if test.installError != "" {
				if err == nil || !strings.Contains(err.Error(), test.installError) || installed.Path != "" {
					t.Fatalf("unverified asset passed handoff: %v, %+v", err, installed)
				}
				return
			}
			if err != nil || installed.Version != manifest.Version || installed.Commit != manifest.Commit {
				t.Fatalf("handoff: %v, %+v", err, installed)
			}
			if string(staged) != payload {
				t.Fatalf("staged asset: %q", staged)
			}
			if _, err := os.Stat(installed.Path); !os.IsNotExist(err) {
				t.Fatalf("temporary download was retained: %v", err)
			}
		})
	}
}
