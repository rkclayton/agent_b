package web

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"harness/internal/broker"
)

type desktopMachine struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Online bool   `json:"online"`
}

type desktopJoinView struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Network   string `json:"network,omitempty"`
	Number    string `json:"number,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
	Checking  bool   `json:"checking,omitempty"`
}

type desktopView struct {
	Route    string            `json:"route,omitempty"`
	State    string            `json:"state"`
	Current  string            `json:"current,omitempty"`
	Network  string            `json:"network,omitempty"`
	Networks []desktopNetwork  `json:"networks,omitempty"`
	Machines []desktopMachine  `json:"machines"`
	Joins    []desktopJoinView `json:"joins,omitempty"`
	Joining  *desktopJoinView  `json:"joining,omitempty"`
	// JoinGone says once, in one line, that a machine check the account lost —
	// a restart between the two presses — is over; a new check is one press.
	JoinGone string `json:"join_gone,omitempty"`
}

type desktopAction struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Network string `json:"network"`
}

func (s *Server) desktopEndpoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, ok := s.brokerHost().(*BrokerClient)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "Account service unavailable.", "desktop")
		return
	}
	var input desktopAction
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if !decode(w, r, &input) {
			return
		}
	default:
		method(w)
		return
	}
	a := &c.account
	a.Lock()
	defer a.Unlock()
	if a.session.Token == "" {
		writeJSON(w, http.StatusOK, desktopView{State: "sign_in"})
		return
	}
	// Sign-in may be pending, in which case there is no available plan answer.
	// An account-pending install can compare the join number before joining
	// enables its Pro settings. This grants no link while the switch is off.
	pending := false
	if !c.paidPlan() && a.plan.Load() == nil {
		account, err := c.accountState(r.Context())
		if err != nil {
			writeError(w, http.StatusBadGateway, accountError(err), "desktop")
			return
		}
		pending = account.DeviceState == "pending"
		if !pending && !c.paidPlan() {
			writeJSON(w, http.StatusOK, desktopView{State: "pro_required"})
			return
		}
	} else if !c.paidPlan() {
		writeJSON(w, http.StatusOK, desktopView{State: "pro_required"})
		return
	}
	enabled := s.ConfigSnapshot().AgentNetwork.DesktopEnabled
	finishing := false
	if !enabled && !pending {
		if a.desktop.rosterStore != nil && a.desktop.rosterStore.Status().Stored {
			trust, err := c.desktopTrustLocked()
			if err == nil {
				finishing = trust.joining.ID != ""
			}
		}
		if !finishing {
			writeJSON(w, http.StatusOK, desktopView{State: "off"})
			return
		}
	}
	if finishing && input.Action == "start_join" {
		writeError(w, http.StatusForbidden, "Finish the machine check already in progress.", "desktop")
		return
	}
	if pending || finishing {
		switch input.Action {
		case "", "start_join", "confirm_join", "cancel_join":
		default:
			writeError(w, http.StatusForbidden, "This install still needs approval.", "desktop")
			return
		}
	}

	view, err := c.desktopControlLocked(r.Context(), input, time.Now())
	if err != nil {
		writeError(w, http.StatusConflict, desktopError(err), "desktop")
		return
	}
	if !enabled && !pending {
		view.Machines, view.Joins = nil, nil
		if view.Joining == nil {
			view.State = "off"
		} else {
			view.State = "join"
		}
	}
	writeJSON(w, http.StatusOK, view)
}

func desktopError(err error) string {
	var problem accountProblem
	if errors.As(err, &problem) {
		switch problem.Code {
		case "device_pending":
			return "Approve this install on your account first."
		case "join_missing", "join_taken":
			return "This join request has ended. Start a new one on the other machine."
		case "join_ended":
			return "That machine check was ended on the other machine."
		case "approver_gone":
			return "The machine that was to admit this one is gone. Start a new machine check."
		case "roster_moved":
			return "The machine list changed. Open the list again."
		case "name_taken":
			return "Another machine uses that name."
		case "networks_full":
			return "This account already holds eight networks."
		case "pro_required":
			return "Opening machines is part of AgentB Pro."
		case "not_in_roster":
			return "Join the machine list from an existing machine."
		default:
			return accountError(err)
		}
	}
	return err.Error()
}

func (c *BrokerClient) desktopControlLocked(ctx context.Context, input desktopAction, now time.Time) (desktopView, error) {
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil {
		return desktopView{}, err
	}
	trust, err := c.desktopTrustLocked()
	if err != nil {
		return desktopView{}, err
	}
	own := hex.EncodeToString(c.identity.KeyID())
	current := desktopView{Current: own, Machines: []desktopMachine{}}
	if trust.forked {
		return current, broker.ErrDesktopRosterFork
	}
	if input.Action == "confirm_join" {
		if input.ID != trust.joining.ID {
			return current, accountProblem{"join_missing"}
		}
		if err := c.confirmDesktopJoinLocked(ctx, trust, now); err != nil {
			return current, err
		}
		input.Action = ""
	}
	number, err := c.readDesktopJoinLocked(ctx, trust, directory, now)
	// A machine check the account lost is said once on this page, whether the
	// flag was set before this call or by the read just now.
	if trust.joinGone {
		current.JoinGone = desktopError(accountProblem{"join_missing"})
	}
	if err != nil && input.Action != "start_join" && input.Action != "cancel_join" {
		return current, err
	}
	_, known := trust.roster.Members()[own]
	member := c.paidPlan() && directory.Member && known && directory.Roster == trust.roster.ID()
	if member {
		if err := c.refreshDesktopTrustLocked(ctx, trust, directory); err != nil {
			return current, err
		}
	}
	// Every network the account holds, and the one this install is on. An older
	// account service sends no networks: the choice then never appears.
	current.Networks = directory.Networks
	if member {
		current.Network = desktopCurrentNetworkName(directory, trust.roster.ID())
	}
	switch input.Action {
	case "":
	case "create":
		if !c.paidPlan() {
			return current, accountProblem{"pro_required"}
		}
		if err := c.createDesktopRosterLocked(ctx, trust, directory, strings.TrimSpace(input.Name), "", now); err != nil {
			return current, err
		}
	case "start_join":
		if err := c.startDesktopJoinLocked(ctx, trust, directory, now, input.Network); err != nil {
			return current, err
		}
	case "move":
		if !member {
			return current, accountProblem{"not_in_roster"}
		}
		network := strings.TrimSpace(input.Network)
		target, ok := desktopNetworkNamed(directory, network)
		if !ok || target.ID == "" || target.ID == trust.roster.ID() {
			return current, errors.New("Choose another network of this account.")
		}
		if err := c.moveDesktopLocked(ctx, trust, network, now); err != nil {
			return current, err
		}
	case "new_network":
		if !member {
			return current, accountProblem{"not_in_roster"}
		}
		if len(directory.Networks) == 0 {
			return current, errors.New("This account service does not carry named networks.")
		}
		network := strings.TrimSpace(input.Network)
		if !desktopNetworkNameOK(network) {
			return current, errors.New("Type a network name of 1 to 40 characters.")
		}
		if _, taken := desktopNetworkNamed(directory, network); taken {
			return current, errors.New("That network name is already in use.")
		}
		if err := c.startDesktopNewNetworkLocked(ctx, trust, directory, network, now); err != nil {
			return current, err
		}
	case "cancel_join":
		if err := c.cancelDesktopJoinLocked(ctx, trust, input.ID); err != nil {
			return current, err
		}
	case "challenge", "admit":
		if !member {
			return current, accountProblem{"not_in_roster"}
		}
		if input.Action == "challenge" {
			err = c.challengeDesktopJoinLocked(ctx, trust, input.ID, now)
		} else {
			err = c.admitDesktopJoinLocked(ctx, trust, input.ID, now)
		}
		if err != nil {
			return current, err
		}
	default:
		return current, errors.New("Unknown machine action.")
	}
	if input.Action != "" {
		// An action of this install's own takes the gone notice off the page.
		trust.joinGone = false
		return c.desktopControlLocked(ctx, desktopAction{}, now)
	}
	if !member {
		current.State = "join"
		if known && directory.Member && directory.Roster == trust.roster.ID() && !c.paidPlan() {
			// A pending install has just pinned its admission. The normal
			// account refresh supplies its now-approved plan.
			current.State = "off"
		}
		// The newer account service leaves a non-member's list empty and names every
		// network instead; only an account with no list at all is offered a create.
		if directory.Roster == "" && len(directory.Networks) == 0 && c.paidPlan() {
			current.State = "create"
		}
		if attempt := trust.joining; attempt.ID != "" && now.Before(attempt.Expires) {
			current.Joining = &desktopJoinView{ID: attempt.ID, Number: number, Confirmed: attempt.Confirmed, Network: attempt.Network}
		}
		return current, nil
	}
	current.State = "ready"
	if d := c.account.links.window; d != nil && d.allowed() {
		d.mu.Lock()
		current.Route = d.route
		d.mu.Unlock()
	}
	for id, machine := range trust.roster.Members() {
		if machine.Phone() {
			continue
		}
		online := false
		for _, present := range directory.Installs {
			if present.Key == id && present.Control == machine.Control.KeyID {
				online = present.Online
				break
			}
		}
		current.Machines = append(current.Machines, desktopMachine{ID: id, Name: machine.Name, Kind: machine.Kind, Online: online})
	}
	slices.SortFunc(current.Machines, func(a, b desktopMachine) int { return strings.Compare(a.Name, b.Name) })
	// A held admission lands when the hold lifts: the candidate is on the list by
	// now, so the waiting check is over and its row leaves the page.
	if trust.approving.ID != "" {
		if _, listed := trust.roster.Members()[trust.candidate.Install.KeyID]; listed {
			clearDesktopApproval(trust)
		}
	}
	requests, err := c.pendingDesktopJoinsLocked(ctx)
	if err != nil {
		return current, err
	}
	// D1: a member with an open window sends its challenge by itself when a
	// request comes, so both ends show the number with no press before it. The
	// first member to answer has it; anyone else's try is simply skipped.
	if input.Action == "" && (trust.approving.ID == "" || !now.Before(trust.approving.Expires)) {
		c.mu.Lock()
		server := c.server
		c.mu.Unlock()
		if server != nil && server.ConfigSnapshot().AgentNetwork.DesktopEnabled {
			for _, request := range requests {
				if request.By != "" || request.Ended != "" {
					continue
				}
				if c.challengeDesktopJoinLocked(ctx, trust, request.ID, now) == nil {
					return c.desktopControlLocked(ctx, desktopAction{}, now)
				}
				break
			}
		}
	}
	// A join this install approved that the account no longer lists is gone —
	// a restart between the two presses loses it. Clear it and say so once;
	// a new check is one press.
	if trust.approving.ID != "" {
		found := false
		for _, request := range requests {
			if request.ID == trust.approving.ID {
				found = true
				break
			}
		}
		if !found {
			clearDesktopApproval(trust)
			trust.joinGone = true
			current.JoinGone = desktopError(accountProblem{"join_missing"})
		}
	}
	code, _ := c.approvedDesktopJoinCodeLocked(trust, requests, now)
	by := hex.EncodeToString(c.identity.KeyID())
	for _, request := range requests {
		if request.Ended != "" || request.By != "" && request.ID != trust.approving.ID {
			continue
		}
		join := desktopJoinView{ID: request.ID, Name: request.Name}
		for _, network := range directory.Networks {
			if network.ID == request.Roster {
				join.Network = network.Name
				break
			}
		}
		if request.ID == trust.approving.ID {
			join.Number = code
			join.Checking = true
			// The member checks the joiner's confirmation itself, against the
			// joiner's own install key; the account's word alone proves nothing.
			join.Confirmed = desktopJoinConfirmed(request, by)
		}
		current.Joins = append(current.Joins, join)
	}
	return current, nil
}
