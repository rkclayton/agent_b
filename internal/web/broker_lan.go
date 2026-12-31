package web

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"harness/internal/broker"
	"harness/internal/credential"
	"harness/internal/events"
	"harness/internal/failure"
)

// The PC's side of item 3ct: the LAN listener for the paired phone, the server's ticket
// before a new pairing is kept, and this PC's plan token.

// lanPort is tried first, so the address a phone keeps stays true across restarts.
const lanPort = 47831

const (
	planRenewAfter = 24 * time.Hour
	planLook       = time.Hour
	planRetry      = 5 * time.Minute // while paused
	planAskLimit   = 8 * time.Second
	planAskAgain   = 5 * time.Second // requests refused together share one answer
	ticketLimit    = 30 * time.Second
)

const pausedState = "paused"

const (
	lanOn                 = "on"
	lanBlocked            = "blocked"
	lanPublicNetwork      = "public_network"
	lanPortUnavailable    = "port_unavailable"
	lanOff                = ""
	lanFirewallUnreadable = "firewall_unreadable"
	lanProfileUnreadable  = "profile_unreadable"
)

type brokerLAN struct {
	rules                      func(string) (string, error)
	evidence                   func() (bool, bool, bool)
	grant                      sync.Mutex
	cancel                     context.CancelFunc
	networks, addresses        []string
	category, scope, blockWord string
	near, local, failed        bool
	allowed                    func() (bool, error)
	allow                      func() error
	changes                    func(context.Context) (<-chan struct{}, error)
	profile                    func(context.Context) (string, error)
	listen                     func(string, string) (net.Listener, error)
	state                      string
	diagnostic                 string
	listener                   net.Listener
	session                    context.Context
	ticketURL                  string // empty: this broker signs no tickets
	ticketKey                  string
	planStore                  *credential.Store
	plan                       broker.PlanToken
	asking                     sync.Mutex // one question to the server at a time
	asked                      time.Time
}

// EnableLAN lets the paired phone connect on the local network. allowed says whether this
// program may listen without the system asking; allow is the person's own Allow button.
func (c *BrokerClient) EnableLAN(allowed func() (bool, error), allow func() error, changes func(context.Context) (<-chan struct{}, error), profile func(context.Context) (string, error)) {
	c.lan.allowed, c.lan.allow, c.lan.changes, c.lan.profile = allowed, allow, changes, profile
}

func (c *BrokerClient) EnableLANRules(rules func(string) (string, error)) { c.lan.rules = rules }

// EnableTickets turns on the server's signed pairing tickets and plan tokens.
func (c *BrokerClient) EnableTickets(dataRoot string) {
	c.lan.ticketURL, c.lan.ticketKey = c.account.base, broker.ServerTicketKey
	store, err := credential.NewNamed(dataRoot, "broker-plan")
	if err != nil {
		return
	}
	c.lan.planStore = store
	if raw, err := store.Read(); err == nil {
		if plan, err := broker.ReadPlanToken(string(raw), c.identity.KeyID(), c.lan.ticketKey); err == nil {
			c.lan.plan = plan
		}
	}
}

// The session watches for route and address changes even while the port is closed.
func (c *BrokerClient) listenLANLocked() {
	if c.client == nil || c.lan.allowed == nil {
		return
	}
	c.refreshLANLocked(true)
	if c.lan.session != nil {
		go c.watchLAN(c.lan.session, c.client)
	}
}

func (c *BrokerClient) watchLAN(ctx context.Context, client *broker.Client) {
	var changes <-chan struct{}
	if c.lan.changes != nil {
		var err error
		changes, err = c.lan.changes(ctx)
		if err != nil {
			c.recordPairing("LAN address watch failed step=subscribe class=os; checking periodically")
		}
	}
	decisions := client.LANChanges()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		probe, fallback := false, false
		select {
		case <-ctx.Done():
			return
		case <-changes:
			probe = true
		case <-decisions:
			c.mu.Lock()
			if c.client == client && c.openChat != nil {
				c.openChat.journal.route(client)
			}
			c.mu.Unlock()
		case <-tick.C:
			// Poll addresses only as a fallback for systems without notifications.
			if changes == nil && c.lan.rules != nil {
				fallback = true
			}
		}
		c.mu.Lock()
		if ctx.Err() != nil || c.client != client {
			c.mu.Unlock()
			return
		}
		if fallback {
			probe = !slices.Equal(c.lan.networks, localAddresses(0))
		}
		c.refreshLANLocked(probe)
		c.mu.Unlock()
	}
}

