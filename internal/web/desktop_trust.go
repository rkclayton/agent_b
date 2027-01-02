package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/broker"
	"harness/internal/credential"
)

const desktopRosterPath = accountPath + "/roster"

type desktopDirectory struct {
	Roster   string `json:"roster"`
	Seq      int    `json:"seq"`
	Head     string `json:"head"`
	Member   bool   `json:"member"`
	Installs []struct {
		Key     string `json:"key_id"`
		Control string `json:"control_key_id"`
		Online  bool   `json:"online"`
	} `json:"installs"`
	ToRemove []string         `json:"to_remove"`
	Networks []desktopNetwork `json:"networks"`
}

// desktopNetwork is one of the account's networks as the account view names it.
// An older account service sends no networks at all, which means one unnamed
// network and nothing to ask which.
type desktopNetwork struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// desktopNetworkNameOK is the document's bound for a network name as far as this
// install checks it before the account does: 1 to 40 characters, nothing trimmed
// away. The account applies the full rule when the entry lands.
func desktopNetworkNameOK(name string) bool {
	return utf8.RuneCountInString(name) >= 1 && utf8.RuneCountInString(name) <= 40 && strings.TrimSpace(name) == name
}

// desktopNetworkNamed finds a network by name the way the account does: not
// case-sensitively, and a name that is not there matches nothing.
func desktopNetworkNamed(directory desktopDirectory, name string) (desktopNetwork, bool) {
	for _, network := range directory.Networks {
		if strings.EqualFold(network.Name, name) {
			return network, true
		}
	}
	return desktopNetwork{}, false
}

// desktopCurrentNetworkName is the name of the list this install is on, from the
// account's own networks table; empty when the account does not name it.
func desktopCurrentNetworkName(directory desktopDirectory, rosterID string) string {
	if rosterID == "" {
		return ""
	}
	for _, network := range directory.Networks {
		if network.ID != "" && network.ID == rosterID {
			return network.Name
		}
	}
	return ""
}

type desktopTrustRecord struct {
	Origin   string             `json:"origin"`
	Entries  []string           `json:"entries"`
	Forked   bool               `json:"forked,omitempty"`
	AutoJoin string             `json:"auto_join,omitempty"`
	Joining  desktopJoinAttempt `json:"joining,omitzero"`
}

// desktopTrust is serialized with the account session. The protected control
// identity lives separately from its signed history.
type desktopTrust struct {
	controlStore *credential.Store
	rosterStore  *credential.Store
	control      broker.Identity
	roster       broker.DesktopRoster
	forked       bool
	loaded       bool
	enabled      bool
	autoJoinFor  string
	joining      desktopJoinAttempt
	approving    desktopJoinAttempt
	candidate    broker.DesktopMember
	commit       string
	held         string // the join this install's admission is held for; "" when none
	joinGone     bool   // a machine check the account lost, said once on the page
}

// desktopSessionDigest keys the once-per-sign-in automatic join ask to a session
// without keeping the session in the saved record.
func desktopSessionDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (c *BrokerClient) configureDesktopTrust(root string) error {
	control, err := credential.NewPairingStore(root, "desktop-control")
	if err != nil {
		return err
	}
	roster, err := credential.NewNamed(root, "desktop-roster")
	if err != nil {
		return err
	}
	c.account.desktop.controlStore, c.account.desktop.rosterStore = control, roster
	return nil
}

