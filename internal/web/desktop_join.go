package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"harness/internal/broker"
)

const desktopJoinsPath = desktopRosterPath + "/joins"

type desktopJoinAttempt struct {
	ID        string    `json:"id"`
	Nonce     string    `json:"nonce"`
	Expires   time.Time `json:"expires"`
	Roster    string    `json:"roster,omitempty"`
	Network   string    `json:"network,omitempty"`
	Approver  string    `json:"approver,omitempty"`
	Challenge string    `json:"challenge,omitempty"`
	Revealed  bool      `json:"revealed,omitempty"`
	Confirms  bool      `json:"confirms,omitempty"`
	Confirmed bool      `json:"confirmed,omitempty"`
}

type desktopJoinRequest struct {
	broker.DesktopMember
	ID        string `json:"id"`
	Commit    string `json:"commit"`
	Confirms  bool   `json:"confirms"`
	By        string `json:"by"`
	Challenge string `json:"challenge"`
	Nonce     string `json:"nonce"`
	Confirm   string `json:"confirm,omitempty"`
	Ended     string `json:"ended,omitempty"`
	Roster    string `json:"roster"`
}

func validDesktopKeyID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func desktopNonce() (string, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(nonce[:]), nil
}

func (c *BrokerClient) startDesktopJoinLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory, now time.Time, network string) error {
	// An older account service answers a non-member with Default's list id; the
	// newer one leaves that empty and names every network instead. Either way
	// there must be something to join, and a member is already on a network.
	if directory.Member || trust.forked || (directory.Roster == "" && len(directory.Networks) == 0) {
		return broker.ErrDesktopRosterMoved
	}
	network = strings.TrimSpace(network)
	if _, known := desktopNetworkNamed(directory, network); network != "" && !known {
		return errors.New("That network is not on this account.")
	}
	nonce, err := desktopNonce()
	if err != nil {
		return err
	}
	kind, name := accountInstallIdentity()
	member := broker.NewDesktopMember(c.identity, trust.control, name, kind)
	var answer struct {
		ID      string `json:"id"`
		Expires int    `json:"expires_in_s"`
	}
	// This install confirms too: the commit pins that promise, and the account
	// holds any admission until the joiner's confirmation lands as well. A person
	// compares the number on both ends; neither end confirms by itself.
	err = c.accountRequest(ctx, http.MethodPost, desktopJoinsPath, struct {
		Control      broker.DesktopPublicIdentity `json:"control"`
		InstallProof string                       `json:"install_proof"`
		ControlProof string                       `json:"control_proof"`
		Commit       string                       `json:"commit"`
		Confirm      bool                         `json:"confirm"`
		Network      string                       `json:"network,omitempty"`
	}{member.Control, member.InstallProof, member.ControlProof, broker.DesktopJoinCommitConfirm(member.Install.KeyID, member.Control.KeyID, nonce), true, network}, &answer, true)
	if err != nil {
		return err
	}
	if !validDesktopKeyID(answer.ID) || answer.Expires <= 0 || answer.Expires > 600 {
		return broker.ErrDesktopRosterEntry
	}
	// Once per sign-in: the automatic ask happens a single time for this session;
	// "Not now" ends it until a person starts another check on the page. Only a
	// digest of the session is kept here, never the session itself.
	trust.autoJoinFor = desktopSessionDigest(c.account.session.Token)
	return c.saveDesktopJoinLocked(trust, desktopJoinAttempt{ID: answer.ID, Nonce: nonce, Expires: now.Add(time.Duration(answer.Expires) * time.Second), Network: network, Confirms: true})
}

// desktopJoinRosterOK answers whether the list a join answer names is one this
// install could be joining: the directory's own list where the account sends one,
// and otherwise the network the join asked for, looked up in the account's
// networks table. A Default join on an account that leaves a non-member's list
// empty resolves the same way.
func desktopJoinRosterOK(directory desktopDirectory, attempt desktopJoinAttempt, rosterID string) bool {
	if directory.Roster != "" {
		return rosterID == directory.Roster
	}
	name := attempt.Network
	if name == "" {
		name = "Default"
	}
	network, ok := desktopNetworkNamed(directory, name)
	return ok && network.ID != "" && network.ID == rosterID
}

// desktopJoinEnded answers the account's fixed words for a join that ended:
// every step of it answers join_ended or approver_gone until it expires.
func desktopJoinEnded(err error) (string, bool) {
	var problem accountProblem
	if errors.As(err, &problem) && (problem.Code == "join_ended" || problem.Code == "approver_gone") {
		return problem.Code, true
	}
	return "", false
}