func (c *BrokerClient) refreshLANLocked(probe bool) {
	l := &c.lan
	if c.client == nil || l.allowed == nil {
		return
	}
	started := time.Now()
	diagnostic := ""
	if probe {
		if l.profile != nil {
			category, err := l.profile(l.session)
			if err != nil {
				diagnostic = lanProfileUnreadable
			} else {
				l.category = category
			}
		}
		var err error
		if l.rules != nil {
			l.networks = localAddresses(0)
			l.scope, err = l.rules(l.category)
		} else {
			var ok bool
			ok, err = l.allowed()
			l.scope = "blocked"
			if ok {
				l.scope = "any"
			}
		}
		if err != nil {
			l.scope = lanFirewallUnreadable
			if diagnostic == "" {
				diagnostic = lanFirewallUnreadable
			}
		}
	}
	if l.evidence != nil {
		l.near, l.local, l.failed = l.evidence()
	} else {
		l.near, l.local, l.failed = c.client.PhoneNetwork()
	}
	c.applyLANLocked(started, diagnostic)
}

func (c *BrokerClient) closeLANLocked() {
	if c.lan.cancel != nil {
		c.lan.cancel()
		c.lan.cancel = nil
	}
	if c.lan.listener != nil {
		_ = c.lan.listener.Close()
		c.lan.listener = nil
	}
}

func (c *BrokerClient) applyLANLocked(started time.Time, diagnostic string) {
	l := &c.lan
	previous, wasNear := l.state, l.blockWord
	state, step := lanOn, "firewall"
	switch l.scope {
	case "any", "private_domain":
		if l.category == "Public" {
			switch {
			case l.rules == nil || l.scope == "private_domain":
				state = lanPublicNetwork
			case !l.near:
				state = "waiting"
			}
		}
	case "policy", "shielded", lanFirewallUnreadable:
		state = l.scope
	default:
		state = lanBlocked
	}
	if state != lanOn {
		c.closeLANLocked()
	} else if l.listener == nil {
		step = "bind"
		listen := l.listen
		if listen == nil {
			listen = net.Listen
		}
		listener, err := listen("tcp4", ":"+strconv.Itoa(lanPort))
		if err != nil {
			listener, err = listen("tcp4", ":0")
		}
		if err != nil {
			state = lanPortUnavailable
		} else {
			ctx, cancel := context.WithCancel(l.session)
			l.listener, l.cancel = listener, cancel
			go c.client.ServeLAN(ctx, listener)
		}
	}
	var addresses []string
	word := ""
	if l.listener != nil {
		addresses = localAddresses(l.listener.Addr().(*net.TCPAddr).Port)
		if l.failed && l.near {
			state = "unreachable"
			step = "phone"
		}
	} else if l.near && l.rules != nil {
		switch state {
		case lanBlocked, "policy", "shielded":
			word = "firewall"
		case lanPublicNetwork:
			word = "public_network"
		}
	}
	l.state = state
	if c.openChat != nil && (previous != state || !slices.Equal(l.addresses, addresses)) {
		c.openChat.journal.detail("lan state=%s addresses=%v", state, addresses)
	}
	if wasNear != word || !slices.Equal(addresses, l.addresses) {
		l.addresses, l.blockWord = addresses, word
		c.client.SetLANOffer(addresses, word)
		if word != "" {
			c.recordPairing("LAN state=nearby_blocked step=firewall reason=" + word + " count=1")
		}
	}
	if diagnostic != "" {
		c.recordLANStateLocked(diagnostic, "profile", started)
	} else if previous != state || l.diagnostic == "" || l.diagnostic == "off" {
		c.recordLANStateLocked(state, step, started)
	}
	if (previous != state || wasNear != word) && l.rules != nil && c.server != nil && c.server.bus != nil {
		c.server.bus.PublishTransient(events.New("lan.changed", "", "", map[string]any{"available": c.lanAdviceLocked() != ""}))
	}
}

func (c *BrokerClient) lanAdviceLocked() string {
	if c.lan.rules == nil || c.lan.blockWord == "" || c.pairing == nil || c.pairing.LANAdvice == "seen" {
		return ""
	}
	switch c.lan.state {
	case lanBlocked, lanPublicNetwork:
		if c.pairing.LANAdvice == "new" {
			return "new"
		}
		return "existing"
	}
	return ""
}

// Claiming is serialized across local windows. Save the answer with this
// pairing so dismissing the card never affects a replacement phone.
func (c *BrokerClient) claimLANAdvice() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kind := c.lanAdviceLocked()
	if kind == "" {
		return "", nil
	}
	next := *c.pairing
	next.LANAdvice = "seen"
	if err := c.savePairing(next); err != nil {
		return "", err
	}
	c.pairing.LANAdvice = next.LANAdvice
	return kind, nil
}

