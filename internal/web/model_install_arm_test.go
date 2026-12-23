package web

import (
	"strings"
	"testing"
)

// No download for an ARM PC names an x64 build, and an x64 PC's are unchanged.
func TestTheModelServerMatchesTheProcessor3cr(t *testing.T) {
	for arch, word := range map[string]string{"amd64": "-x64.zip", "arm64": "-arm64.zip"} {
		catalog := llamaRuntimeFor(arch)
		if len(catalog.Backend["cpu"]) == 0 {
			t.Fatalf("%s has no CPU build", arch)
		}
		for backend, assets := range catalog.Backend {
			for _, asset := range assets {
				if !strings.HasSuffix(asset.Name, word) || !strings.HasSuffix(asset.URL, "/"+asset.Name) || len(asset.SHA256) != 64 || asset.Bytes < 1 {
					t.Errorf("%s %s: %+v", arch, backend, asset)
				}
			}
		}
	}
}
