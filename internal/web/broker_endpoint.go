package web

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"harness/internal/broker"
	"harness/internal/hostplatform"

	"rsc.io/qr"
)

// the three things Settings asks the product about the broker —
// what the connection is doing, start a pairing, and revoke one.
//
// A CONTROL-PLANE SURFACE, under These handlers are reached from the loopback
// page like every other Settings action; no tool process is anywhere near them, and no
// broker credential is ever in a response.

// BrokerHost is what the server needs from the broker client. It is an interface so the
// endpoint can be tested without a network and so the client's own lifetime is owned by
// the harness rather than by an HTTP handler.
type BrokerHost interface {
	Status() broker.Status
	// IdentityKey is this AgentB's Ed25519 identity public key, which the pairing link
	// carries so the phone can compare it with what the broker sends it.
	IdentityKey() []byte
	PairingOffer() (broker.PairingOffer, bool)
	BeginPairing() (broker.PairingOffer, error)
	ConfirmPairing(pairingID string) bool
	CancelPairing() error
	RevokePairing() error
}

// SetBrokerHost hands the server the running client. Nil means the feature is off,
// which is what an empty broker.url leaves.
func (s *Server) SetBrokerHost(host BrokerHost) {
	if client, ok := host.(*BrokerClient); ok {
		client.attach(s)
	}
	s.brokerMu.Lock()
	s.broker = host
	s.brokerMu.Unlock()
}

func (s *Server) brokerHost() BrokerHost {
	s.brokerMu.RLock()
	defer s.brokerMu.RUnlock()
	return s.broker
}

// NO ADDRESS LEAVES THE PROCESS. The page cannot show, edit or leak what it
// is never sent, so the status says what the connection is doing and nothing about where.
type brokerStatusResponse struct {
	LANUpgrade bool `json:"lan_upgrade,omitempty"`
	broker.Status
	Pocket          pocketSwitches       `json:"pocket"`
	PocketClipboard bool                 `json:"pocket_clipboard"`
	PocketLook      bool                 `json:"pocket_look"`
	Offer           *broker.PairingOffer `json:"offer,omitempty"`
	RelayAllowance  string               `json:"relay_allowance,omitempty"`
	PairingEnded    string               `json:"pairing_ended,omitempty"` // why the last pairing ended, in plain words (item 3dg)
	Replaces        bool                 `json:"replaces,omitempty"`      // a new pairing takes the phone's place (item 3cy)
	LAN             string               `json:"lan,omitempty"`           // fixed listener or Windows profile state
}