func (c *BrokerClient) desktopTrustLocked() (*desktopTrust, error) {
	trust := &c.account.desktop
	if trust.loaded {
		return trust, nil
	}
	if trust.controlStore == nil || trust.rosterStore == nil {
		return nil, errors.New("Desktop link storage is unavailable.")
	}
	var record desktopTrustRecord
	raw, err := trust.rosterStore.Read()
	if err == nil {
		if len(raw) > 800<<10 || json.Unmarshal(raw, &record) != nil || record.Origin != c.account.base {
			return nil, errors.New("The saved machine list could not be read.")
		}
	} else if !errors.Is(err, credential.ErrNotStored) {
		return nil, errors.New("The saved machine list could not be read.")
	}
	roster, err := (broker.DesktopRoster{}).Accept(record.Entries)
	if err != nil {
		return nil, errors.New("The saved machine list could not be verified.")
	}
	own := hex.EncodeToString(c.identity.KeyID())
	member, listed := roster.Members()[own]
	if listed && !trust.controlStore.Status().Stored {
		return nil, errors.New("The saved machine list has no control key for this install.")
	}
	control, err := loadBrokerIdentity(trust.controlStore)
	if err != nil {
		return nil, errors.New("The desktop control key could not be loaded.")
	}
	if listed && (member.Install != broker.DesktopIdentity(c.identity) || member.Control != broker.DesktopIdentity(control)) {
		return nil, errors.New("The saved machine list has different keys for this install.")
	}
	trust.control, trust.roster, trust.forked, trust.loaded = control, roster, record.Forked, true
	trust.autoJoinFor = record.AutoJoin
	if validDesktopKeyID(record.Joining.ID) && broker.ValidDesktopNonce(record.Joining.Nonce) {
		trust.joining = record.Joining
	}
	return trust, nil
}

// Save before making a new trusted head available. A fork disables access
// immediately, even when disk fails and the marker cannot be persisted.
func (c *BrokerClient) saveDesktopTrustLocked(trust *desktopTrust, roster broker.DesktopRoster, forked bool) error {
	defer c.invalidateDesktopLinksLocked()
	trust.forked = trust.forked || forked
	if err := c.writeDesktopTrustLocked(trust, roster, trust.joining); err != nil {
		return err
	}
	trust.roster = roster
	return nil
}

func (c *BrokerClient) saveDesktopJoinLocked(trust *desktopTrust, joining desktopJoinAttempt) error {
	if err := c.writeDesktopTrustLocked(trust, trust.roster, joining); err != nil {
		return err
	}
	trust.joining = joining
	return nil
}

func (c *BrokerClient) writeDesktopTrustLocked(trust *desktopTrust, roster broker.DesktopRoster, joining desktopJoinAttempt) error {
	encoded, err := json.Marshal(desktopTrustRecord{Origin: c.account.base, Entries: roster.Entries(), Forked: trust.forked, AutoJoin: trust.autoJoinFor, Joining: joining})
	if err != nil {
		return err
	}
	if err := trust.rosterStore.Write(encoded); err != nil {
		return errors.New("The machine list could not be saved.")
	}
	return nil
}

func (c *BrokerClient) desktopDirectoryLocked(ctx context.Context) (desktopDirectory, error) {
	var directory desktopDirectory
	err := c.accountRequest(ctx, http.MethodGet, desktopRosterPath, nil, &directory, true)
	if err != nil {
		return desktopDirectory{}, err
	}
	valid := func(value string) bool {
		return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
	}
	if len(directory.Networks) > 16 {
		return desktopDirectory{}, broker.ErrDesktopRosterEntry
	}
	for _, network := range directory.Networks {
		if !desktopNetworkNameOK(network.Name) || network.ID != "" && !valid(network.ID) {
			return desktopDirectory{}, broker.ErrDesktopRosterEntry
		}
	}
	if directory.Seq < 0 || directory.Seq > broker.DesktopRosterLimit ||
		directory.Seq == 0 && (directory.Roster != "" || directory.Head != "" || directory.Member) ||
		directory.Seq > 0 && (!valid(directory.Roster) || !valid(directory.Head)) ||
		len(directory.Installs)+len(directory.ToRemove) > 16 {
		return desktopDirectory{}, broker.ErrDesktopRosterEntry
	}
	return directory, nil
}

func (c *BrokerClient) desktopEntriesLocked(ctx context.Context, after int) ([]string, error) {
	var page struct {
		Entries []string `json:"entries"`
	}
	err := c.accountRequest(ctx, http.MethodGet, desktopRosterPath+"/entries/"+strconv.Itoa(after), nil, &page, true)
	if err != nil {
		return nil, err
	}
	if len(page.Entries) > 32 {
		return nil, broker.ErrDesktopRosterEntry
	}
	return page.Entries, nil
}

