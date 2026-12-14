package tools

import (
	"harness/internal/capture"
	"harness/internal/session"
)

func captureReadDetail(item *session.Session, path string, result CallDetail) CallDetail {
	if result.Err == nil {
		if content, untrusted := captureReadContent(item, path, result.Content); untrusted {
			result.Content, result.Untrusted = content, true
		}
	}
	return result
}

func captureReadContent(item *session.Session, path, content string) (string, bool) {
	if item.IsCaptureIndex(path) {
		return capture.FrameText(content), true
	}
	return content, false
}
