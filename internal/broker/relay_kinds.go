package broker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The relay as a limited fallback (docs/direct-transport-v1.md § 7.1, decision D9, decided
// by the operator 2026-12-06: "files wait for direct"). The broker carries ciphertext and
// cannot tell one kind from another, so the sending client keeps the list: a unit of a
// waiting kind never goes onto the relay. Both roles hold it here, the agent's Client
// and the DeviceClient a phone app imports, so a phone gets the rule without code of
// its own (item 352).

// DirectRouteRequired is the app-message error word a waiting kind is answered with on
// the relay (§ 7.1); RouteDirect and RouteRelay are the two words a client shows.
const (
	DirectRouteRequired = "direct_route_required"
	RouteDirect         = "direct"
	RouteRelay          = "relay"
)

// ErrDirectRouteRequired is the error a send of a waiting kind returns while the route is
// the relay. errors.Is finds it; its text is the error word, so an app can say so where
// the action was taken. A send that returns it with a delivery handle was HELD: it starts
// by itself when a direct route is pinned, in this transport session or a later one.
var ErrDirectRouteRequired = errors.New(DirectRouteRequired)

// errHeldFull is ErrDirectRouteRequired when the held list is at its bound: nothing was
// held, and the caller asks again later.
var errHeldFull = fmt.Errorf("%w: the units waiting for a direct route are at their bound", ErrDirectRouteRequired)

// Held units are bounded by count and by bytes for the life of the process; the bytes
// bound holds several delivered files at the 8 MiB unit.
const (
	maxHeldUnits = 64
	maxHeldBytes = 64 << 20
)

// relayWaitingRoutes are the request routes of § 7.1's "Waits for a direct route" row;
// `part` is a unit kind of its own. The list is the contract's, exactly.
var relayWaitingRoutes = map[string]bool{
	"capture.review.photo":   true,
	"chat.attachment.upload": true,
	"file.get":               true,
	"chat.file":              true,
	"chat.mirror":            true,
	"chat.mirror.since":      true,
	"chat.mirror.take":       true,
	"skill.author":           true,
	"chat.delete.all":        true,
	"phone.file.pull":        true,
	"phone.file.send":        true,
	"screen.look":            true,
}

// RelayWaitingKinds is § 7.1's waiting row in the document's order.
func RelayWaitingKinds() []string {
	return []string{"chat.attachment.upload", "chat.file", "part", "chat.mirror", "chat.mirror.since", "chat.mirror.take", "skill.author", "chat.delete.all", "phone.file.pull", "phone.file.send", "screen.look", "capture.review.photo", "file.get"}
}

// unitHead is the only part of an app-message unit this package reads: its kind, and a
// request's route and id. Nothing else of the plaintext is looked at.
type unitHead struct {
	Kind  string `json:"kind"`
	Route string `json:"route"`
	ID    string `json:"id"`
}

func readUnitHead(plaintext []byte) (unitHead, bool) {
	var head unitHead
	if len(plaintext) == 0 || plaintext[0] != '{' || json.Unmarshal(plaintext, &head) != nil {
		return unitHead{}, false
	}
	return head, true
}

// WaitsForDirect reports whether an app-message unit is of a kind § 7.1 keeps off the
// relay: a `part`, or a request whose route is in the waiting row.
func WaitsForDirect(plaintext []byte) bool {
	// a cheap screen first: every waiting unit names "part" or one of the routes
	if !bytes.Contains(plaintext, []byte(`"part"`)) && !bytes.Contains(plaintext, []byte(`"chat.`)) && !bytes.Contains(plaintext, []byte(`"skill.author"`)) && !bytes.Contains(plaintext, []byte(`"phone.file.`)) && !bytes.Contains(plaintext, []byte(`"screen.look"`)) && !bytes.Contains(plaintext, []byte(`"file.get"`)) && !bytes.Contains(plaintext, []byte(`"capture.review.photo"`)) {
		return false
	}
	head, ok := readUnitHead(plaintext)
	if !ok {
		return false
	}
	return head.Kind == "part" || head.Kind == "request" && relayWaitingRoutes[head.Route]
}

// directRouteRequiredAnswer is the local answer to a waiting request that came on the
// relay: the app-message response for the request's id. Scoped files report a
// waiting state; the older direct-only requests keep their status and error word.
func directRouteRequiredAnswer(plaintext []byte) ([]byte, bool) {
	head, ok := readUnitHead(plaintext)
	if !ok || head.Kind != "request" || head.ID == "" || (!relayWaitingRoutes[head.Route] && head.Route != "screen.watch" && head.Route != "screen.touch") {
		return nil, false
	}
	status, body := 409, map[string]string{"error": DirectRouteRequired}
	if strings.HasPrefix(head.Route, "phone.file.") {
		status = 202
		body = map[string]string{"state": "waiting_for_direct", "message": "waiting for a direct route"}
	}
	out, err := json.Marshal(struct {
		V      int               `json:"v"`
		Kind   string            `json:"kind"`
		ID     string            `json:"id"`
		Status int               `json:"status"`
		Body   map[string]string `json:"body"`
	}{1, "response", head.ID, status, body})
	return out, err == nil
}

// heldUnit is one unit waiting for a direct route. handle is the device's delivery
// handle, nil on the agent.
type heldUnit struct {
	plaintext []byte
	handle    *DeviceDelivery
}

// heldList is FIFO and bounded; a unit waits in it until a direct route is pinned.
type heldList struct {
	units    []heldUnit
	bytes    int
	flushing bool
}

func (h *heldList) add(unit heldUnit) bool {
	if len(h.units) >= maxHeldUnits || h.bytes+len(unit.plaintext) > maxHeldBytes {
		return false
	}
	h.units = append(h.units, unit)
	h.bytes += len(unit.plaintext)
	return true
}

// front takes the oldest unit; putBack returns it when it could not go.
func (h *heldList) front() (heldUnit, bool) {
	if len(h.units) == 0 {
		return heldUnit{}, false
	}
	unit := h.units[0]
	h.units[0] = heldUnit{}
	h.units = h.units[1:]
	h.bytes -= len(unit.plaintext)
	return unit, true
}

func (h *heldList) putBack(unit heldUnit) {
	h.units = append([]heldUnit{unit}, h.units...)
	h.bytes += len(unit.plaintext)
}

// busy is true while held units are still to go: a new unit of a waiting kind then
// queues behind them even on a direct route, so the order is the order sent.
func (h *heldList) busy() bool { return len(h.units) > 0 || h.flushing }
