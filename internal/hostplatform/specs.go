package hostplatform

import (
	"strconv"
	"strings"
)

// Specs are the host facts the start record puts into bands (item 3cs). A zero or empty
// field was not readable.
type Specs struct {
	OS        string // name and version, from a fixed list of names
	Memory    int64
	GPUVendor string
	VRAM      int64
	CPUName   string
}

// osRelease reads the distribution and its version from an os-release file.
func osRelease(body string) string {
	id, version := "", ""
	for _, line := range strings.Split(body, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch value = strings.Trim(value, `"'`); key {
		case "ID":
			id = strings.ToLower(value)
		case "VERSION_ID":
			version = value
		}
	}
	switch id {
	case "ubuntu", "debian", "fedora", "arch", "linuxmint", "opensuse-leap", "opensuse-tumbleweed", "rhel", "pop", "nixos":
	default:
		id = "linux"
	}
	return strings.TrimSpace(id + " " + numericVersion(version))
}

// numericVersion keeps a dotted number and refuses anything else.
func numericVersion(text string) string {
	text = strings.TrimSpace(text)
	parts := strings.Split(text, ".")
	if len(parts) > 3 {
		return ""
	}
	for _, part := range parts {
		if value, err := strconv.Atoi(part); err != nil || value < 0 || value > 99999999 {
			return ""
		}
	}
	return text
}
