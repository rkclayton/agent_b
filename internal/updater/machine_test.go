package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The release carries both installers; each PC is offered the one for its own
// processor, and a release from before the ARM pair still updates an ARM PC.
func TestTheUpdaterTakesTheInstallerForThisProcessor3cr(t *testing.T) {
	setups := map[string]string{setupName: "x64 setup", armSetupName: "arm64 setup"}
	for _, row := range []struct {
		name     string
		arm, has bool
		want     string
	}{
		{"x64 PC", false, true, "x64 setup"},
		{"ARM PC", true, true, "arm64 setup"},
		{"ARM PC, older release", true, false, "x64 setup"},
	} {
		t.Run(row.name, func(t *testing.T) {
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				name := strings.TrimPrefix(r.URL.Path, "/")
				manifestFor := map[string]string{manifestName: setupName, armManifestName: armSetupName}
				switch {
				case name == "latest":
					assets := []map[string]string{}
					for _, asset := range []string{manifestName, setupName, armManifestName, armSetupName} {
						if row.has || asset == manifestName || asset == setupName {
							assets = append(assets, map[string]string{"name": asset, "browser_download_url": server.URL + "/" + asset})
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.5.0", "assets": assets})
				case manifestFor[name] != "":
					body := setups[manifestFor[name]]
					digest := sha256.Sum256([]byte(body))
					_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.5.0", "commit": strings.Repeat("a", 40), "file": manifestFor[name],
						"sha256": hex.EncodeToString(digest[:]), "bytes": len(body),
						"exe_identity": map[string]any{"tag": "v1.5.0", "commit": strings.Repeat("a", 40), "dirty": false}})
				case setups[name] != "":
					_, _ = w.Write([]byte(setups[name]))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			manager := New(Options{CurrentVersion: "v1.4.0", DataRoot: t.TempDir(), LatestURL: server.URL + "/latest", Client: server.Client(),
				VerifySignature:  func(context.Context, string) error { return nil },
				InspectInstaller: func(context.Context, string) (string, error) { return "pinned", nil }})
			manager.armMachine = func() bool { return row.arm }
			release, err := manager.fetchRelease(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			path, err := manager.download(context.Background(), release.availableRelease)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(path); string(got) != row.want {
				t.Fatalf("downloaded %q, want %q", got, row.want)
			}
		})
	}
}
