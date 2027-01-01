//go:build !windows

package web

import (
	"context"
	"fmt"
)

func nativeFolderPicker(context.Context, string) (string, error) {
	return "", fmt.Errorf("native folder picker is available only on Windows")
}

func osVersion() string { return "other" }

func totalRAM() int64     { return 0 }
func speechMemory() int64 { return 0 }
