package web

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
)

func TestDesktopJoinWaitsForBothMachinesAndRestoresPinnedTrust(t *testing.T) {
	const requestID = "00112233445566778899aabbccddeeff"
	now := time.Now()
	var roster broker.DesktopRoster
	var request desktopJoinRequest
	var answerNonce string
	var desk, rack *BrokerClient
	keys := func(client *BrokerClient) string { return hex.EncodeToString(client.identity.KeyID()) }
	brokerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encode := func(value any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + desktopRosterPath:
			self := keys(desk)
			if r.Header.Get("Authorization") == "Bearer rack" {
				self = keys(rack)
			}
			_, member := roster.Members()[self]
			encode(desktopDirectory{Roster: roster.ID(), Seq: roster.Sequence(), Head: roster.Head(), Member: member})
		case "POST " + desktopRosterPath:
			var input struct{ Entry string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			next, err := roster.Accept([]string{input.Entry})
			if err != nil {
				http.Error(w, "entry", http.StatusBadRequest)
				return
			}
			roster = next
			if roster.Sequence() > 1 {
				request = desktopJoinRequest{}
			}
			encode(map[string]bool{"accepted": true})
		case "GET " + desktopRosterPath + "/entries/0":
			encode(map[string][]string{"entries": roster.Entries()})
		case "POST " + desktopJoinsPath:
			_ = json.NewDecoder(r.Body).Decode(&request)
			request.ID, request.Name, request.Kind, request.Install = requestID, "Rack", "linux", broker.DesktopIdentity(rack.identity)
			encode(map[string]any{"id": requestID, "expires_in_s": 600})
		case "GET " + desktopJoinsPath:
			if request.ID == "" {
				encode(map[string][]desktopJoinRequest{"joins": {}})
			} else {
				encode(map[string][]desktopJoinRequest{"joins": {request}})
			}
		case "POST " + desktopJoinsPath + "/" + requestID + "/challenge":
			var input struct{ Nonce string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			request.By, answerNonce = keys(desk), input.Nonce
			encode(map[string]bool{"accepted": true})
		case "GET " + desktopJoinsPath + "/" + requestID:
			encode(map[string]string{"roster": roster.ID(), "by": request.By, "challenge": answerNonce})
		case "POST " + desktopJoinsPath + "/" + requestID + "/reveal":
			var input struct{ Nonce string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			// The newer client commits with the confirm word pinned; either recipe
			// that matches the stored commitment opens the reveal.
			if broker.DesktopJoinCommit(request.Install.KeyID, request.Control.KeyID, input.Nonce) != request.Commit &&
				broker.DesktopJoinCommitConfirm(request.Install.KeyID, request.Control.KeyID, input.Nonce) != request.Commit {
				http.Error(w, "commit", http.StatusBadRequest)
				return
			}
			request.Nonce = input.Nonce
			encode(map[string]bool{"accepted": true})
		case "POST " + desktopJoinsPath + "/" + requestID + "/confirm":
			encode(map[string]bool{"accepted": true})
		default:
			t.Errorf("unexpected account request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer brokerServer.Close()

	dirDesk, dirRack := t.TempDir(), t.TempDir()
	newMachine := func(root, token string) *BrokerClient {
		t.Helper()
		client, err := NewBrokerClient("ws"+strings.TrimPrefix(brokerServer.URL, "http")+"/v1/connect", root)
		if err != nil {
			t.Fatal(err)
		}
		client.account.session = accountSession{Token: token, Origin: client.account.base}
		client.account.plan.Store(&accountPlan{Plan: "paid"})
		return client
	}
	desk, rack = newMachine(dirDesk, "desk"), newMachine(dirRack, "rack")
	control := func(client *BrokerClient, action, id string) desktopView {
		t.Helper()
		client.account.Lock()
		defer client.account.Unlock()
		view, err := client.desktopControlLocked(context.Background(), desktopAction{Action: action, ID: id}, now)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	if initial := control(desk, "create", ""); initial.State != "ready" || len(initial.Machines) != 1 {
		t.Fatalf("first machine = %+v", initial)
	}
	if pending := control(rack, "start_join", ""); pending.Joining == nil || pending.Joining.Number != "" {
		t.Fatalf("pending join = %+v", pending)
	}
	control(desk, "challenge", requestID)
	newMachineCode := control(rack, "", "").Joining.Number
	originalMachine := control(desk, "", "")
	if len(originalMachine.Joins) != 1 || len(newMachineCode) != 6 || originalMachine.Joins[0].Number != newMachineCode {
		t.Fatalf("machine codes do not agree")
	}
	control(desk, "admit", requestID)
	if unconfirmed := control(rack, "", ""); unconfirmed.State == "ready" || rack.account.desktop.roster.ID() != "" {
		t.Fatal("the broker's admission alone pinned a roster")
	}
	rack = newMachine(dirRack, "rack")
	if joined := control(rack, "confirm_join", requestID); joined.State != "ready" || len(joined.Machines) != 2 {
		t.Fatalf("join after double confirmation = %+v", joined)
	}
	rack = newMachine(dirRack, "rack")
	if pinned := control(rack, "", ""); pinned.State != "ready" || rack.account.desktop.roster.ID() != roster.ID() {
		t.Fatalf("saved roster did not survive a restart")
	}
	desk.account.Lock()
	removed, err := desk.removeListedDesktopLocked(context.Background(), keys(rack))
	desk.account.Unlock()
	if err != nil || !removed || len(roster.Members()) != 1 {
		t.Fatalf("signed removal did not reach the account: %v", err)
	}
	if view := control(rack, "", ""); view.State == "ready" {
		t.Fatal("the removed machine was still shown as ready")
	}
}
