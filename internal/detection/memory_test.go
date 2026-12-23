package detection

import (
	"context"
	"os"
	"testing"
)

func TestMemoryLeftReadersReportOnlyWhatTheyRead3cx(t *testing.T) {
	mac, err := macMemoryLeft("Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free:    1000.\nPages active:  9000.\nPages inactive: 2000.\nPages speculative: 500.\n")
	if err != nil || mac != 3500*16384 {
		t.Fatalf("mac: %d %v", mac, err)
	}
	if _, err := macMemoryLeft("nothing here"); err == nil {
		t.Fatal("an unreadable report gave a number")
	}
	owned := descendants("1 0\n40 1\n41 40\n42 41\n50 1\n", "40")
	if len(owned) != 3 || !owned["42"] || owned["50"] {
		t.Fatalf("the server's processes are %v", owned)
	}
	if got := fieldKB("MemTotal: 2048 kB\nMemAvailable:  1024 kB\n", "MemAvailable:"); got != 1<<20 {
		t.Fatalf("linux: %d", got)
	}
}

func TestLinuxFactsReadTheCardsMemory3cx(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/card0/device", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/card0/device/mem_info_vram_total", []byte("17163091968\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	facts := linuxFacts(context.Background(), "MemTotal: 33554432 kB\n", root, os.ReadFile)
	gpus := facts["gpus"].([]map[string]any)
	if facts["system_memory_bytes"] != int64(32<<30) || len(gpus) == 0 || gpus[len(gpus)-1]["vram_bytes"] != int64(17163091968) {
		t.Fatalf("facts: %v", facts)
	}
}
