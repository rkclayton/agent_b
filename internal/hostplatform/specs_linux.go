//go:build linux

package hostplatform

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func ReadSpecs(context.Context) Specs {
	var specs Specs
	if body, err := os.ReadFile("/etc/os-release"); err == nil {
		specs.OS = osRelease(string(body))
	}
	if body, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		specs.CPUName = cpuName(string(body))
	}
	if body, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(body), "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "MemTotal:" {
				kilobytes, _ := strconv.ParseInt(fields[1], 10, 64)
				specs.Memory = kilobytes << 10
			}
		}
	}
	specs.GPUVendor, specs.VRAM = drmGPU("/sys/class/drm")
	return specs
}

// drmGPU picks the card a model would run on: a discrete vendor before Intel's. The
// kernel states the memory of an AMD card only.
func drmGPU(root string) (string, int64) {
	cards, err := filepath.Glob(filepath.Join(root, "card[0-9]*", "device", "vendor"))
	if err != nil || len(cards) == 0 {
		return "none", 0
	}
	rank := map[string]int{"nvidia": 3, "amd": 2, "intel": 1}
	best, vram := "none", int64(0)
	for _, path := range cards {
		body, _ := os.ReadFile(path)
		vendor := map[string]string{"0x10de": "nvidia", "0x1002": "amd", "0x8086": "intel"}[strings.TrimSpace(string(body))]
		if rank[vendor] <= rank[best] {
			continue
		}
		best, vram = vendor, 0
		if total, err := os.ReadFile(filepath.Join(filepath.Dir(path), "mem_info_vram_total")); err == nil {
			vram, _ = strconv.ParseInt(strings.TrimSpace(string(total)), 10, 64)
		}
	}
	return best, vram
}