func (s *Server) brokerStatus(w http.ResponseWriter, r *http.Request) {
	url := strings.TrimSpace(s.ConfigSnapshot().Broker.URL)
	response := brokerStatusResponse{}
	host := s.brokerHost()
	if host == nil || url == "" {
		response.State = "not paired"
		writeJSON(w, http.StatusOK, response)
		return
	}
	response.Status = host.Status()
	response.Pocket = s.pocketSwitches(s.phone.Access.Peer())
	response.PocketClipboard = hostplatform.PocketClipboardAvailable()
	response.PocketLook = hostplatform.PocketScreenAvailable()
	if client, ok := host.(*BrokerClient); ok {
		response.Status = client.shownRoute(response.Status)
		response.RelayAllowance = client.relayAllowance()
		client.mu.Lock()
		if r.Header.Get("X-AgentB-Network") == "open" && client.lan.rules != nil {
			client.refreshLANLocked(true)
		}
		response.LAN = client.lan.state
		response.LANUpgrade = client.lan.rules != nil && client.lan.state == lanPublicNetwork
		client.mu.Unlock()
		response.Replaces = client.replacesPhone()
		response.PairingEnded = client.pairingEnded()
	}
	if offer, ok := host.PairingOffer(); ok && !pairedDeviceAuthenticated(r) {
		// while a code is LIVE the page gets the link as a QR code. It is
		// built here, for this response, and kept nowhere: (c) says the link is never
		// stored and never logged, and a value that exists only in one response body
		// cannot be either.
		w.Header().Set("Cache-Control", "no-store")
		if offer.Code != "" && offer.PairingID == "" {
			if link, image, err := pairingQR(offer.Code, host.IdentityKey(), offer.Scan); err == nil {
				offer.Link, offer.QR = link, image
			} else {
				response.PairingEnded = s.operationFailure("link", "Pair phone", "draw QR code", err)
			}
		}
		response.Offer = &offer
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) brokerAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		method(w)
		return
	}
	var body struct {
		Action  string `json:"action"`
		Peer    string `json:"peer,omitempty"`
		Pairing string `json:"pairing_id,omitempty"`
		Part    string `json:"part,omitempty"`
		Enabled *bool  `json:"enabled,omitempty"`
	}
	if !decode(w, r, &body) {
		return
	}
	host := s.brokerHost()
	if host == nil || strings.TrimSpace(s.ConfigSnapshot().Broker.URL) == "" {
		writeError(w, http.StatusBadRequest, "this build has no broker address, so a phone cannot be paired", "broker.url")
		return
	}
	switch body.Action {
	case "pocket-switch":
		if pairedDeviceAuthenticated(r) || !s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil || body.Enabled == nil {
			writeReply(w, problem(403, "local_settings_required"))
			return
		}
		writeReply(w, s.setPocketSwitch(body.Peer, body.Part, *body.Enabled))
	case "hide":
		if c, ok := host.(*BrokerClient); ok {
			c.hideCode()
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case "pair":
		offer, err := host.BeginPairing()
		if err != nil {
			writeError(w, http.StatusBadGateway, s.operationFailure("link", "Pair phone", "broker", err), "broker")
			return
		}
		writeJSON(w, http.StatusOK, offer)
	case "confirm":
		// The operator has compared the two fingerprints and says they match. That
		// judgement is his; this only carries it, for the offer his page showed.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "confirmed": host.ConfirmPairing(body.Pairing)})
	case "cancel":
		// the operator taking the square away, which is one of the two
		// things that end a pairing. It is the same control as Pair, which reads Cancel
		// while one is under way — not a new one.
		if err := host.CancelPairing(); err != nil {
			writeError(w, http.StatusBadRequest, s.operationFailure("link", "Cancel pairing", "broker", err), "broker")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "lan-allow", "lan-advice":
		if pairedDeviceAuthenticated(r) || !s.operatorRequestAvailable() || s.operatorOwnedRequest(r) != nil {
			writeReply(w, problem(403, "local_settings_required"))
			return
		}
		client, ok := host.(*BrokerClient)
		if !ok {
			writeError(w, http.StatusBadRequest, "the local network is not used by this build", "action")
			return
		}
		if body.Action == "lan-advice" {
			kind, err := client.claimLANAdvice()
			if err != nil {
				writeError(w, http.StatusInternalServerError, s.operationFailure("link", "Save local network choice", "broker", err), "broker")
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"advice": kind})
			return
		}
		if err := client.AllowLAN(); err != nil {
			writeError(w, http.StatusBadGateway, err.Error(), "broker")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "revoke":
		if err := host.RevokePairing(); err != nil {
			writeError(w, http.StatusBadGateway, s.operationFailure("link", "Remove phone", "broker", err), "broker")
			return
		}
		s.phone.Access.SetPeer("")
		s.clearPocketSwitches()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeError(w, http.StatusBadRequest, "unknown broker action "+strconv.Quote(body.Action), "action")
	}
}

// pairingQR renders the link as a PNG data URI. The encoder is rsc.io/qr: pure Go,
// BSD-3-Clause from the Go Authors, no network and no cgo in the package imported here.
// Medium correction, because this is read off a screen at arm's length rather than
// printed on a box.
func pairingQR(code string, identityKey []byte, scan ...*broker.ScanSecret) (string, string, error) {
	if len(identityKey) != 32 {
		return "", "", errors.New("the identity key is not 32 bytes")
	}
	link := broker.PairingLink(code, identityKey)
	if len(scan) > 0 && scan[0] != nil {
		link = scan[0].Link(code, identityKey)
	}
	encoded, err := qr.Encode(link, qr.M)
	if err != nil {
		return "", "", err
	}
	return link, "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.PNG()), nil
}