func (c *BrokerClient) recordLANStateLocked(state, step string, started time.Time) {
	if c.lan.diagnostic == state {
		return
	}
	c.lan.diagnostic = state
	c.recordPairing("LAN state=" + state + " step=" + step + " elapsed_ms=" + strconv.FormatInt(time.Since(started).Milliseconds(), 10))
}

// localAddresses are this PC's private IPv4 addresses with the port, the one that reaches
// the internet first: it is on the network a phone shares.
func localAddresses(port int) []string {
	first := ""
	// connecting a UDP socket sends nothing; it only picks the outgoing address
	if probe, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		first = probe.LocalAddr().(*net.UDPAddr).IP.String()
		_ = probe.Close()
	}
	addresses, _ := net.InterfaceAddrs()
	list := []string{}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil && network.IP.IsPrivate() {
			list = append(list, network.IP.String())
		}
	}
	sort.Slice(list, func(a, b int) bool {
		if (list[a] == first) != (list[b] == first) {
			return list[a] == first
		}
		return list[a] < list[b]
	})
	for i := range list {
		list[i] = net.JoinHostPort(list[i], strconv.Itoa(port))
	}
	return list
}

// AllowLAN runs only on the person's explicit Allow press.
func (c *BrokerClient) AllowLAN() error {
	if c.lan.allow == nil {
		return errors.New("the local network is not used by this build")
	}
	c.lan.grant.Lock()
	defer c.lan.grant.Unlock()
	c.mu.Lock()
	prior := c.lan.blockWord
	c.mu.Unlock()
	err := c.lan.allow()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshLANLocked(true)
	switch c.lan.state {
	case "policy":
		return errors.New("Your organisation’s policy blocks local connections.")
	case "shielded":
		return errors.New("Windows is set to block all incoming connections.")
	}
	if err != nil {
		return err
	}
	switch c.lan.state {
	case lanPortUnavailable:
		return errors.New("No local port was available. Check local network permissions and try again.")
	case lanFirewallUnreadable:
		return errors.New("Could not read Windows Firewall rules. Check firewall access and try again.")
	case lanOn, "waiting", "unreachable":
		if prior != "" {
			c.recordPairing("LAN state=resolved step=allow reason=" + prior + " count=1")
		}
		return nil
	case lanPublicNetwork:
		if c.lan.rules == nil {
			return nil
		}
	}
	return errors.New("Windows Firewall still blocks agent_b. Check local network permissions and try again.")
}

// askTicket tells the server of the new pair before PAIR_CONFIRM, so that on the Free plan
// it replaces the old pairing (item 3cy). It never holds the pairing up: a phone that asks
// for no ticket still pairs, and acceptPairing decides.
//
// The one refusal that ends it is a full plan, which acceptPairing would refuse as well.
func (c *BrokerClient) askTicket(peer []byte) error {
	if c.lan.ticketURL == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := broker.AskPairTicket(ctx, c.lan.ticketURL, c.identity, "agent", peer); err != nil {
		c.recordPairing("pairing ticket not asked before the confirm: " + refusalText(err))
		var problem *broker.Problem
		if errors.As(err, &problem) && problem.Code == "free_plan_limit" {
			return err
		}
	}
	return nil
}

// replacesPhone says that this PC's plan holds one phone and it has one.
func (c *BrokerClient) replacesPhone() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pairing != nil && c.lan.plan.Plan == "free"
}

// shownRoute is the status as Settings shows it: the relay is named only on the Pro plan,
// and only once it is the route that stays (operator, 2026-12-23).
func (c *BrokerClient) shownRoute(status broker.Status) broker.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if status.Route == broker.RouteLAN || status.Route == broker.RouteDirect && c.lan.local {
		status.Route = "local"
	}
	if status.Route == broker.RouteRelay && c.lan.plan.Plan != "paid" {
		status.Route = ""
	}
	return status
}

// pairingReplaced forgets a pairing that a newer one took the place of.
func (c *BrokerClient) pairingReplaced(old broker.Pairing) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pairing == nil || !bytes.Equal(c.pairing.PairingID, old.PairingID) {
		return false // the newer one is this PC's own
	}
	if c.forgetPhoneLocked(false) == nil {
		c.status.LastError = "Replaced by a newer pairing. Free holds one phone and one PC; Pro holds more"
	}
	c.recordPairing("outcome replaced by a newer pairing")
	return true
}

// keepUnlinked stops the account from linking this phone again by itself, across restarts:
// two PCs of one account would take it from each other forever.
func (c *BrokerClient) keepUnlinked(phone []byte) {
	a := &c.account
	a.Lock()
	defer a.Unlock()
	c.keepUnlinkedLocked(phone)
}