// desktopJoinEndedLocked clears the local attempt when the account answers an
// ended join and passes the fixed word on, so the page says which step ended.
func (c *BrokerClient) desktopJoinEndedLocked(trust *desktopTrust, err error) error {
	if _, ended := desktopJoinEnded(err); ended {
		_ = c.saveDesktopJoinLocked(trust, desktopJoinAttempt{})
	}
	return err
}

// clearDesktopApproval ends this install's side of a machine check: the
// approval, the candidate it names, the commit it checked and any admission
// held for that join.
func clearDesktopApproval(trust *desktopTrust) {
	trust.approving, trust.candidate, trust.commit, trust.held = desktopJoinAttempt{}, broker.DesktopMember{}, "", ""
}

// desktopJoinMissingErr answers whether the account says this join is not
// there any more: lost by a restart, or its ten minutes over.
func desktopJoinMissingErr(err error) bool {
	var problem accountProblem
	return errors.As(err, &problem) && problem.Code == "join_missing"
}

// desktopJoinGoneLocked clears a join the account has lost and marks it said
// once on the page: the person is told in one line, and a new check is one
// press. The notice stands until an action of this install's own takes it off.
func (c *BrokerClient) desktopJoinGoneLocked(trust *desktopTrust) error {
	clearDesktopApproval(trust)
	trust.joinGone = true
	if trust.joining.ID != "" {
		return c.saveDesktopJoinLocked(trust, desktopJoinAttempt{})
	}
	return nil
}

func (c *BrokerClient) readDesktopJoinLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory, now time.Time) (string, error) {
	attempt := trust.joining
	if attempt.ID == "" || trust.forked {
		return "", nil
	}
	if directory.Member && attempt.Confirmed {
		// The broker deletes the join row after admitting the device. We retain
		// the confirmation so a lost response or restart can finish admission.
		if directory.Roster != attempt.Roster {
			return "", broker.ErrDesktopRosterMoved
		}
		candidate, err := c.readDesktopExtension(ctx, broker.DesktopRoster{}, directory)
		if err != nil {
			return "", err
		}
		accepted, err := broker.AcceptDesktopAdmission(candidate.Entries(), attempt.Roster, attempt.Approver,
			broker.DesktopIdentity(c.identity), broker.DesktopIdentity(trust.control))
		if err != nil {
			return "", err
		}
		if err := c.saveDesktopTrustLocked(trust, accepted, false); err != nil {
			return "", err
		}
		return "", c.saveDesktopJoinLocked(trust, desktopJoinAttempt{})
	}
	if !now.Before(attempt.Expires) {
		return "", nil
	}
	if !attempt.Revealed {
		var answer struct {
			Roster    string `json:"roster"`
			By        string `json:"by"`
			Challenge string `json:"challenge"`
		}
		path := desktopJoinsPath + "/" + attempt.ID
		if err := c.accountRequest(ctx, http.MethodGet, path, nil, &answer, true); err != nil {
			if _, ended := desktopJoinEnded(err); ended {
				return "", c.desktopJoinEndedLocked(trust, err)
			}
			if desktopJoinMissingErr(err) {
				// The join is gone: clear it, say so once, a new check one press.
				if err := c.desktopJoinGoneLocked(trust); err != nil {
					return "", err
				}
			}
			return "", err
		}
		if answer.Challenge == "" {
			return "", nil
		}
		if !desktopJoinRosterOK(directory, attempt, answer.Roster) || !validDesktopKeyID(answer.By) || !broker.ValidDesktopNonce(answer.Challenge) {
			return "", broker.ErrDesktopRosterEntry
		}
		// Preserve the exact challenge across a retry of the reveal.
		if attempt.Challenge != "" && (attempt.Challenge != answer.Challenge || attempt.Approver != answer.By || attempt.Roster != answer.Roster) {
			return "", broker.ErrDesktopRosterEntry
		}
		attempt.Roster, attempt.Approver, attempt.Challenge = answer.Roster, answer.By, answer.Challenge
		if err := c.saveDesktopJoinLocked(trust, attempt); err != nil {
			return "", err
		}
		err := c.accountRequest(ctx, http.MethodPost, path+"/reveal", map[string]string{"nonce": attempt.Nonce}, nil, true)
		if _, ended := desktopJoinEnded(err); ended {
			return "", c.desktopJoinEndedLocked(trust, err)
		}
		var refusal accountProblem
		if err != nil && (!errors.As(err, &refusal) || refusal.Code != "join_taken") {
			return "", err
		}
		attempt.Revealed = true
		if err := c.saveDesktopJoinLocked(trust, attempt); err != nil {
			return "", err
		}
	}
	if !directory.Member {
		// After the reveal this install makes no further contact, so a join the
		// account lost — a restart between the two presses — would wait forever.
		// One read per refresh checks the join is still there; when it is gone
		// the attempt clears and the page says so in one line.
		var probe struct {
			Roster string `json:"roster"`
		}
		if err := c.accountRequest(ctx, http.MethodGet, desktopJoinsPath+"/"+attempt.ID, nil, &probe, true); err != nil {
			if _, ended := desktopJoinEnded(err); ended {
				return "", c.desktopJoinEndedLocked(trust, err)
			}
			if desktopJoinMissingErr(err) {
				if err := c.desktopJoinGoneLocked(trust); err != nil {
					return "", err
				}
				return "", nil
			}
			return "", err
		}
	}
	if !desktopJoinRosterOK(directory, attempt, attempt.Roster) {
		return "", broker.ErrDesktopRosterMoved
	}
	return broker.DesktopJoinNumber(attempt.Roster, attempt.Approver, hex.EncodeToString(c.identity.KeyID()),
		hex.EncodeToString(trust.control.KeyID()), attempt.Challenge, attempt.Nonce), nil
}

