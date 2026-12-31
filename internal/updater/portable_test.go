package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAuthorizedLinuxPackageChecksProofAndRejectsDowngrades(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	target := PortableTarget{Platform: "linux", Arch: "amd64", Kind: "desktop", File: "agentb-desktop-amd64.deb", PublicKey: public}
	packageBytes := []byte("stub Debian package")
	digest := sha256.Sum256(packageBytes)
	manifest, err := json.Marshal(portableManifest{Version: "v1.2.0", Commit: strings.Repeat("a", 40), Platform: target.Platform,
		Arch: target.Arch, Kind: target.Kind, File: target.File, Bytes: int64(len(packageBytes)), SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	proof := PortableProof{Manifest: manifest, Signature: ed25519.Sign(private, manifest)}
	var staged bytes.Buffer
	version, _, err := target.StageAuthorizedPackage(proof, "v1.1.0", &staged, bytes.NewReader(packageBytes))
	if err != nil || version != "v1.2.0" || !bytes.Equal(staged.Bytes(), packageBytes) {
		t.Fatalf("signed package did not stage: version=%q error=%v", version, err)
	}
	staged.Reset()
	if _, _, err := target.StageAuthorizedPackage(proof, "v1.3.0", &staged, bytes.NewReader(packageBytes)); err == nil || staged.Len() != 0 {
		t.Fatal("downgrade reached package staging")
	}
	tampered := bytes.Clone(packageBytes)
	tampered[0] ^= 1
	if _, _, err := target.StageAuthorizedPackage(proof, "v1.1.0", io.Discard, bytes.NewReader(tampered)); err == nil {
		t.Fatal("tampered package crossed the installer verifier")
	}
}

func TestPortableCurrentVersionDoesNotRequireInstallAssets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest" {
			t.Errorf("unexpected update metadata request %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(releaseResponse{Tag: "v1.2.0"})
	}))
	defer server.Close()
	manager := New(Options{CurrentVersion: "v1.2.0", LatestURL: server.URL + "/releases/latest",
		Portable: &PortableTarget{Platform: "linux", Arch: "amd64", Kind: "desktop"},
	})
	if err := manager.CheckNow(context.Background()); err != nil || manager.State().Available || manager.State().Error != "" {
		t.Fatalf("the installed release reported an update error: %v, %+v", err, manager.State())
	}
}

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
		handoffFailure                    *InstallFailure
		signature                         []byte
		payload, checkError, installError string
	}{
		{name: "verified", signature: ed25519.Sign(signer, encoded), payload: payload},
		{name: "missing dependency", signature: ed25519.Sign(signer, encoded), payload: payload, handoffFailure: &InstallFailure{Class: "settings", Message: "private local remedy"}},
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
					if err == nil && test.handoffFailure != nil {
						return test.handoffFailure
					}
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
			if test.handoffFailure != nil {
				if err != test.handoffFailure || manager.State().Error != test.handoffFailure.Message {
					t.Fatalf("local install error: %v", err)
				}
				if !ReplayAttempts(manager.dataRoot, func(kind, at string, data map[string]any, ack func()) bool {
					if kind != "install.result" || data["failure_class"] != "settings" || data["stage"] != "verify" || len(data) != 7 {
						t.Fatal(kind, data)
					}
					ack()
					return true
				}) {
					t.Fatal("missing install failure")
				}
				return
			}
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