func (c *BrokerClient) keepUnlinkedLocked(phone []byte) {
	a := &c.account
	if a.session.Token == "" {
		return
	}
	a.session.Replaced = hex.EncodeToString(phone)
	if a.save() != nil {
		c.recordPairing("replaced: the account session could not be saved")
	}
}

// acceptPairing keeps a new pairing only with the server's signed ticket for this pair
// and a valid plan token; a pairing that is refused is taken back at the broker.
func (c *BrokerClient) acceptPairing(pairing broker.Pairing) error {
	if c.lan.ticketURL == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), ticketLimit)
	defer cancel()
	err := c.renewPlan(ctx)
	if err == nil {
		var ticket string
		if ticket, err = broker.FetchPairTicket(ctx, c.lan.ticketURL, c.identity, "agent", pairing.DeviceKeyID); err == nil {
			err = broker.CheckPairTicket(ticket, c.identity.KeyID(), pairing.DeviceKeyID, c.lan.ticketKey, time.Now())
		}
	}
	if err == nil {
		return nil
	}
	c.recordPairing("pairing ticket: " + refusalText(err))
	c.mu.Lock()
	_ = c.queuePhoneRemovalLocked(pairing.PairingID)
	c.mu.Unlock()
	var problem *broker.Problem
	if errors.As(err, &problem) && problem.Code == "free_plan_limit" {
		return errors.New(endedPlanLimit)
	}
	if errors.As(err, &problem) {
		_, message := pairingEnd(problem, broker.PairingOffer{})
		return errors.New(message)
	}
	return errors.New(failure.Lookup(failure.Code(err)).Message("Check pairing ticket", err))
}

// renewPlan fetches this PC's plan token when it is missing or a day old.
func (c *BrokerClient) renewPlan(ctx context.Context) error {
	c.mu.Lock()
	plan := c.lan.plan
	c.mu.Unlock()
	if plan.Plan != "" && !plan.Expired(time.Now()) && time.Since(plan.IssuedAt) < planRenewAfter {
		return nil
	}
	return c.fetchPlan(ctx)
}

// fetchPlan asks the server for this PC's plan token now and keeps it.
func (c *BrokerClient) fetchPlan(ctx context.Context) error {
	var plan broker.PlanToken
	token, err := broker.FetchPlanToken(ctx, c.lan.ticketURL, c.identity)
	if err == nil {
		plan, err = broker.ReadPlanToken(token, c.identity.KeyID(), c.lan.ticketKey)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.lan.plan = plan
	c.mu.Unlock()
	if c.lan.planStore != nil {
		return c.lan.planStore.Write([]byte(token))
	}
	return nil
}

// freshPaidPlan asks the server again before something is refused for the plan, so that a
// purchase counts at once. A server that cannot be asked refuses nothing.
func (c *BrokerClient) freshPaidPlan() bool {
	c.lan.asking.Lock()
	defer c.lan.asking.Unlock()
	if time.Since(c.lan.asked) > planAskAgain {
		ctx, cancel := context.WithTimeout(context.Background(), planAskLimit)
		defer cancel()
		if err := c.fetchPlan(ctx); err != nil {
			c.recordPairing("plan token not renewed before a refusal: " + refusalText(err))
			return true
		}
		c.lan.asked = time.Now()
	}
	return c.heldPaidPlan()
}

// planExpiredLocked: a token was held and has run out. A PC that never had one is not paused.
func (c *BrokerClient) planExpiredLocked() bool {
	return c.lan.plan.Plan != "" && c.lan.plan.Expired(time.Now())
}

// watchPlan renews the plan token quietly while a phone is paired, pauses the pairing when
// it has expired and lifts the pause when a renewal comes.
func (c *BrokerClient) watchPlan() {
	for {
		c.mu.Lock()
		paired := c.pairing != nil
		c.mu.Unlock()
		wait := planLook
		if paired {
			if err := c.renewPlan(context.Background()); err != nil {
				c.recordPairing("plan token not renewed: " + refusalText(err))
			}
			if c.applyPlan() {
				wait = planRetry
			}
		}
		time.Sleep(wait)
	}
}

// applyPlan pauses or resumes the paired session and reports whether it is paused.
func (c *BrokerClient) applyPlan() bool {
	c.mu.Lock()
	expired, running, pairing := c.planExpiredLocked(), c.client != nil, c.pairing
	if expired && running {
		c.stopSessionLocked()
		c.pausedLocked()
	}
	c.mu.Unlock()
	if !expired && !running && pairing != nil {
		c.startSession(*pairing)
	}
	return expired
}

func (c *BrokerClient) pausedLocked() {
	c.status = broker.Status{State: pausedState, LastError: broker.ErrPlanExpired.Error()}
}

// lanStatus is what Settings shows for the local network.
func (c *BrokerClient) lanStatus() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lan.state
}
