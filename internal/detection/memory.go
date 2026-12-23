package detection

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"harness/internal/quietproc"
)

// ErrMemoryUnknown says the memory left could not be measured, so none is claimed.
var ErrMemoryUnknown = errors.New("the memory left could not be measured")

// MemoryLeft is the free memory where the model behind a local port runs: its
// graphics card's when the server holds memory there, else the PC's.
func MemoryLeft(ctx context.Context, scriptPath string, port int) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return memoryLeft(ctx, scriptPath, port)
}

func quietOutput(ctx context.Context, name string, args ...string) (string, error) {
	output, err := quietproc.Quiet(exec.CommandContext(ctx, name, args...)).Output()
	return strings.TrimSpace(string(output)), err
}

func windowsMemoryLeft(ctx context.Context, scriptPath string, port int) (int64, error) {
	output, err := quietOutput(ctx, windowsPowerShell(), "-NoLogo", "-NoProfile", "-NonInteractive", "-File", scriptPath, "-MemoryForPort", strconv.Itoa(port))
	var report struct {
		Bytes *int64 `json:"memory_left_bytes"`
	}
	if err != nil || json.Unmarshal([]byte(output), &report) != nil || report.Bytes == nil {
		return -1, ErrMemoryUnknown
	}
	return *report.Bytes, nil
}

var socketPID = regexp.MustCompile(`pid=(\d+)`)

// linuxMemoryLeft ties the server's port to its processes, and those to a card.
func linuxMemoryLeft(ctx context.Context, meminfo string, port int) (int64, error) {
	free := fieldKB(meminfo, "MemAvailable:")
	cards, err := quietOutput(ctx, "nvidia-smi", "--query-compute-apps=pid,gpu_uuid,used_memory", "--format=csv,noheader,nounits")
	if err != nil || cards == "" {
		if free <= 0 {
			return -1, ErrMemoryUnknown
		}
		return free, nil
	}
	sockets, _ := quietOutput(ctx, "ss", "-ltnpH", "sport = :"+strconv.Itoa(port))
	match := socketPID.FindStringSubmatch(sockets)
	if match == nil {
		return -1, ErrMemoryUnknown // a card is in use and the server's process is not visible
	}
	tree, _ := quietOutput(ctx, "ps", "-eo", "pid=,ppid=")
	owned := descendants(tree, match[1])
	for line := range strings.Lines(cards) {
		cells := strings.Split(strings.TrimSpace(line), ", ")
		if len(cells) == 3 && owned[cells[0]] {
			left, err := quietOutput(ctx, "nvidia-smi", "--id="+cells[1], "--query-gpu=memory.free", "--format=csv,noheader,nounits")
			mib, parseErr := strconv.ParseInt(left, 10, 64)
			if err != nil || parseErr != nil {
				return -1, ErrMemoryUnknown
			}
			return mib << 20, nil
		}
	}
	if free <= 0 {
		return -1, ErrMemoryUnknown
	}
	return free, nil
}

func descendants(tree, root string) map[string]bool {
	owned := map[string]bool{root: true}
	for grew := true; grew; {
		grew = false
		for line := range strings.Lines(tree) {
			if cells := strings.Fields(line); len(cells) == 2 && owned[cells[1]] && !owned[cells[0]] {
				owned[cells[0]], grew = true, true
			}
		}
	}
	return owned
}

func fieldKB(text, name string) int64 {
	for line := range strings.Lines(text) {
		if cells := strings.Fields(line); len(cells) >= 2 && cells[0] == name {
			kb, _ := strconv.ParseInt(cells[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}

var vmPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// macMemoryLeft reads vm_stat: a Mac's processor and graphics share one memory.
func macMemoryLeft(report string) (int64, error) {
	size := vmPageSize.FindStringSubmatch(report)
	if size == nil {
		return -1, ErrMemoryUnknown
	}
	page, _ := strconv.ParseInt(size[1], 10, 64)
	var pages int64
	for line := range strings.Lines(report) {
		name, value, _ := strings.Cut(line, ":")
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative":
			count, _ := strconv.ParseInt(strings.Trim(value, " .\r\n"), 10, 64)
			pages += count
		}
	}
	if pages == 0 {
		return -1, ErrMemoryUnknown
	}
	return pages * page, nil
}

// unixFacts is the Windows script's report for Linux and Mac: what the first
// run names and fits a model to.
func unixFacts(memory int64, gpus []map[string]any, cuda, vulkan bool) map[string]any {
	return map[string]any{"supported": true, "system_memory_bytes": memory, "gpus": gpus, "accelerators": map[string]any{"cuda": cuda, "vulkan": vulkan}}
}

// linuxFacts names the graphics cards but offers no accelerator: the runtime installed on
// Linux is the processor's, so a model is chosen by the system's memory.
func linuxFacts(ctx context.Context, meminfo, drmRoot string, readFile func(string) ([]byte, error)) map[string]any {
	gpus := []map[string]any{}
	cards, err := quietOutput(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits")
	if err == nil {
		for line := range strings.Lines(cards) {
			name, size, ok := strings.Cut(strings.TrimSpace(line), ", ")
			if mib, err := strconv.ParseInt(size, 10, 64); ok && err == nil {
				gpus = append(gpus, map[string]any{"vendor": "NVIDIA", "name": name, "vram_bytes": mib << 20})
			}
		}
	}
	paths, _ := filepath.Glob(filepath.Join(drmRoot, "card*", "device", "mem_info_vram_total"))
	for _, path := range paths {
		data, _ := readFile(path)
		if size, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && size > 0 {
			gpus = append(gpus, map[string]any{"vendor": "AMD", "name": "AMD graphics", "vram_bytes": size})
		}
	}
	return unixFacts(fieldKB(meminfo, "MemTotal:"), gpus, false, false)
}
