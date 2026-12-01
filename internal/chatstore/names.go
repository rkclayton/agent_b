// Package chatstore maps durable chats to the real directory tree operators see.
package chatstore

import (
	"fmt"
	"os"
	"strings"
	"unicode"
)

const maxComponentUnits = 255

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeName returns one valid Windows directory component. Display labels
// remain unchanged; only their on-disk representation passes through here.
func SanitizeName(label string) string {
	var value strings.Builder
	for _, r := range label {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '_'
		}
		value.WriteRune(r)
	}
	name := strings.TrimRight(value.String(), ". ")
	if name == "" || name == "." || name == ".." {
		name = "chat"
	}
	base := name
	if at := strings.IndexByte(base, '.'); at >= 0 {
		base = base[:at]
	}
	if reservedNames[strings.ToUpper(base)] {
		name = "_" + name
	}
	name = truncateUnits(name, maxComponentUnits)
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return "chat"
	}
	return name
}

// AvailableName applies deterministic, case-insensitive counters to collisions.
func AvailableName(root, label string) (string, error) {
	return availableName(root, SanitizeName(label), " (%d)", ". ")
}

func availableChatName(root, label string) (string, error) {
	parts := strings.FieldsFunc(label, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	})
	name := strings.Trim(strings.Join(parts, "-"), "-")
	if name == "" {
		name = "chat"
	}
	name = strings.TrimRight(truncateUnits(name, maxComponentUnits), "-")
	if reservedNames[strings.ToUpper(name)] {
		name = "_" + name
	}
	return availableName(root, name, "-%d", "-")
}

func availableName(root, base, suffixFormat, trimSuffix string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	used := make(map[string]bool, len(entries))
	for _, entry := range entries {
		used[strings.ToLower(entry.Name())] = true
	}
	if !used[strings.ToLower(base)] {
		return base, nil
	}
	for counter := 2; ; counter++ {
		suffix := fmt.Sprintf(suffixFormat, counter)
		candidate := strings.TrimRight(truncateUnits(base, maxComponentUnits-len(suffix)), trimSuffix) + suffix
		if !used[strings.ToLower(candidate)] {
			return candidate, nil
		}
	}
}

func truncateUnits(value string, maximum int) string {
	var result strings.Builder
	units := 0
	for _, r := range value {
		size := 1
		if r > 0xffff {
			size = 2
		}
		if units+size > maximum {
			break
		}
		result.WriteRune(r)
		units += size
	}
	return result.String()
}
