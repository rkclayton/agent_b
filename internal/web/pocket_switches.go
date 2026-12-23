package web

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"

	"harness/internal/events"
)

type pocketSwitches struct {
	Peer      string `json:"peer"`
	Clipboard bool   `json:"clipboard"`
	Look      bool   `json:"look"`
}

// pocketPartForRoute is the single place to join the phone's Pocket routes to
// plan entitlements once the published plan names which parts require them.
func pocketPartForRoute(route string) string {
	switch route {
	case "task.list", "task.save", "task.remove", "task.run":
		return "tasks"
	case "place.event":
		return "places"
	case "clipboard.get", "clipboard.set":
		return "clipboard"
	case "screen.look":
		return "look"
	case "network.answer":
		return "network"
	default:
		return ""
	}
}

func pocketPeer(device string) string {
	if device == "" {
		return ""
	}
	hash := sha256.Sum256([]byte(device))
	return hex.EncodeToString(hash[:])
}

func (s *Server) pocketSwitches(device string) pocketSwitches {
	peer := pocketPeer(device)
	if peer == "" {
		return pocketSwitches{}
	}
	var saved pocketSwitches
	if pocketRead(filepath.Join(s.pocketFolder(""), "switches.json"), &saved) != nil || saved.Peer != peer {
		return pocketSwitches{Peer: peer}
	}
	return saved
}

func (s *Server) setPocketSwitch(peer, part string, enabled bool) reply {
	s.pocketSwitchMu.Lock()
	defer s.pocketSwitchMu.Unlock()
	device := s.phone.Access.Peer()
	if device == "" || pocketPeer(device) != peer {
		return problem(409, "pairing_changed")
	}
	value := s.pocketSwitches(device)
	switch part {
	case "clipboard":
		value.Clipboard = enabled
	case "look":
		value.Look = enabled
	default:
		return problem(400, "invalid_body")
	}
	if err := pocketWrite(filepath.Join(s.pocketFolder(""), "switches.json"), value); err != nil {
		return problem(500, "pocket_save_failed")
	}
	s.bus.PublishTransient(events.New("pocket.changed", "", "", map[string]any{}))
	return jsonReply(200, value)
}

func (s *Server) pocketState(device string) reply {
	parts := []string{"tasks", "places", "network", "confirm"}
	if s.pocketPlatform().clipboardAvailable() {
		parts = append(parts, "clipboard")
	}
	if s.pocketPlatform().screenAvailable() {
		parts = append(parts, "look")
	}
	switches := s.pocketSwitches(device)
	return jsonReply(200, map[string]any{"v": 1, "parts": parts, "clipboard": switches.Clipboard, "look": switches.Look, "confirm": s.ConfigSnapshot().Approval.ConfirmOnPhone})
}

func (s *Server) clearPocketSwitches() {
	s.pocketSwitchMu.Lock()
	defer s.pocketSwitchMu.Unlock()
	_ = os.Remove(filepath.Join(s.pocketFolder(""), "switches.json"))
}
