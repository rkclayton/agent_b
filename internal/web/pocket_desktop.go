package web

import (
	"strings"
	"unicode/utf8"

	"harness/internal/hostplatform"
)

type pocketDesktopOps struct {
	clipboardAvailable, screenAvailable func() bool
	readClipboard                       func() (hostplatform.PocketClipboard, error)
	writeClipboard                      func(string) error
	readScreen                          func(int) (hostplatform.PocketScreen, error)
}

func (s *Server) pocketPlatform() pocketDesktopOps {
	if s.pocketDesktopOps != nil {
		return *s.pocketDesktopOps
	}
	return pocketDesktopOps{hostplatform.PocketClipboardAvailable, hostplatform.PocketScreenAvailable, hostplatform.ReadPocketClipboard, hostplatform.WritePocketClipboard, hostplatform.ReadPocketScreen}
}

func (s *Server) pocketDesktop(device string, request appRequestUnit) reply {
	s.pocketDesktopMu.Lock()
	defer s.pocketDesktopMu.Unlock()
	if device == "" || s.phone.Access.Peer() != device {
		return problem(403, "phone_access_required")
	}

	platform := s.pocketPlatform()
	switch request.Route {
	case "clipboard.get", "clipboard.set":
		if !platform.clipboardAvailable() {
			return problem(501, "unknown_route")
		}
		if request.Route == "clipboard.get" {
			if !decodePhoneFields(request.Body, &struct{}{}) {
				return problem(400, "invalid_body")
			}
			result, err := platform.readClipboard()
			if err != nil {
				s.recordCause("request", "Clipboard", "read", "clipboard_busy", "unavailable", err)
				return problem(409, "clipboard_busy")
			}
			return jsonReply(200, result)
		}
		var in struct {
			Text string `json:"text"`
		}
		if !decodePhoneFields(request.Body, &in) || len(in.Text) == 0 || len(in.Text) > hostplatform.PocketClipboardMax || !utf8.ValidString(in.Text) || strings.ContainsRune(in.Text, 0) {
			return problem(400, "invalid_body")
		}
		if err := platform.writeClipboard(in.Text); err != nil {
			s.recordCause("request", "Clipboard", "write", "clipboard_busy", "unavailable", err)
			return problem(409, "clipboard_busy")
		}
		return jsonReply(200, map[string]any{})
	case "screen.look":
		if !platform.screenAvailable() {
			return problem(501, "unknown_route")
		}
		var in struct {
			List    bool `json:"list,omitempty"`
			Display *int `json:"display,omitempty"`
		}
		if !decodePhoneFields(request.Body, &in) || (in.Display != nil && (in.List || *in.Display < 1)) {
			return problem(400, "invalid_body")
		}
		display := 1
		if in.List {
			display = 0
		} else if in.Display != nil {
			display = *in.Display
		}
		shot, err := platform.readScreen(display)
		if err != nil {
			if err.Error() == "invalid_body" {
				return problem(400, "invalid_body")
			}
			reason := "no_screen"
			switch err.Error() {
			case "screen_locked", "recording_refused":
				reason = err.Error()
			}
			step := "capture"
			if in.List {
				step = "list"
			}
			s.recordCause("request", "Look", step, reason, "unavailable", err)
			return problem(409, reason)
		}
		if in.List {
			return jsonReply(200, map[string]any{"screens": shot.Screens})
		}
		return jsonReply(200, shot)
	}
	return problem(501, "unknown_route")
}