// confirmDesktopJoinLocked is the joiner's press: it signs the transcript both
// ends compared under the check number and posts it. The account verifies the
// signature against this install's own key; nothing confirms by itself.
func (c *BrokerClient) confirmDesktopJoinLocked(ctx context.Context, trust *desktopTrust, now time.Time) error {
	attempt := trust.joining
	if attempt.ID == "" || !attempt.Revealed || !now.Before(attempt.Expires) || trust.forked {
		return errors.New("There is no machine check number to confirm.")
	}
	sum := broker.DesktopJoinConfirmSum(attempt.ID, attempt.Roster, hex.EncodeToString(c.identity.KeyID()),
		hex.EncodeToString(trust.control.KeyID()), attempt.Approver, attempt.Challenge, attempt.Nonce)
	err := c.accountRequest(ctx, http.MethodPost, desktopJoinsPath+"/"+attempt.ID+"/confirm",
		map[string]string{"confirm": broker.DesktopJoinConfirm(c.identity, sum)}, nil, true)
	var problem accountProblem
	if errors.As(err, &problem) && problem.Code == "join_taken" {
		// A confirmation is answered once; a retry of a lost answer lands here.
		err = nil
	}
	if _, ended := desktopJoinEnded(err); ended {
		return c.desktopJoinEndedLocked(trust, err)
	}
	if desktopJoinMissingErr(err) {
		// The join is gone — a restart between the two presses. Clear it and
		// say so once; a new check is one press.
		if goneErr := c.desktopJoinGoneLocked(trust); goneErr != nil {
			return goneErr
		}
	}
	if err != nil {
		return err
	}
	attempt.Confirmed = true
	return c.saveDesktopJoinLocked(trust, attempt)
}

func (c *BrokerClient) pendingDesktopJoinsLocked(ctx context.Context) ([]desktopJoinRequest, error) {
	var answer struct {
		Joins []desktopJoinRequest `json:"joins"`
	}
	if err := c.accountRequest(ctx, http.MethodGet, desktopJoinsPath, nil, &answer, true); err != nil {
		return nil, err
	}
	if len(answer.Joins) > 8 {
		return nil, broker.ErrDesktopRosterEntry
	}
	for _, join := range answer.Joins {
		if !validDesktopKeyID(join.ID) || join.Phone() || !join.DesktopMember.Valid() ||
			len(join.Commit) != 64 || strings.Trim(join.Commit, "0123456789abcdef") != "" {
			return nil, broker.ErrDesktopRosterEntry
		}
	}
	return answer.Joins, nil
}

func (c *BrokerClient) challengeDesktopJoinLocked(ctx context.Context, trust *desktopTrust, id string, now time.Time) error {
	if !validDesktopKeyID(id) || trust.roster.ID() == "" || trust.forked {
		return broker.ErrDesktopRosterEntry
	}
	requests, err := c.pendingDesktopJoinsLocked(ctx)
	if err != nil {
		return err
	}
	for _, request := range requests {
		if request.ID != id || request.By != "" {
			continue
		}
		nonce, err := desktopNonce()
		if err != nil {
			return err
		}
		if err := c.accountRequest(ctx, http.MethodPost, desktopJoinsPath+"/"+id+"/challenge", map[string]string{"nonce": nonce}, nil, true); err != nil {
			return err
		}
		trust.approving = desktopJoinAttempt{ID: id, Nonce: nonce, Roster: trust.roster.ID(), Expires: now.Add(10 * time.Minute)}
		trust.candidate = request.DesktopMember
		trust.commit = request.Commit
		trust.held = ""
		return nil
	}
	return accountProblem{"join_missing"}
}

