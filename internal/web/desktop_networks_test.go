package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"harness/internal/broker"
	"harness/internal/config"
)

// fakeNetworks is a stand-in account service that carries several named
// networks the way the live one does: a non-member's list view is empty and
// names every network instead, joins are scoped to the network they ask for,
// and entries route to the list their roster id names.
type fakeNetworks struct {
	order       []string                        // network names, creation order
	rosters     map[string]broker.DesktopRoster // network name -> list
	tokens      map[string]string               // session token -> machine label
	identities  map[string]broker.Identity      // session token -> install identity
	joins       map[string]*fakeJoin            // join id -> row
	swapTo      broker.DesktopMember            // when set, the stand-in names another install as a join's approver
	createTaken bool                            // when set, every list create is refused with name_taken
	nextID      int
}

type fakeJoin struct {
	network   string
	member    broker.DesktopMember
	commit    string
	by        string
	challenge string // set when the member answers; shown to the joiner
	joined    string // the joiner's own nonce, set at reveal; listed for the commit check
	confirms  bool   // the joiner promised to confirm too
	confirm   string // the joiner's confirmation signature once answered
	ended     string // why: refused or not_now; every step then answers join_ended
	held      string // a sealed admission waiting on the joiner's press
}

func newFakeNetworks() *fakeNetworks {
	return &fakeNetworks{rosters: map[string]broker.DesktopRoster{}, tokens: map[string]string{}, identities: map[string]broker.Identity{}, joins: map[string]*fakeJoin{}}
}

func (f *fakeNetworks) ensure(name string) broker.DesktopRoster {
	if _, ok := f.rosters[name]; !ok {
		f.order = append(f.order, name)
	}
	return f.rosters[name]
}

func (f *fakeNetworks) rosterID(name string) string { return f.rosters[name].ID() }

func (f *fakeNetworks) networkOf(token string) (string, bool) {
	own := hex.EncodeToString(f.identities[token].KeyID())
	for _, name := range f.order {
		if _, ok := f.rosters[name].Members()[own]; ok {
			return name, true
		}
	}
	return "", false
}

func (f *fakeNetworks) directories() []desktopNetwork {
	nets := make([]desktopNetwork, 0, len(f.order))
	for _, name := range f.order {
		nets = append(nets, desktopNetwork{Name: name, ID: f.rosterID(name)})
	}
	return nets
}

