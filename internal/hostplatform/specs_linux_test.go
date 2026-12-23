//go:build linux

package hostplatform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheDiscreteCardIsTheOneReported3cs(t *testing.T) {
	root := t.TempDir()
	if vendor, _ := drmGPU(root); vendor != "none" {
		t.Fatalf("no card reads as %q", vendor)
	}
	for card, files := range map[string]map[string]string{
		"card0": {"vendor": "0x8086\n"},
		"card1": {"vendor": "0x1002\n", "mem_info_vram_total": "17163091968\n"},
	} {
		device := filepath.Join(root, card, "device")
		if err := os.MkdirAll(device, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(device, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if vendor, vram := drmGPU(root); vendor != "amd" || vram != 17163091968 {
		t.Fatalf("%q %d", vendor, vram)
	}
	if specs := ReadSpecs(t.Context()); specs.Memory <= 0 || specs.OS == "" {
		t.Fatalf("this host reads as %+v", specs)
	}
}