func (c *BrokerClient) approvedDesktopJoinCodeLocked(trust *desktopTrust, requests []desktopJoinRequest, now time.Time) (string, broker.DesktopMember) {
	approval := trust.approving
	if approval.ID == "" || !now.Before(approval.Expires) || approval.Roster != trust.roster.ID() || trust.forked {
		return "", broker.DesktopMember{}
	}
	by := hex.EncodeToString(c.identity.KeyID())
	for _, request := range requests {
		if request.ID != approval.ID || request.By != by || request.DesktopMember != trust.candidate || request.Commit != trust.commit ||
			!broker.ValidDesktopNonce(request.Nonce) {
			continue
		}
		// The truth about a confirming joiner is recovered from the commit and
		// the nonce by checking both recipes; a stripped field proves nothing.
		commit := broker.DesktopJoinCommit(request.Install.KeyID, request.Control.KeyID, request.Nonce) == request.Commit ||
			broker.DesktopJoinCommitConfirm(request.Install.KeyID, request.Control.KeyID, request.Nonce) == request.Commit
		if !commit {
			continue
		}
		return broker.DesktopJoinNumber(approval.Roster, by, request.Install.KeyID, request.Control.KeyID, approval.Nonce, request.Nonce), request.DesktopMember
	}
	return "", broker.DesktopMember{}
}

// desktopJoinConfirmed is the member's own check of the joiner's confirmation:
// the signature is verified against the joiner's install key from the join view,
// so a server cannot make one up. It is no confirmation until both ends pressed.
func desktopJoinConfirmed(request desktopJoinRequest, approver string) bool {
	if request.Confirm == "" || !broker.ValidDesktopNonce(request.Nonce) || !broker.ValidDesktopNonce(request.Challenge) {
		return false
	}
	sum := broker.DesktopJoinConfirmSum(request.ID, request.Roster, request.Install.KeyID, request.Control.KeyID, approver, request.Challenge, request.Nonce)
	return broker.DesktopJoinConfirmVerified(request.DesktopMember, sum, request.Confirm)
}

func (c *BrokerClient) admitDesktopJoinLocked(ctx context.Context, trust *desktopTrust, id string, now time.Time) error {
	if id != trust.approving.ID {
		return accountProblem{"join_missing"}
	}
	requests, err := c.pendingDesktopJoinsLocked(ctx)
	if err != nil {
		return err
	}
	code, member := c.approvedDesktopJoinCodeLocked(trust, requests, now)
	if code == "" {
		return errors.New("The other machine has not shown a check number.")
	}
	sealed, err := trust.roster.Sign(c.identity, broker.DesktopEntry{Type: "admit", Member: &member}, now)
	if err != nil {
		return err
	}
	// A confirming join whose other press has not landed is held, not counted:
	// the signed admission stays here until the hold lifts, and nothing is
	// saved as a member before that.
	var held struct {
		Held bool `json:"held"`
	}
	if err := c.accountRequest(ctx, http.MethodPost, desktopRosterPath, struct {
		Entry string `json:"entry"`
	}{sealed}, &held, true); err != nil {
		var problem accountProblem
		_, ended := desktopJoinEnded(err)
		switch {
		case ended:
			clearDesktopApproval(trust)
		case errors.As(err, &problem) && problem.Code == "join_taken" && trust.held == id:
			// A second press while the admission is held counts as the first:
			// the hold is already there, and the card stays as it is. join_taken
			// from another member's answer keeps its message.
			return nil
		case desktopJoinMissingErr(err):
			// The join is gone — a restart between the two presses loses it.
			// Say so once and clear, so a new check is one press.
			if err := c.desktopJoinGoneLocked(trust); err != nil {
				return err
			}
		}
		return err
	}
	if held.Held {
		trust.held = id
		return nil
	}
	clearDesktopApproval(trust)
	next, err := trust.roster.Accept([]string{sealed})
	if err != nil {
		return err
	}
	return c.saveDesktopTrustLocked(trust, next, false)
}

func (c *BrokerClient) cancelDesktopJoinLocked(ctx context.Context, trust *desktopTrust, id string) error {
	if !validDesktopKeyID(id) || id != trust.joining.ID && id != trust.approving.ID {
		return accountProblem{"join_missing"}
	}
	joining := id == trust.joining.ID
	why := "refused"
	if joining {
		// The joiner's "Not now": it ends the check, and the automatic ask stays
		// ended until a person starts another one on the page.
		why = "not_now"
		if err := c.saveDesktopJoinLocked(trust, desktopJoinAttempt{}); err != nil {
			return err
		}
	} else {
		clearDesktopApproval(trust)
	}
	err := c.accountRequest(ctx, http.MethodPost, desktopJoinsPath+"/"+id+"/refuse", map[string]string{"why": why}, nil, true)
	if _, ended := desktopJoinEnded(err); ended {
		return nil // it had already ended; the local state is cleared either way
	}
	return err
}
