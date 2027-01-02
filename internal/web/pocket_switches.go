package web

import (
	"harness/internal/hostplatform"
	"time"
)

// pocketPartForRoute names the Pro-only routes. An ordinary in-chat photo
// request or attachment uses the shared upload route and is checked separately.
func pocketPartForRoute(route string) string {
	switch route {
	case "capture.list", "capture.send", "capture.remove", "capture.flows", "capture.status", "capture.review", "capture.review.photo":
		return "capture"
	case "capture.routes", "capture.batch.deliver", "capture.batch.status":
		return "scan"
	case "phone.folder.list", "phone.file.pull", "phone.file.send":
		return "files"
	case "task.list", "task.save", "task.remove", "task.run":
		return "tasks"
	case "place.event":
		return "places"
	case "clipboard.get", "clipboard.set":
		return "clipboard"
	case "screen.look", "screen.watch", "screen.touch":
		return "look"
	case "network.answer":
		return "network"
	default:
		return ""
	}
}

// pocketPaidPlan uses the pairing's signed plan token, and asks for a new one before it refuses.
// The service issues the development pairing's paid plan too.
func (c *BrokerClient) pocketPaidPlan() bool {
	return c.heldPaidPlan() || c.lan.ticketURL != "" && c.freshPaidPlan()
}

func (c *BrokerClient) heldPaidPlan() bool {
	c.mu.Lock()
	plan := c.lan.plan
	c.mu.Unlock()
	return plan.Plan == "paid" && !plan.Expired(time.Now())
}

func (s *Server) pocketPlanAllows(live *phoneStreamState) bool {
	if live != nil && live.pocketPaid != nil {
		return live.pocketPaid()
	}
	if client, ok := s.brokerHost().(*BrokerClient); ok {
		return client.pocketPaidPlan()
	}
	// The local dispatcher has no account when exercised with a stand-in link.
	return true
}

func (s *Server) pocketState(_ string) reply {
	platform := s.pocketPlatform()
	parts := []string{"tasks", "places", "network", "confirm"}
	if platform.clipboardAvailable() {
		parts = append(parts, "clipboard")
	}
	if platform.screenAvailable() {
		parts = append(parts, "look")
	}
	out := map[string]any{"v": 1, "parts": parts, "clipboard": platform.clipboardAvailable(), "look": platform.screenAvailable(), "confirm": s.ConfigSnapshot().Approval.ConfirmOnPhone}
	if platform.screenAvailable() {
		out["look_version"] = 2
		if hostplatform.WatchAvailable() {
			out["watch_version"] = 1
			out["touch_version"] = 1
		}
	}
	return jsonReply(200, out)
}
