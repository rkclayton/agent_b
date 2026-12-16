package skills

import (
	"bufio"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type CaptureFlow struct {
	Name   string   `json:"name"`
	Kinds  []string `json:"kinds,omitempty"`
	Folder string   `json:"-"`
}

func ValidCaptureFlowName(name string) bool {
	return name != "" && len(name) <= 192 && utf8.RuneCountInString(name) <= 48 &&
		strings.TrimSpace(name) == name && !strings.ContainsFunc(name, func(value rune) bool {
		return !unicode.IsLetter(value) && !unicode.IsDigit(value) && value != ' ' && value != '-' && value != '_'
	})
}

func captureFlow(source string) *CaptureFlow {
	if !strings.Contains(source, "capture_flow:") {
		return nil
	}
	var flow CaptureFlow
	var nameSeen, kindsSeen, folderSeen bool
	scanner := bufio.NewScanner(strings.NewReader(source))
	scanner.Scan()
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "capture_flow":
			if nameSeen {
				return nil
			}
			nameSeen = true
			flow.Name = strings.Trim(value, "\"'")
		case "capture_kinds":
			if kindsSeen || !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
				return nil
			}
			kindsSeen = true
			list := strings.TrimSpace(value[1 : len(value)-1])
			if list == "" {
				continue
			}
			for kind := range strings.SplitSeq(list, ",") {
				kind = strings.Trim(strings.TrimSpace(kind), "\"'")
				if !slices.Contains([]string{"image", "pdf", "text"}, kind) || slices.Contains(flow.Kinds, kind) {
					return nil
				}
				flow.Kinds = append(flow.Kinds, kind)
			}
		case "capture_folder":
			folder := strings.Trim(value, "\"'")
			if folderSeen || !filepath.IsAbs(folder) || len(folder) > 1024 {
				return nil
			}
			folderSeen = true
			flow.Folder = filepath.Clean(folder)
		}
	}
	if scanner.Err() != nil || !ValidCaptureFlowName(flow.Name) {
		return nil
	}
	return &flow
}