// readDesktopExtension verifies the entire advertised prefix before changing
// the local head. New entries arriving during a read can wait for the next hint.
func (c *BrokerClient) readDesktopExtension(ctx context.Context, base broker.DesktopRoster, directory desktopDirectory) (broker.DesktopRoster, error) {
	next := base
	for next.Sequence() < directory.Seq {
		page, err := c.desktopEntriesLocked(ctx, next.Sequence())
		if err != nil {
			return base, err
		}
		if len(page) == 0 {
			return base, broker.ErrDesktopRosterEntry
		}
		next, err = next.Accept(page[:min(len(page), directory.Seq-next.Sequence())])
		if err != nil {
			return base, err
		}
	}
	if next.ID() != directory.Roster || next.Head() != directory.Head {
		return base, broker.ErrDesktopRosterMoved
	}
	return next, nil
}

func (c *BrokerClient) postDesktopEntryLocked(ctx context.Context, sealed string, _ bool) error {
	return c.accountRequest(ctx, http.MethodPost, desktopRosterPath, struct {
		Entry string `json:"entry"`
	}{sealed}, nil, true)
}

func (c *BrokerClient) removeDesktopMemberLocked(ctx context.Context, trust *desktopTrust, target string, keepAccount bool) error {
	entry, err := trust.roster.Sign(c.identity, broker.DesktopEntry{Type: "remove", KeyID: target, KeepAccount: keepAccount}, time.Now())
	if err != nil {
		return err
	}
	next, err := trust.roster.Accept([]string{entry})
	if err != nil {
		return err
	}
	if err := c.postDesktopEntryLocked(ctx, entry, keepAccount); err != nil {
		return err
	}
	if err := c.saveDesktopTrustLocked(trust, next, false); err != nil {
		return err
	}
	c.shareDesktopRemovalLocked(next, entry)
	return nil
}

func (c *BrokerClient) removeListedDesktopLocked(ctx context.Context, target string) (bool, error) {
	known := &c.account.desktop
	if known.rosterStore == nil || !known.loaded && !known.rosterStore.Status().Stored {
		return false, nil
	}
	trust, err := c.desktopTrustLocked()
	if err != nil {
		return false, nil
	}
	members := trust.roster.Members()
	if _, listed := members[target]; !listed {
		return false, nil
	}
	if _, authority := members[hex.EncodeToString(c.identity.KeyID())]; !authority {
		return false, nil
	}
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil {
		return true, err
	}
	if err := c.refreshDesktopTrustLocked(ctx, trust, directory); err != nil {
		return true, err
	}
	if _, listed := trust.roster.Members()[target]; !listed {
		return false, nil
	}
	return true, c.removeDesktopMemberLocked(ctx, trust, target, false)
}

// The existing account refresh also reconciles an explicitly disabled install
// and removals the account learned before a machine signed them.
func (c *BrokerClient) reconcileDesktopTrustLocked(ctx context.Context) {
	trust := &c.account.desktop
	if trust.rosterStore == nil || !trust.loaded && !trust.rosterStore.Status().Stored {
		return
	}
	trust, err := c.desktopTrustLocked()
	if err != nil || trust.forked {
		return
	}
	own := hex.EncodeToString(c.identity.KeyID())
	if _, known := trust.roster.Members()[own]; !known {
		return
	}
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil || c.refreshDesktopTrustLocked(ctx, trust, directory) != nil {
		return
	}
	c.mu.Lock()
	server := c.server
	c.mu.Unlock()
	if server == nil {
		return
	}
	if !server.machineLinksOn() {
		if trust.enabled && c.removeDesktopMemberLocked(ctx, trust, own, true) == nil {
			trust.enabled = false
		}
		return
	}
	trust.enabled = true
	for _, target := range directory.ToRemove {
		if target == own {
			continue
		}
		if _, known := trust.roster.Members()[target]; known {
			if err := c.removeDesktopMemberLocked(ctx, trust, target, false); err != nil {
				return
			}
		}
	}
}

