package web

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
)

// The stand-in account service for the machine-check cases, answering as
// docs/desktop-link-v1.md "Join confirmation" says. Named judgments, all of
// them named in the report: the held admission and the join live in this
// server's memory only; restart() loses both and keeps the roster; a second
// admit for a join with a held admission is join_taken; an admit whose join
// is gone counts as any other admission (the document's own words for after a
// restart); every step on a join that is not there answers join_missing.

type standInJoin struct {
	id         string
	member     broker.DesktopMember
	commit     string
	confirms   bool
	by         string // the member's install key id that has the request
	nonceA     string
	nonceN     string
	revealed   bool
	confirmSig string
	heldAdmit  string // the sealed admission held for this join; "" when none
}

type joinStandIn struct {
	server              *httptest.Server
	roster              broker.DesktopRoster
	joins               map[string]*standInJoin
	next                int
	deskKey, rackKey    string
	rackIdent           broker.Identity
	rackControlIdentity broker.Identity
}

func newJoinStandIn(t *testing.T) *joinStandIn {
	t.Helper()
	s := &joinStandIn{joins: map[string]*standInJoin{}}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encode := func(value any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
		refuse := func(status int, word string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": word})
		}
		caller := s.deskKey
		if r.Header.Get("Authorization") == "Bearer rack" {
			caller = s.rackKey
		}
		// The path after the joins root: "" for the list, one id with an
		// optional step of its own.
		id, step := "", ""
		if rest := strings.TrimPrefix(r.URL.Path, desktopJoinsPath); strings.HasPrefix(rest, "/") {
			trimmed := strings.TrimPrefix(rest, "/")
			if cut := strings.Index(trimmed, "/"); cut >= 0 {
				id, step = trimmed[:cut], trimmed[cut:]
			} else {
				id = trimmed
			}
		}
		join := s.joins[id]
		switch r.Method + " " + r.URL.Path {
		case "GET " + desktopRosterPath:
			_, member := s.roster.Members()[caller]
			encode(desktopDirectory{Roster: s.roster.ID(), Seq: s.roster.Sequence(), Head: s.roster.Head(), Member: member})
		case "POST " + desktopRosterPath:
			var input struct{ Entry string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			s.postEntry(w, encode, refuse, input.Entry)
		case "GET " + desktopRosterPath + "/entries/0":
			encode(map[string][]string{"entries": s.roster.Entries()})
		case "POST " + desktopJoinsPath:
			s.next++
			id := fmt.Sprintf("%032x", s.next)
			member := broker.NewDesktopMember(s.rackIdent, s.rackControlIdentity, "Rack", "linux")
			s.joins[id] = &standInJoin{id: id, member: member, confirms: true}
			var input struct{ Commit string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			s.joins[id].commit = input.Commit
			encode(map[string]any{"id": id, "expires_in_s": 600})
		case "GET " + desktopJoinsPath:
			list := []desktopJoinRequest{}
			for _, candidate := range s.joins {
				list = append(list, s.view(candidate))
			}
			encode(map[string][]desktopJoinRequest{"joins": list})
		default:
			if join == nil {
				refuse(http.StatusNotFound, "join_missing")
				return
			}
			switch step {
			case "/challenge":
				var input struct{ Nonce string }
				_ = json.NewDecoder(r.Body).Decode(&input)
				if join.by != "" {
					refuse(http.StatusConflict, "join_taken")
					return
				}
				join.by, join.nonceA = caller, input.Nonce
				encode(map[string]bool{"accepted": true})
			case "":
				encode(map[string]string{"roster": s.roster.ID(), "by": join.by, "challenge": join.nonceA})
			case "/reveal":
				var input struct{ Nonce string }
				_ = json.NewDecoder(r.Body).Decode(&input)
				if !standInCommitMatches(join, input.Nonce) {
					refuse(http.StatusConflict, "invalid_payload")
					return
				}
				join.nonceN, join.revealed = input.Nonce, true
				if broker.DesktopJoinCommitConfirm(join.member.Install.KeyID, join.member.Control.KeyID, input.Nonce) == join.commit {
					join.confirms = true
				}
				encode(map[string]bool{"accepted": true})
			case "/confirm":
				var input struct{ Confirm string }
				_ = json.NewDecoder(r.Body).Decode(&input)
				if !join.revealed || join.nonceA == "" || join.nonceN == "" {
					refuse(http.StatusConflict, "invalid_payload")
					return
				}
				sum := broker.DesktopJoinConfirmSum(join.id, s.roster.ID(), join.member.Install.KeyID, join.member.Control.KeyID, join.by, join.nonceA, join.nonceN)
				if !broker.DesktopJoinConfirmVerified(broker.DesktopMember{Install: join.member.Install, Control: join.member.Control}, sum, input.Confirm) {
					refuse(http.StatusConflict, "invalid_payload")
					return
				}
				if join.confirmSig != "" {
					refuse(http.StatusConflict, "join_taken")
					return
				}
				join.confirmSig = input.Confirm
				encode(map[string]bool{"accepted": true})
			case "/refuse":
				delete(s.joins, join.id)
				encode(map[string]bool{"accepted": true})
			default:
				refuse(http.StatusNotFound, "join_missing")
			}
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

// restart loses what the document says lives in the server's memory: the
// joins with their held admissions and confirmations. The roster stands.
func (s *joinStandIn) restart() { s.joins = map[string]*standInJoin{} }

func (s *joinStandIn) view(join *standInJoin) desktopJoinRequest {
	return desktopJoinRequest{
		DesktopMember: join.member,
		ID:            join.id,
		Commit:        join.commit,
		Confirms:      join.confirms,
		By:            join.by,
		Challenge:     join.nonceA,
		Nonce:         join.nonceN,
		Confirm:       join.confirmSig,
		Roster:        s.roster.ID(),
	}
}

func (s *joinStandIn) postEntry(w http.ResponseWriter, encode func(any), refuse func(int, string), sealed string) {
	key, ok := standInAdmitMember(sealed)
	if ok {
		for _, candidate := range s.joins {
			if candidate.member.Install.KeyID != key {
				continue
			}
			if candidate.heldAdmit != "" {
				refuse(http.StatusConflict, "join_taken") // one held admission per join
				return
			}
			if candidate.confirmSig == "" {
				// Held, not counted: 202 {"held":true}, in no seq.
				candidate.heldAdmit = sealed
				w.WriteHeader(http.StatusAccepted)
				encode(map[string]bool{"held": true})
				return
			}
			// The confirmation is held, so the entry joins the list now.
			if !s.appendEntry(sealed) {
				refuse(http.StatusConflict, "invalid_entry")
				return
			}
			delete(s.joins, candidate.id)
			encode(map[string]bool{"accepted": true})
			return
		}
	}
	// No join of this install is known: the document's words for after a
	// restart — "it counts then as any other admission".
	if !s.appendEntry(sealed) {
		refuse(http.StatusConflict, "invalid_entry")
		return
	}
	encode(map[string]bool{"accepted": true})
}

func (s *joinStandIn) appendEntry(sealed string) bool {
	next, err := s.roster.Accept([]string{sealed})
	if err != nil {
		return false
	}
	s.roster = next
	return true
}

// standInAdmitMember reads the install key an admit entry names, without
// verifying the signature: the stand-in is a test double, not the account.
func standInAdmitMember(sealed string) (string, bool) {
	body, _, found := strings.Cut(sealed, ".")
	raw, err := base64.RawURLEncoding.Strict().DecodeString(body)
	if !found || err != nil {
		return "", false
	}
	var entry struct {
		Type   string                `json:"type"`
		Member *broker.DesktopMember `json:"member"`
	}
	if json.Unmarshal(raw, &entry) != nil || entry.Type != "admit" || entry.Member == nil {
		return "", false
	}
	return entry.Member.Install.KeyID, true
}

func standInCommitMatches(join *standInJoin, nonce string) bool {
	return broker.DesktopJoinCommit(join.member.Install.KeyID, join.member.Control.KeyID, nonce) == join.commit ||
		broker.DesktopJoinCommitConfirm(join.member.Install.KeyID, join.member.Control.KeyID, nonce) == join.commit
}

// newJoinMachines builds the two installs over the stand-in: desk holds the
// list, rack asks to join. Both carry a paid plan and their session token,
// which is how the stand-in tells them apart.
func newJoinMachines(t *testing.T, s *joinStandIn) (desk, rack *BrokerClient) {
	t.Helper()
	newMachine := func(root, token string) *BrokerClient {
		t.Helper()
		client, err := NewBrokerClient("ws"+strings.TrimPrefix(s.server.URL, "http")+"/v1/connect", root)
		if err != nil {
			t.Fatal(err)
		}
		client.account.session = accountSession{Token: token, Origin: client.account.base}
		client.account.plan.Store(&accountPlan{Plan: "paid"})
		return client
	}
	desk = newMachine(t.TempDir(), "desk")
	rack = newMachine(t.TempDir(), "rack")
	s.deskKey = hex.EncodeToString(desk.identity.KeyID())
	s.rackKey = hex.EncodeToString(rack.identity.KeyID())
	rack.account.Lock()
	if _, err := rack.desktopTrustLocked(); err != nil {
		rack.account.Unlock()
		t.Fatal(err)
	}
	s.rackIdent, s.rackControlIdentity = rack.identity, rack.account.desktop.control
	rack.account.Unlock()
	return desk, rack
}

func joinControl(t *testing.T, client *BrokerClient, action, id string) desktopView {
	t.Helper()
	client.account.Lock()
	defer client.account.Unlock()
	view, err := client.desktopControlLocked(context.Background(), desktopAction{Action: action, ID: id}, time.Now())
	if err != nil {
		t.Fatalf("%s %q: %v", client.account.session.Token, action, err)
	}
	return view
}

// joinControlErr is the same press without failing the test on an error: the
// W0 table records what the person would be told.
func joinControlErr(client *BrokerClient, action, id string) (desktopView, error) {
	client.account.Lock()
	defer client.account.Unlock()
	return client.desktopControlLocked(context.Background(), desktopAction{Action: action, ID: id}, time.Now())
}

// onlyJoinID returns the one join the stand-in holds.
func onlyJoinID(t *testing.T, s *joinStandIn) string {
	t.Helper()
	id := ""
	for _, candidate := range s.joins {
		if id != "" {
			t.Fatal("more than one join on the stand-in")
		}
		id = candidate.id
	}
	if id == "" {
		t.Fatal("the stand-in holds no join")
	}
	return id
}

// joinGoneSentence is the one plain line both screens say when the account
// lost the machine check, and the fixed word for it on the account's side.
const joinGoneSentence = "This join request has ended. Start a new one on the other machine."

// TestJoinHeldSecondPressCountsAsFirst is case (a) after the fix: a second
// press while the admission is held counts as the first — no error, the
// approval and its row stay — while join_taken from another member's answer
// keeps its message.
func TestJoinHeldSecondPressCountsAsFirst(t *testing.T) {
	s := newJoinStandIn(t)
	desk, rack := newJoinMachines(t, s)
	joinControl(t, desk, "create", "")
	joinControl(t, rack, "start_join", "")
	id := onlyJoinID(t, s)
	joinControl(t, desk, "challenge", id)
	if view := joinControl(t, rack, "", ""); view.Joining == nil || view.Joining.Number == "" {
		t.Fatalf("rack has no number: %+v", view.Joining)
	}
	if _, err := joinControlErr(desk, "admit", id); err != nil {
		t.Fatalf("first press: %v", err)
	}
	if len(s.joins[id].heldAdmit) == 0 {
		t.Fatal("the first press was not held")
	}
	// The second press counts as the first: no error, and nothing moves.
	if _, err := joinControlErr(desk, "admit", id); err != nil {
		t.Fatalf("second press while held: %v", err)
	}
	desk.account.Lock()
	held, approving := desk.account.desktop.held, desk.account.desktop.approving.ID
	desk.account.Unlock()
	if held != id || approving != id {
		t.Fatalf("the second press moved the waiting check: held=%q approving=%q", held, approving)
	}
	if len(s.joins[id].heldAdmit) == 0 {
		t.Fatal("the held admission went")
	}
	view := joinControl(t, desk, "", "")
	if len(view.Joins) != 1 || !view.Joins[0].Checking || view.JoinGone != "" {
		t.Fatalf("the waiting row changed: %+v", view.Joins)
	}
	// join_taken from another member's answer keeps its message: with the hold
	// no longer this install's, the same answer says what it always said.
	desk.account.Lock()
	desk.account.desktop.held = ""
	desk.account.Unlock()
	_, err := joinControlErr(desk, "admit", id)
	var problem accountProblem
	if !errors.As(err, &problem) || problem.Code != "join_taken" {
		t.Fatalf("another member's answer = %v", err)
	}
	if got := desktopError(err); got != joinGoneSentence {
		t.Fatalf("the message changed: %q", got)
	}
}

// TestJoinGoneAfterRestartSaysSo is cases (b) and (c) after the fix: a server
// restart between the two presses loses the join. Each screen says so in one
// line, the waiting row or card is gone, neither install is a member nor
// linked, and a new check is one press.
func TestJoinGoneAfterRestartSaysSo(t *testing.T) {
	t.Run("member pressed first", func(t *testing.T) {
		s := newJoinStandIn(t)
		desk, rack := newJoinMachines(t, s)
		joinControl(t, desk, "create", "")
		joinControl(t, rack, "start_join", "")
		id := onlyJoinID(t, s)
		joinControl(t, desk, "challenge", id)
		if view := joinControl(t, rack, "", ""); view.Joining == nil || view.Joining.Number == "" {
			t.Fatalf("rack has no number: %+v", view.Joining)
		}
		if _, err := joinControlErr(desk, "admit", id); err != nil {
			t.Fatalf("member press: %v", err)
		}
		s.restart()

		deskView := joinControl(t, desk, "", "")
		if deskView.JoinGone != joinGoneSentence {
			t.Fatalf("the member screen does not say it: %+v", deskView)
		}
		if len(deskView.Joins) != 0 || len(deskView.Machines) != 1 {
			t.Fatalf("the member screen kept the lost row: %+v", deskView)
		}
		desk.account.Lock()
		approving := desk.account.desktop.approving.ID
		desk.account.Unlock()
		if approving != "" {
			t.Fatal("the member kept the lost approval")
		}

		rackView := joinControl(t, rack, "", "")
		if rackView.JoinGone != joinGoneSentence || rackView.Joining != nil || rackView.State != "join" {
			t.Fatalf("the joiner screen does not say it: %+v", rackView)
		}
		assertNotMemberNorLinked(t, rack, s)

		// A new check is one press, and the notice goes with it.
		fresh := joinControl(t, rack, "start_join", "")
		if fresh.Joining == nil || fresh.Joining.ID == id || fresh.JoinGone != "" {
			t.Fatalf("a new check is not one press: %+v", fresh.Joining)
		}
	})

	t.Run("joiner pressed first", func(t *testing.T) {
		s := newJoinStandIn(t)
		desk, rack := newJoinMachines(t, s)
		joinControl(t, desk, "create", "")
		joinControl(t, rack, "start_join", "")
		id := onlyJoinID(t, s)
		joinControl(t, desk, "challenge", id)
		if view := joinControl(t, rack, "", ""); view.Joining == nil || view.Joining.Number == "" {
			t.Fatalf("rack has no number: %+v", view.Joining)
		}
		if _, err := joinControlErr(rack, "confirm_join", id); err != nil {
			t.Fatalf("joiner press: %v", err)
		}
		s.restart()

		deskView := joinControl(t, desk, "", "")
		if deskView.JoinGone != joinGoneSentence || len(deskView.Joins) != 0 {
			t.Fatalf("the member screen does not say it: %+v", deskView)
		}
		desk.account.Lock()
		approving := desk.account.desktop.approving.ID
		desk.account.Unlock()
		if approving != "" {
			t.Fatal("the member kept the lost approval")
		}

		rackView := joinControl(t, rack, "", "")
		if rackView.JoinGone != joinGoneSentence || rackView.Joining != nil || rackView.State != "join" {
			t.Fatalf("the joiner screen does not say it: %+v", rackView)
		}
		assertNotMemberNorLinked(t, rack, s)

		if fresh := joinControl(t, rack, "start_join", ""); fresh.Joining == nil || fresh.Joining.ID == id || fresh.JoinGone != "" {
			t.Fatalf("a new check is not one press: %+v", fresh.Joining)
		}
	})
}

// assertNotMemberNorLinked is the order's CHECK: one end confirmed and the
// server restarted makes nobody a member and links nobody.
func assertNotMemberNorLinked(t *testing.T, rack *BrokerClient, s *joinStandIn) {
	t.Helper()
	rack.account.Lock()
	_, member := rack.account.desktop.roster.Members()[s.rackKey]
	linked := rack.account.links.window != nil && rack.account.links.window.allowed()
	rack.account.Unlock()
	if member {
		t.Fatal("the lost join made the joiner a member")
	}
	if linked {
		t.Fatal("the lost join linked the joiner")
	}
}
// TestJoinTwiceW0 records what each screen said before any change for the
// three cases of JOB 10 — it was run on the unmodified code and its log lines
// are the report's W0 table. Run again after the fix it still passes: nothing
// it checks is asserted against the old words.
func TestJoinTwiceW0(t *testing.T) {
	s := newJoinStandIn(t)
	desk, rack := newJoinMachines(t, s)
	if view := joinControl(t, desk, "create", ""); view.State != "ready" || len(view.Machines) != 1 {
		t.Fatalf("first machine = %+v", view)
	}
	if view := joinControl(t, rack, "start_join", ""); view.Joining == nil || view.Joining.Number != "" {
		t.Fatalf("pending join = %+v", view)
	}
	requestID := ""
	for _, candidate := range s.joins {
		requestID = candidate.id
	}
	joinControl(t, desk, "challenge", requestID)
	rackView := joinControl(t, rack, "", "")
	number := ""
	if rackView.Joining != nil {
		number = rackView.Joining.Number
	}
	deskView := joinControl(t, desk, "", "")
	if len(deskView.Joins) != 1 || deskView.Joins[0].Number != number || len(number) != 6 {
		t.Fatalf("the check numbers do not agree: rack %q desk %+v", number, deskView.Joins)
	}

	t.Run("a second press while held", func(t *testing.T) {
		if _, err := joinControlErr(desk, "admit", requestID); err != nil {
			t.Fatalf("first press: %v", err)
		}
		if len(s.joins[requestID].heldAdmit) == 0 {
			t.Fatal("the first press was not held")
		}
		// The second press while held counts as the first: no error, whatever
		// the code around it says. This line fails on the code before JOB 10.
		if _, err := joinControlErr(desk, "admit", requestID); err != nil {
			t.Fatalf("second press while held answered %v; it must count as the first", err)
		}
		t.Log("(a) second press while held: counted as the first; no error")
	})

	t.Run("b server loses the join after the member press", func(t *testing.T) {
		s.restart()
		deskView, derr := joinControlErr(desk, "", "")
		t.Logf("(b) member screen after restart: state=%q joins=%+v err=%v", deskView.State, deskView.Joins, derr)
		rackView, rerr := joinControlErr(rack, "", "")
		t.Logf("(b) joiner screen after restart: state=%q joining=%+v err=%v", rackView.State, rackView.Joining, rerr)
		if rackView.Joining != nil && rackView.Joining.Number != "" {
			_, cerr := joinControlErr(rack, "confirm_join", requestID)
			rack.account.Lock()
			stuck := rack.account.desktop.joining.ID != ""
			rack.account.Unlock()
			t.Logf("(b) joiner presses Numbers match after restart: err=%v person is told %q; the stuck attempt remains = %v",
				cerr, desktopError(cerr), stuck)
		}
	})

	t.Run("c server loses the join after the joiner press", func(t *testing.T) {
		s2 := newJoinStandIn(t)
		desk2, rack2 := newJoinMachines(t, s2)
		joinControl(t, desk2, "create", "")
		joinControl(t, rack2, "start_join", "")
		id2 := ""
		for _, candidate := range s2.joins {
			id2 = candidate.id
		}
		joinControl(t, desk2, "challenge", id2)
		if view := joinControl(t, rack2, "", ""); view.Joining == nil || view.Joining.Number == "" {
			t.Fatalf("rack has no number: %+v", view.Joining)
		}
		if _, err := joinControlErr(rack2, "confirm_join", id2); err != nil {
			t.Fatalf("joiner press: %v", err)
		}
		s2.restart()
		deskView, derr := joinControlErr(desk2, "", "")
		t.Logf("(c) member screen after restart: state=%q joins=%+v err=%v", deskView.State, deskView.Joins, derr)
		rackView, rerr := joinControlErr(rack2, "", "")
		confirmed := rackView.Joining != nil && rackView.Joining.Confirmed
		t.Logf("(c) joiner screen after restart: state=%q joining=%+v confirmed=%v err=%v",
			rackView.State, rackView.Joining, confirmed, rerr)
		if _, aerr := joinControlErr(desk2, "admit", id2); aerr != nil {
			t.Logf("(c) member re-presses admit after restart: err=%v person is told %q", aerr, desktopError(aerr))
		} else {
			t.Log("(c) member re-presses admit after restart: counted")
		}
	})
}
