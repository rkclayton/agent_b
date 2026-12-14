package tools

import (
	"harness/internal/capture"
	"harness/internal/session"
)

func captureReadDetail(item *session.Session, path string, result CallDetail) CallDetail {
	if result.Err == nil && item.IsCaptureIndex(path) {
		result.Content = capture.FrameText(result.Content)
		result.Untrusted = true
	}
	return result
}
