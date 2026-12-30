//go:build !windows

package capturing

import (
	"os"
	"strings"
)

func localCaptureRegion() captureRegion {
	locale := os.Getenv("LC_ALL")
	if locale == "" {
		locale = os.Getenv("LANG")
	}
	language, _, _ := strings.Cut(locale, "_")
	switch strings.ToLower(language) {
	case "de", "es", "it", "nl", "pt":
		return captureRegion{",", ".", "dmy"}
	case "fr", "nb", "sv", "pl":
		return captureRegion{",", " ", "dmy"}
	case "ja", "zh", "ko":
		return captureRegion{".", ",", "ymd"}
	}
	if locale == "en_GB" || strings.HasPrefix(locale, "en_GB.") {
		return captureRegion{".", ",", "dmy"}
	}
	return defaultCaptureRegion
}