// enrollDesktopLocked is D1's automatic part: the first machine signed in with
// the switch on starts the list by itself when the account holds none, and a
// machine that is on no list asks to join by itself once per sign-in. Neither
// step ever confirms: a person compares the number on both ends and presses
// once on each. Failures stay quiet here — the account refresh reports them,
// and the next poll tries the automatic ask again until one lands.
func (c *BrokerClient) enrollDesktopLocked(ctx context.Context, pending bool) {
	trust := &c.account.desktop
	if trust.rosterStore == nil || c.account.session.Token == "" || ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	server := c.server
	c.mu.Unlock()
	if server == nil || !server.machineLinksOn() || (!c.paidPlan() && !pending) {
		return
	}
	trust, err := c.desktopTrustLocked()
	if err != nil || trust.forked {
		return
	}
	own := hex.EncodeToString(c.identity.KeyID())
	if _, member := trust.roster.Members()[own]; member {
		return
	}
	if attempt := trust.joining; attempt.ID != "" && time.Now().Before(attempt.Expires) {
		return
	}
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil || directory.Member {
		return
	}
	now := time.Now()
	if directory.Roster == "" && len(directory.Networks) == 0 {
		if !c.paidPlan() {
			return
		}
		c.autoCreateDesktopLocked(ctx, trust, directory, now)
		return
	}
	if trust.autoJoinFor == desktopSessionDigest(c.account.session.Token) {
		return
	}
	// startDesktopJoinLocked records the ask against this session on success, so
	// the automatic question is asked once per sign-in and "Not now" ends it.
	_ = c.startDesktopJoinLocked(ctx, trust, directory, now, "")
}

// autoCreateDesktopLocked names a new list by the computer's name; a taken name
// gets the next free number, bounded at ten tries. A create that meets another
// creator in the meantime is left to the next refresh, which then sees the list
// and asks to join it instead.
func (c *BrokerClient) autoCreateDesktopLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory, now time.Time) {
	base := ""
	if name, err := os.Hostname(); err == nil {
		name = strings.TrimSpace(name)
		if name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 96 {
			base = name
		}
	}
	if base == "" {
		_, base = accountInstallIdentity()
	}
	for number := 0; number < 10; number++ {
		name := base
		if number > 0 {
			name = fmt.Sprintf("%s %d", base, number+1)
		}
		err := c.createDesktopRosterLocked(ctx, trust, directory, name, "", now)
		if err == nil {
			return
		}
		var problem accountProblem
		if !errors.As(err, &problem) || problem.Code != "name_taken" {
			return
		}
		// The refused create left a local genesis the account never took; the
		// next free number starts from an empty roster.
		if rosterErr := c.saveDesktopTrustLocked(trust, broker.DesktopRoster{}, false); rosterErr != nil {
			return
		}
	}
}

// refreshDesktopTrustLocked never accepts an unsolicited genesis.
func (c *BrokerClient) refreshDesktopTrustLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory) error {
	current := trust.roster
	if trust.forked {
		return broker.ErrDesktopRosterFork
	}
	if current.ID() == "" || directory.Roster != current.ID() || !directory.Member {
		return broker.ErrDesktopRosterMoved
	}
	if directory.Seq < current.Sequence() {
		prefix, err := (broker.DesktopRoster{}).Accept(current.Entries()[:directory.Seq])
		if err != nil || prefix.Head() != directory.Head {
			if err := c.compareDesktopHeadLocked(ctx, trust, directory.Seq); err != nil {
				return err
			}
			return broker.ErrDesktopRosterMoved
		}
		pending, err := current.ReplayEntries(directory.Seq)
		if err != nil {
			return err
		}
		for _, sealed := range pending {
			if err := c.postDesktopEntryLocked(ctx, sealed, false); err != nil {
				return err
			}
		}
		return nil
	}
	if directory.Seq == current.Sequence() && directory.Head == current.Head() {
		return nil
	}
	// A valid entry branching earlier can have a different previous hash at
	// our head. Read the overlapping prefix before accepting an extension.
	if err := c.compareDesktopHeadLocked(ctx, trust, current.Sequence()); err != nil {
		return err
	}
	next, err := c.readDesktopExtension(ctx, current, directory)
	if err != nil {
		return err
	}
	return c.saveDesktopTrustLocked(trust, next, false)
}

