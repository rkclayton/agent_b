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
	s.pocketSwitchMu.Lock()
	defer s.pocketSwitchMu.Unlock()
	if s.phone.Access.Peer() != device {
		return problem(403, "phone_access_required")
	}
	settings := s.pocketSwitches(device)
	platform := s.pocketPlatform()
	switch request.Route {
	case "clipboard.get", "clipboard.set":
		if !platform.clipboardAvailable() {
			return problem(501, "unknown_route")
		}
		if !settings.Clipboard {
			return problem(403, "clipboard_off")
		}
		if request.Route == "clipboard.get" {
			if !decodePhoneFields(request.Body, &struct{}{}) {
				return problem(400, "invalid_body")
			}
			result, err := platform.readClipboard()
			if err != nil {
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
			return problem(409, "clipboard_busy")
		}
		return jsonReply(200, map[string]any{})
	case "screen.look":
		if !platform.screenAvailable() {
			return problem(501, "unknown_route")
		}
		if !settings.Look {
			return problem(403, "look_off")
		}
		var in struct {
			Display *int `json:"display,omitempty"`
		}
		if !decodePhoneFields(request.Body, &in) || (in.Display != nil && *in.Display < 1) {
			return problem(400, "invalid_body")
		}
		display := 1
		if in.Display != nil {
			display = *in.Display
		}
		shot, err := platform.readScreen(display)
		if err != nil {
			if err.Error() == "invalid_body" {
				return problem(400, "invalid_body")
			}
			if err.Error() == "screen_locked" {
				return problem(409, "screen_locked")
			}
			if err.Error() == "recording_refused" {
				return problem(409, "recording_refused")
			}
			return problem(409, "no_screen")
		}
		return jsonReply(200, shot)
	}
	return problem(501, "unknown_route")
}
