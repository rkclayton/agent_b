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
	allowed    func() (bool, error)
	allow      func() error
	changes    func(context.Context) (<-chan struct{}, error)
	profile    func(context.Context) (string, error)
	listen     func(string, string) (net.Listener, error)
	state      string
	diagnostic string
	listener   net.Listener
	session    context.Context
	ticketURL  string // empty: this broker signs no tickets
	ticketKey  string
	planStore  *credential.Store
	plan       broker.PlanToken
	asking     sync.Mutex // one question to the server at a time
	asked      time.Time
}

// EnableLAN lets the paired phone connect on the local network. allowed says whether this
// program may listen without the system asking; allow is the person's own Allow button.
func (c *BrokerClient) EnableLAN(allowed func() (bool, error), allow func() error, changes func(context.Context) (<-chan struct{}, error), profile func(context.Context) (string, error)) {
	c.lan.allowed, c.lan.allow, c.lan.changes, c.lan.profile = allowed, allow, changes, profile
}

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

// listenLANLocked serves the current session's phone on the local network; the caller holds c.mu.
func (c *BrokerClient) listenLANLocked() {
	if c.lan.allowed == nil || c.client == nil || c.lan.listener != nil {
		return
	}
	started := time.Now()
	allowed, firewallErr := c.lan.allowed()
	if firewallErr != nil {
		c.recordLANStateLocked(lanFirewallUnreadable, "firewall", started)
	}
	if !allowed {
		c.lan.state = lanBlocked
		if firewallErr == nil {
			c.recordLANStateLocked(lanBlocked, "firewall", started)
		}
		return
	}
	listen := c.lan.listen
	if listen == nil {
		listen = net.Listen
	}
	started = time.Now()
	listener, err := listen("tcp4", ":"+strconv.Itoa(lanPort))
	if err != nil {
		listener, err = listen("tcp4", ":0")
	}
	if err != nil {
		c.lan.state = lanPortUnavailable
		c.recordLANStateLocked(lanPortUnavailable, "bind", started)
		return
	}
	port := listener.Addr().(*net.TCPAddr).Port
	c.lan.state, c.lan.listener = lanOn, listener
	if c.lan.profile == nil {
		c.recordLANStateLocked(lanOn, "bind", started)
	}
	ctx, client := c.lan.session, c.client
	go client.ServeLAN(ctx, listener)
	go c.watchLAN(ctx, client, port)
}

func (c *BrokerClient) recordLANStateLocked(state, step string, started time.Time) {
	if c.lan.diagnostic == state {
		return
	}
	c.lan.diagnostic = state
	c.recordPairing("LAN state=" + state + " step=" + step + " elapsed_ms=" + strconv.FormatInt(time.Since(started).Milliseconds(), 10))
}

func (c *BrokerClient) watchLAN(ctx context.Context, client *broker.Client, port int) {
	var changes <-chan struct{}
	if c.lan.changes != nil {
		var err error
		changes, err = c.lan.changes(ctx)
		if err != nil {
			c.recordPairing("LAN address watch failed step=subscribe class=os; checking periodically")
		}
	}
	probe := make(chan struct{}, 1)
	requestProfile := func() {
		select {
		case probe <- struct{}{}:
		default:
		}
	}
	if c.lan.profile != nil {
		go c.watchLANProfile(ctx, client, probe)
		requestProfile()
	}
	interval := time.Second
	if changes != nil {
		interval = 30 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var previous []string
	for {
		current := localAddresses(port)
		if !slices.Equal(previous, current) || previous == nil {
			// The callback is also read for later sessions. Each value is an
			// immutable snapshot, and the broker coalesces pending notices.
			client.SetLANAddresses(func() []string { return current })
			previous = current
		}
		select {
		case <-ctx.Done():
			return
		case <-changes:
			requestProfile()
		case <-tick.C:
		}
	}
}

func (c *BrokerClient) watchLANProfile(ctx context.Context, client *broker.Client, requested <-chan struct{}) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-requested:
		case <-tick.C:
		}
		started := time.Now()
		category, err := c.lan.profile(ctx)
		if ctx.Err() != nil {
			return
		}
		state := lanOn
		if err == nil && category == "Public" {
			state = lanPublicNetwork
		}
		c.mu.Lock()
		if c.client == client {
			c.lan.state = state
			diagnostic := state
			if err != nil {
				diagnostic = lanProfileUnreadable
			}
			c.recordLANStateLocked(diagnostic, "profile", started)
		}
		c.mu.Unlock()
	}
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

// AllowLAN is his Allow button: Windows asks for permission once.
func (c *BrokerClient) AllowLAN() error {
	if c.lan.allow == nil {
		return errors.New("the local network is not used by this build")
	}
	if err := c.lan.allow(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listenLANLocked()
	if c.lan.listener == nil {
		if c.lan.state == lanPortUnavailable {
			return errors.New("No local port was available. Check local network permissions and try again.")
		}
		if c.lan.diagnostic == lanFirewallUnreadable {
			return errors.New("Could not read Windows Firewall rules. Check firewall access and try again.")
		}
		return errors.New("Windows Firewall still blocks agent_b. Allow it on private networks and try again.")
	}
	return nil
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