func (c *BrokerClient) compareDesktopHeadLocked(ctx context.Context, trust *desktopTrust, seq int) error {
	for after := 0; after < seq; {
		page, err := c.desktopEntriesLocked(ctx, after)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return broker.ErrDesktopRosterEntry
		}
		overlap := page[:min(len(page), seq-after)]
		if err := trust.roster.ComparePage(after, overlap); err != nil {
			if errors.Is(err, broker.ErrDesktopRosterFork) {
				return errors.Join(err, c.saveDesktopTrustLocked(trust, trust.roster, true))
			}
			return err
		}
		after += len(overlap)
	}
	return nil
}

func (c *BrokerClient) createDesktopRosterLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory, name string, network string, now time.Time) error {
	if directory.Roster != "" || trust.forked {
		return broker.ErrDesktopRosterMoved
	}
	if trust.roster.Sequence() == 1 {
		// A lost create response can leave the local genesis ahead of the server.
		// Retrying publishes the same signed entry.
		member, own := trust.roster.Members()[hex.EncodeToString(c.identity.KeyID())]
		if own && member.Install == broker.DesktopIdentity(c.identity) && member.Control == broker.DesktopIdentity(trust.control) {
			return c.postDesktopEntryLocked(ctx, trust.roster.Entries()[0], false)
		}
	}
	if trust.roster.ID() != "" {
		return broker.ErrDesktopRosterMoved
	}
	kind, defaultName := accountInstallIdentity()
	if name == "" {
		name = defaultName
	}
	member := broker.NewDesktopMember(c.identity, trust.control, name, kind)
	entry, err := trust.roster.Sign(c.identity, broker.DesktopEntry{Type: "create", Member: &member, Network: network}, now)
	if err != nil {
		return err
	}
	next, err := trust.roster.Accept([]string{entry})
	if err != nil {
		return err
	}
	if err := c.saveDesktopTrustLocked(trust, next, false); err != nil {
		return err
	}
	return c.postDesktopEntryLocked(ctx, entry, false)
}

// moveDesktopLocked leaves this install's current network keeping its account and asks to join the named
// one. The join still needs a member of that network to admit it, as any join does.
func (c *BrokerClient) moveDesktopLocked(ctx context.Context, trust *desktopTrust, network string, now time.Time) error {
	own := hex.EncodeToString(c.identity.KeyID())
	if err := c.removeDesktopMemberLocked(ctx, trust, own, true); err != nil {
		return err
	}
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil {
		return err
	}
	return c.startDesktopJoinLocked(ctx, trust, directory, now, network)
}

// startDesktopNewNetworkLocked leaves this install's current network keeping its account and starts a new
// named network for it. The machine keeps the name the person gave it.
func (c *BrokerClient) startDesktopNewNetworkLocked(ctx context.Context, trust *desktopTrust, directory desktopDirectory, network string, now time.Time) error {
	own := hex.EncodeToString(c.identity.KeyID())
	name := ""
	if member, listed := trust.roster.Members()[own]; listed {
		name = member.Name
	}
	if err := c.removeDesktopMemberLocked(ctx, trust, own, true); err != nil {
		return err
	}
	fresh, err := c.desktopDirectoryLocked(ctx)
	if err != nil {
		return err
	}
	// The old list is history now: an empty local roster is what a create starts from.
	if err := c.saveDesktopTrustLocked(trust, broker.DesktopRoster{}, false); err != nil {
		return err
	}
	return c.createDesktopRosterLocked(ctx, trust, fresh, name, network, now)
}