func (f *fakeNetworks) handle(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	encode := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	refuse := func(code string, status int) {
		w.WriteHeader(status)
		encode(map[string]string{"error": code})
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == desktopRosterPath:
		network, member := f.networkOf(token)
		directory := desktopDirectory{Networks: f.directories()}
		if member {
			roster := f.rosters[network]
			directory.Roster, directory.Seq, directory.Head, directory.Member = roster.ID(), roster.Sequence(), roster.Head(), true
		}
		encode(directory)
	case r.Method == http.MethodPost && path == desktopRosterPath:
		var input struct{ Entry string }
		_ = json.NewDecoder(r.Body).Decode(&input)
		payload, _, _ := strings.Cut(input.Entry, ".")
		raw, err := base64.RawURLEncoding.DecodeString(payload)
		if err != nil {
			refuse("invalid_entry", http.StatusBadRequest)
			return
		}
		var peek struct {
			Type    string                `json:"type"`
			Network string                `json:"network"`
			Roster  string                `json:"roster"`
			Member  *broker.DesktopMember `json:"member"`
		}
		if json.Unmarshal(raw, &peek) != nil {
			refuse("invalid_entry", http.StatusBadRequest)
			return
		}
		name := peek.Network
		if peek.Type == "create" && name == "" {
			name = "Default"
		}
		if f.createTaken && peek.Type == "create" {
			refuse("name_taken", http.StatusConflict)
			return
		}
		if peek.Type != "create" {
			name = ""
			for _, candidate := range f.order {
				if f.rosterID(candidate) == peek.Roster {
					name = candidate
				}
			}
			if name == "" {
				refuse("invalid_entry", http.StatusBadRequest)
				return
			}
		}
		roster := f.ensure(name)
		if peek.Type == "create" && roster.ID() != "" {
			refuse("roster_moved", http.StatusConflict)
			return
		}
		// A confirming join whose other press has not landed is held, not
		// counted: the sealed admission waits on the confirmation alone.
		if peek.Type == "admit" && peek.Member != nil {
			for _, join := range f.joins {
				if join.network != name || !join.confirms || join.confirm != "" || join.ended != "" ||
					join.member.Install.KeyID != peek.Member.Install.KeyID {
					continue
				}
				if join.held != "" {
					refuse("join_taken", http.StatusConflict)
					return
				}
				join.held = input.Entry
				w.WriteHeader(http.StatusAccepted)
				encode(map[string]bool{"held": true})
				return
			}
		}
		next, err := roster.Accept([]string{input.Entry})
		if err != nil {
			refuse("invalid_entry", http.StatusBadRequest)
			return
		}
		f.rosters[name] = next
		encode(map[string]bool{"accepted": true})
	case r.Method == http.MethodGet && strings.HasPrefix(path, desktopRosterPath+"/entries/"):
		after, err := strconv.Atoi(strings.TrimPrefix(path, desktopRosterPath+"/entries/"))
		if err != nil || after < 0 {
			refuse("invalid_entry", http.StatusBadRequest)
			return
		}
		network, member := f.networkOf(token)
		if !member {
			encode(map[string][]string{"entries": {}})
			return
		}
		entries := f.rosters[network].Entries()
		if after > len(entries) {
			after = len(entries)
		}
		encode(map[string][]string{"entries": entries[after:]})
	case r.Method == http.MethodPost && path == desktopJoinsPath:
		var input struct {
			Control      broker.DesktopPublicIdentity `json:"control"`
			InstallProof string                       `json:"install_proof"`
			ControlProof string                       `json:"control_proof"`
			Commit       string                       `json:"commit"`
			Confirm      bool                         `json:"confirm"`
			Network      string                       `json:"network"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		network := input.Network
		if network == "" {
			network = "Default"
		}
		if _, ok := f.rosters[network]; !ok {
			refuse("join_missing", http.StatusNotFound)
			return
		}
		f.nextID++
		id := fmt.Sprintf("%032x", f.nextID)
		member := broker.DesktopMember{Install: broker.DesktopIdentity(f.identities[token]), Control: input.Control,
			Name: f.tokens[token] + " machine", Kind: "linux", InstallProof: input.InstallProof, ControlProof: input.ControlProof}
		f.joins[id] = &fakeJoin{network: network, member: member, commit: input.Commit, confirms: input.Confirm}
		encode(map[string]any{"id": id, "expires_in_s": 600})
	case r.Method == http.MethodGet && path == desktopJoinsPath:
		network, _ := f.networkOf(token)
		joins := []desktopJoinRequest{}
		for id, join := range f.joins {
			if join.network != network {
				continue
			}
			joins = append(joins, desktopJoinRequest{DesktopMember: join.member, ID: id, Commit: join.commit, Confirms: join.confirms,
				By: join.by, Challenge: join.challenge, Nonce: join.joined, Confirm: join.confirm, Ended: join.ended, Roster: f.rosterID(join.network)})
		}
		encode(map[string][]desktopJoinRequest{"joins": joins})
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/challenge"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, desktopJoinsPath+"/"), "/challenge")
		var input struct{ Nonce string }
		_ = json.NewDecoder(r.Body).Decode(&input)
		join, ok := f.joins[id]
		if !ok || join.ended != "" {
			refuse("join_ended", http.StatusConflict)
			return
		}
		join.by, join.challenge = hex.EncodeToString(f.identities[token].KeyID()), input.Nonce
		encode(map[string]bool{"accepted": true})
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/reveal"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, desktopJoinsPath+"/"), "/reveal")
		var input struct{ Nonce string }
		_ = json.NewDecoder(r.Body).Decode(&input)
		join, ok := f.joins[id]
		if !ok || join.ended != "" {
			refuse("join_ended", http.StatusConflict)
			return
		}
		// The newer client commits with the confirm word pinned; either recipe
		// that matches the stored commitment opens the reveal.
		if broker.DesktopJoinCommit(join.member.Install.KeyID, join.member.Control.KeyID, input.Nonce) != join.commit &&
			broker.DesktopJoinCommitConfirm(join.member.Install.KeyID, join.member.Control.KeyID, input.Nonce) != join.commit {
			refuse("join_taken", http.StatusConflict)
			return
		}
		join.joined = input.Nonce
		encode(map[string]bool{"accepted": true})
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/confirm"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, desktopJoinsPath+"/"), "/confirm")
		var input struct{ Confirm string }
		_ = json.NewDecoder(r.Body).Decode(&input)
		join, ok := f.joins[id]
		if !ok || join.ended != "" {
			refuse("join_ended", http.StatusConflict)
			return
		}
		sum := broker.DesktopJoinConfirmSum(id, f.rosterID(join.network), join.member.Install.KeyID, join.member.Control.KeyID,
			join.by, join.challenge, join.joined)
		if !broker.DesktopJoinConfirmVerified(join.member, sum, input.Confirm) {
			refuse("invalid_payload", http.StatusBadRequest)
			return
		}
		join.confirm = input.Confirm
		// The hold lifts on the confirmation alone: the sealed admission lands.
		if join.held != "" {
			next, err := f.rosters[join.network].Accept([]string{join.held})
			if err != nil {
				refuse("invalid_entry", http.StatusBadRequest)
				return
			}
			f.rosters[join.network] = next
			join.held = ""
		}
		encode(map[string]bool{"accepted": true})
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/refuse"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, desktopJoinsPath+"/"), "/refuse")
		var input struct{ Why string }
		_ = json.NewDecoder(r.Body).Decode(&input)
		join, ok := f.joins[id]
		if !ok || join.ended != "" {
			refuse("join_ended", http.StatusConflict)
			return
		}
		if input.Why != "refused" && input.Why != "not_now" {
			refuse("invalid_payload", http.StatusBadRequest)
			return
		}
		join.ended, join.held = input.Why, ""
		encode(map[string]bool{"accepted": true})
	case r.Method == http.MethodGet && strings.HasPrefix(path, desktopJoinsPath+"/"):
		id := strings.TrimPrefix(path, desktopJoinsPath+"/")
		join, ok := f.joins[id]
		if !ok {
			refuse("join_missing", http.StatusNotFound)
			return
		}
		if join.ended != "" {
			refuse("join_ended", http.StatusConflict)
			return
		}
		encode(map[string]string{"roster": f.rosterID(join.network), "by": f.presentedApprover(join), "challenge": join.challenge})
	default:
		t.Errorf("unexpected account request %s %s", r.Method, path)
		http.NotFound(w, r)
	}
}

// presentedApprover is the stand-in server swapping a key under the page: the
// joiner's own view then names another install as the approver, so the number
// the joiner computes is a different number from the member's, and its
// confirmation can never verify against the stored join.
func (f *fakeNetworks) presentedApprover(join *fakeJoin) string {
	if f.swapTo.Install.KeyID != "" && join.by != "" {
		return f.swapTo.Install.KeyID
	}
	return join.by
}

// TestDesktopNetworksIsolationMoveAndNewNetwork walks two machines through a
// shared Default network, splits one into a brand-new network, proves neither
// side lists the other across the line, checks the name rules stop bad asks
// before anything is signed, then moves the second machine over and checks
// both networks again.
func TestDesktopNetworksIsolationMoveAndNewNetwork(t *testing.T) {
	now := time.Now()
	fake := newFakeNetworks()
	brokerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fake.handle(t, w, r) }))
	defer brokerServer.Close()

	dirDesk, dirRack := t.TempDir(), t.TempDir()
	var desk, rack *BrokerClient
	newMachine := func(root, token, label string) *BrokerClient {
		t.Helper()
		client, err := NewBrokerClient("ws"+strings.TrimPrefix(brokerServer.URL, "http")+"/v1/connect", root)
		if err != nil {
			t.Fatal(err)
		}
		client.account.session = accountSession{Token: token, Origin: client.account.base}
		client.account.plan.Store(&accountPlan{Plan: "paid"})
		fake.tokens[token] = label
		fake.identities[token] = client.identity
		return client
	}
	desk = newMachine(dirDesk, "desk", "desk")
	rack = newMachine(dirRack, "rack", "rack")
	shop := newMachine(t.TempDir(), "shop", "shop")

	act := func(client *BrokerClient, action desktopAction) (desktopView, error) {
		client.account.Lock()
		defer client.account.Unlock()
		return client.desktopControlLocked(context.Background(), action, now)
	}
	mustAct := func(client *BrokerClient, action desktopAction) desktopView {
		t.Helper()
		view, err := act(client, action)
		if err != nil {
			t.Fatalf("%s %q: %v", client.account.session.Token, action.Action, err)
		}
		return view
	}

	// One shared start: both machines on Default.
	mustAct(desk, desktopAction{Action: "create"})
	pending := mustAct(rack, desktopAction{Action: "start_join"})
	joinID := pending.Joining.ID
	if joinID == "" {
		t.Fatal("join started without an id")
	}
	mustAct(desk, desktopAction{Action: "challenge", ID: joinID})
	if mustAct(rack, desktopAction{}).Joining.Number == "" {
		t.Fatal("no check number on the joining machine")
	}
	mustAct(desk, desktopAction{Action: "admit", ID: joinID})
	mustAct(rack, desktopAction{Action: "confirm_join", ID: joinID})
	if view := mustAct(rack, desktopAction{}); view.State != "ready" || len(view.Machines) != 2 {
		t.Fatalf("shared start did not complete: %+v", view)
	}

	// The install splits into a new network of its own.
	split := mustAct(desk, desktopAction{Action: "new_network", Network: "Work"})
	if split.Network != "Work" || len(split.Machines) != 1 || split.Machines[0].ID != split.Current {
		t.Fatalf("after new_network = %+v", split)
	}
	if len(fake.directories()) != 2 {
		t.Fatalf("account lost a network: %+v", fake.directories())
	}

	// Isolation across the line: each side lists only itself.
	deskView, rackView := mustAct(desk, desktopAction{}), mustAct(rack, desktopAction{})
	if len(deskView.Machines) != 1 || deskView.Machines[0].ID != deskView.Current {
		t.Fatalf("Default install lists across the network: %+v", deskView.Machines)
	}
	if len(rackView.Machines) != 1 || rackView.Machines[0].ID != rackView.Current {
		t.Fatalf("Work install lists across the network: %+v", rackView.Machines)
	}
	if len(deskView.Networks) != 2 || deskView.Networks[0].Name != "Default" || deskView.Networks[1].Name != "Work" {
		t.Fatalf("networks = %+v", deskView.Networks)
	}

	// Names are checked before anything is signed: a taken name, an empty name
	// and an unknown join network all stop here.
	if _, err := act(desk, desktopAction{Action: "new_network", Network: "Work"}); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("duplicate network name = %v", err)
	}
	if _, err := act(desk, desktopAction{Action: "new_network"}); err == nil {
		t.Fatal("empty network name accepted")
	}
	if _, err := act(shop, desktopAction{Action: "start_join", Network: "Nowhere"}); err == nil || !strings.Contains(err.Error(), "not on this account") {
		t.Fatalf("unknown join network = %v", err)
	}

	// The move: rack leaves Default keeping its account and asks to join Work;
	// the install that stayed answers with the number, as any join does.
	moved := mustAct(rack, desktopAction{Action: "move", Network: "Work"})
	if moved.State != "join" || moved.Joining == nil {
		t.Fatalf("after move = %+v", moved)
	}
	if moved.Joining.Network != "Work" {
		t.Fatalf("the moving machine's join does not name its network: %+v", moved.Joining)
	}
	if mid := mustAct(desk, desktopAction{}); len(mid.Joins) != 1 || mid.Joins[0].Network != "Work" {
		t.Fatalf("the answering install sees the request without its network: %+v", mid.Joins)
	}
	mustAct(desk, desktopAction{Action: "challenge", ID: moved.Joining.ID})
	if mustAct(rack, desktopAction{}).Joining.Number == "" {
		t.Fatal("no check number on the moving machine")
	}
	mustAct(desk, desktopAction{Action: "admit", ID: moved.Joining.ID})
	mustAct(rack, desktopAction{Action: "confirm_join", ID: moved.Joining.ID})
	final := mustAct(rack, desktopAction{})
	if final.State != "ready" || final.Network != "Work" || len(final.Machines) != 2 {
		t.Fatalf("after admission = %+v", final)
	}
	back := mustAct(desk, desktopAction{})
	if back.Network != "Work" || len(back.Machines) != 2 {
		t.Fatalf("answering install after the move = %+v", back)
	}
	if _, ok := fake.rosters["Default"].Members()[hex.EncodeToString(rack.identity.KeyID())]; ok {
		t.Fatal("the moved machine still sits on Default")
	}
}

// newJoinStandins is the shared shape of the confirm tests: a stand-in account
// service, two or more signed-in installs and the locked helpers they act
// through. The client stands carry no server, so nothing challenges by itself
// and every press in these tests is a test's own.
func newJoinStandins(t *testing.T) (*fakeNetworks, func(root, token, label string) *BrokerClient) {
	t.Helper()
	fake := newFakeNetworks()
	brokerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fake.handle(t, w, r) }))
	t.Cleanup(brokerServer.Close)
	newMachine := func(root, token, label string) *BrokerClient {
		t.Helper()
		client, err := NewBrokerClient("ws"+strings.TrimPrefix(brokerServer.URL, "http")+"/v1/connect", root)
		if err != nil {
			t.Fatal(err)
		}
		client.account.session = accountSession{Token: token, Origin: client.account.base}
		client.account.plan.Store(&accountPlan{Plan: "paid"})
		fake.tokens[token] = label
		fake.identities[token] = client.identity
		return client
	}
	return fake, newMachine
}

func desktopAct(t *testing.T, now time.Time, client *BrokerClient, action desktopAction) (desktopView, error) {
	t.Helper()
	client.account.Lock()
	defer client.account.Unlock()
	return client.desktopControlLocked(context.Background(), action, now)
}

func TestDesktopJoinConfirmHeldUntilBothPresses(t *testing.T) {
	now := time.Now()
	fake, newMachine := newJoinStandins(t)
	desk, rack := newMachine(t.TempDir(), "desk", "desk"), newMachine(t.TempDir(), "rack", "rack")
	mustAct := func(client *BrokerClient, action desktopAction) desktopView {
		t.Helper()
		view, err := desktopAct(t, now, client, action)
		if err != nil {
			t.Fatalf("%s %q: %v", client.account.session.Token, action.Action, err)
		}
		return view
	}
	rackKey := hex.EncodeToString(rack.identity.KeyID())

	mustAct(desk, desktopAction{Action: "create"})
	pending := mustAct(rack, desktopAction{Action: "start_join"})
	joinID := pending.Joining.ID
	if joinID == "" {
		t.Fatal("join started without an id")
	}
	mustAct(desk, desktopAction{Action: "challenge", ID: joinID})
	rackView, deskView := mustAct(rack, desktopAction{}), mustAct(desk, desktopAction{})
	if len(deskView.Joins) != 1 || deskView.Joins[0].Number == "" || deskView.Joins[0].Number != rackView.Joining.Number {
		t.Fatalf("the ends do not show one number: member %+v joiner %+v", deskView.Joins, rackView.Joining)
	}
	if deskView.Joins[0].Confirmed || rackView.Joining.Confirmed {
		t.Fatal("an end confirmed by itself")
	}

	// The member presses first: the admission is held, and nobody is a member.
	mustAct(desk, desktopAction{Action: "admit", ID: joinID})
	if _, member := fake.rosters["Default"].Members()[rackKey]; member {
		t.Fatal("the held admission was counted")
	}
	if view := mustAct(rack, desktopAction{}); view.State == "ready" {
		t.Fatal("the admission without the joiner's press made the machine ready")
	}
	if view := mustAct(desk, desktopAction{}); len(view.Machines) != 1 {
		t.Fatalf("the answering install counted a held admission: %+v", view)
	}

	// The joiner presses: the hold lifts and both ends are linked.
	mustAct(rack, desktopAction{Action: "confirm_join", ID: joinID})
	if final := mustAct(rack, desktopAction{}); final.State != "ready" || len(final.Machines) != 2 {
		t.Fatalf("after both presses = %+v", final)
	}
	if back := mustAct(desk, desktopAction{}); len(back.Machines) != 2 {
		t.Fatalf("the answering install after the hold lifted = %+v", back)
	}

	// The joiner presses first on the next join: the signature lands while the
	// member still waits, the member's own row shows it verified, and one press
	// alone admits nothing until the member admits too.
	shop := newMachine(t.TempDir(), "shop", "shop")
	shopKey := hex.EncodeToString(shop.identity.KeyID())
	pendingShop := mustAct(shop, desktopAction{Action: "start_join"})
	shopID := pendingShop.Joining.ID
	mustAct(desk, desktopAction{Action: "challenge", ID: shopID})
	mustAct(shop, desktopAction{}) // the joiner's own page reveals and shows its number first
	mustAct(shop, desktopAction{Action: "confirm_join", ID: shopID})
	waiting := mustAct(desk, desktopAction{})
	var verified bool
	for _, join := range waiting.Joins {
		if join.ID == shopID {
			verified = join.Confirmed
		}
	}
	if !verified {
		t.Fatal("the member did not verify the joiner's confirmation that had landed")
	}
	if _, member := fake.rosters["Default"].Members()[shopKey]; member {
		t.Fatal("one press alone admitted the machine")
	}
	mustAct(desk, desktopAction{Action: "admit", ID: shopID})
	if joined := mustAct(shop, desktopAction{}); joined.State != "ready" || len(joined.Machines) != 3 {
		t.Fatalf("after the member admitted too = %+v", joined)
	}
}

func TestDesktopJoinConfirmSwappedKeyShowsDifferentNumbers(t *testing.T) {
	now := time.Now()
	fake, newMachine := newJoinStandins(t)
	// The stand-in server, once the check is live, names another install as the
	// approver in the joiner's own view.
	fake.swapTo = broker.NewDesktopMember(
		broker.Identity{SigningSeed: bytes.Repeat([]byte{9}, 32), Agreement: bytes.Repeat([]byte{10}, 32)},
		broker.Identity{SigningSeed: bytes.Repeat([]byte{11}, 32), Agreement: bytes.Repeat([]byte{12}, 32)},
		"Stand-in", "linux")
	desk, rack := newMachine(t.TempDir(), "desk", "desk"), newMachine(t.TempDir(), "rack", "rack")
	mustAct := func(client *BrokerClient, action desktopAction) desktopView {
		t.Helper()
		view, err := desktopAct(t, now, client, action)
		if err != nil {
			t.Fatalf("%s %q: %v", client.account.session.Token, action.Action, err)
		}
		return view
	}

	mustAct(desk, desktopAction{Action: "create"})
	pending := mustAct(rack, desktopAction{Action: "start_join"})
	joinID := pending.Joining.ID
	mustAct(desk, desktopAction{Action: "challenge", ID: joinID})
	rackView, deskView := mustAct(rack, desktopAction{}), mustAct(desk, desktopAction{})
	if rackView.Joining == nil || deskView.Joins[0].Number == "" || rackView.Joining.Number == deskView.Joins[0].Number {
		t.Fatalf("a swapped key did not make two different numbers: joiner %+v member %+v", rackView.Joining, deskView.Joins)
	}
	// The joiner's confirmation can never verify against the stored join.
	if _, err := desktopAct(t, now, rack, desktopAction{Action: "confirm_join", ID: joinID}); err == nil {
		t.Fatal("the swapped-key confirmation was accepted")
	}
	// The member's admission is held and nothing is counted.
	mustAct(desk, desktopAction{Action: "admit", ID: joinID})
	rackKey := hex.EncodeToString(rack.identity.KeyID())
	if _, member := fake.rosters["Default"].Members()[rackKey]; member {
		t.Fatal("nothing should be admitted under a swapped key")
	}
	if view := mustAct(rack, desktopAction{}); view.State == "ready" {
		t.Fatal("the machine became ready under a swapped key")
	}
}

func TestDesktopEnrollAsksOncePerSignIn(t *testing.T) {
	now := time.Now()
	fake, newMachine := newJoinStandins(t)
	cfg := &config.Config{}
	cfg.AgentNetwork.DesktopEnabled = true
	standIn := &Server{cfg: cfg}
	withServer := func(client *BrokerClient) *BrokerClient {
		client.mu.Lock()
		client.server = standIn
		client.mu.Unlock()
		return client
	}
	enroll := func(client *BrokerClient) {
		client.account.Lock()
		defer client.account.Unlock()
		client.enrollDesktopLocked(context.Background(), false)
	}
	mustAct := func(client *BrokerClient, action desktopAction) desktopView {
		t.Helper()
		view, err := desktopAct(t, now, client, action)
		if err != nil {
			t.Fatalf("%s %q: %v", client.account.session.Token, action.Action, err)
		}
		return view
	}

	// The first machine on an account with none starts the list by itself; a
	// create the account refuses is bounded at ten tries and stays quiet.
	first := withServer(newMachine(t.TempDir(), "first", "first"))
	fake.createTaken = true
	enroll(first)
	if len(fake.rosters) != 0 {
		t.Fatal("a refused create was counted")
	}
	fake.createTaken = false
	enroll(first)
	if len(fake.rosters) != 1 {
		t.Fatalf("the automatic create did not land: %v", fake.order)
	}
	firstKey := hex.EncodeToString(first.identity.KeyID())
	listed := false
	for _, roster := range fake.rosters {
		if _, ok := roster.Members()[firstKey]; ok {
			listed = true
		}
	}
	if !listed {
		t.Fatal("the creating machine is not on the list it started")
	}

	// A machine on no list asks to join by itself, once per sign-in.
	late := withServer(newMachine(t.TempDir(), "late", "late"))
	enroll(late)
	asked := mustAct(late, desktopAction{})
	if asked.Joining == nil || asked.Joining.ID == "" {
		t.Fatalf("the automatic ask did not happen: %+v", asked)
	}
	// "Not now" ends it, and the next poll does not ask again on this sign-in.
	mustAct(late, desktopAction{Action: "cancel_join", ID: asked.Joining.ID})
	if view := mustAct(late, desktopAction{}); view.Joining != nil {
		t.Fatal("not now did not end the ask")
	}
	enroll(late)
	if view := mustAct(late, desktopAction{}); view.Joining != nil {
		t.Fatal("the automatic ask came back on the same sign-in")
	}
	// A new sign-in asks once more.
	late.account.Lock()
	late.account.session.Token = "late2"
	late.account.Unlock()
	fake.tokens["late2"] = "late"
	fake.identities["late2"] = late.identity
	enroll(late)
	if view := mustAct(late, desktopAction{}); view.Joining == nil {
		t.Fatal("a new sign-in was not asked once")
	}
}
