package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"harness/internal/broker"
)

const desktopLinksPath = accountPath + "/links"

type desktopLinks struct {
	lifetime   context.Context
	changed    chan struct{}
	stopSocket context.CancelFunc
	hosts      map[string]*desktopLease
	window     *desktopWindow
	jobs       map[string]*desktopWindow
	addresses  map[string][]string
}

type desktopLease struct {
	purpose  atomic.Uint32
	job      atomic.Pointer[jobPipe]
	older    atomic.Bool
	ctx      context.Context
	cancel   context.CancelFunc
	client   *BrokerClient
	server   *Server
	link     broker.DesktopLinkTicket
	ticket   string
	send     func(desktopFrame) error
	removals chan desktopFrame
	synced   atomic.Bool
	expiry   *time.Timer
}

type desktopWindow struct {
	*desktopLease
	Handle  string `json:"handle"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	mu      sync.Mutex
	device  *broker.DeviceClient
	pending map[string]*desktopResponse
	route   string
	ready   chan struct{}
	once    sync.Once
}

func randomDesktopID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (l *desktopLease) allowed() bool {
	if l.ctx.Err() != nil || !l.client.paidPlan() {
		return false
	}
	switch l.purpose.Load() {
	case jobLease:
		return l.server.machineJobsOn()
	case windowLease:
		return l.server.ConfigSnapshot().AgentNetwork.DesktopEnabled
	}
	return l.server.machineLinksOn()
}

func (l *desktopLease) renew(link broker.DesktopLinkTicket, ticket string) {
	l.link, l.ticket = link, ticket
	if l.expiry != nil {
		l.expiry.Stop()
	}
	l.expiry = time.AfterFunc(time.Until(link.Expires), l.cancel)
}

func (c *BrokerClient) newDesktopLeaseLocked(server *Server, link broker.DesktopLinkTicket, ticket string) *desktopLease {
	ctx, cancel := context.WithCancel(c.account.links.lifetime)
	lease := &desktopLease{client: c, server: server, ctx: ctx, cancel: cancel, removals: make(chan desktopFrame, 1)}
	lease.renew(link, ticket)
	context.AfterFunc(ctx, func() { c.account.Lock(); lease.expiry.Stop(); c.account.Unlock() })
	return lease
}

// A signed removal also travels over every remaining open session. Never
// wait on the network under the account lock. If changes coalesce the peer
// asks for the missing suffix by answering with its own head.
func (c *BrokerClient) shareDesktopRemovalLocked(roster broker.DesktopRoster, entry string) {
	frame := desktopFrame{Kind: "desktop.roster", Seq: roster.Sequence(), Head: roster.Head(), Entries: []string{entry}}
	queue := func(l *desktopLease) {
		if !l.synced.Load() || l.ctx.Err() != nil {
			return
		}
		select {
		case <-l.removals:
		default:
		}
		l.removals <- frame
	}
	for _, l := range c.account.links.hosts {
		queue(l)
	}
	if d := c.account.links.window; d != nil {
		queue(d.desktopLease)
	}
	for _, job := range c.account.links.jobs {
		queue(job.desktopLease)
	}
}

func (l *desktopLease) sendRemovals() {
	for {
		select {
		case <-l.ctx.Done():
			return
		case frame := <-l.removals:
			if l.send(frame) != nil {
				l.cancel()
				return
			}
		}
	}
}

func (c *BrokerClient) verifyLinkLocked(ticket string) (broker.DesktopLinkTicket, broker.Pairing, error) {
	a := &c.account
	if !c.paidPlan() || a.session.Token == "" || a.desktop.forked || a.links.lifetime == nil || a.links.lifetime.Err() != nil {
		return broker.DesktopLinkTicket{}, broker.Pairing{}, broker.ErrDesktopTicket
	}
	return a.desktop.roster.DesktopPairing(ticket, hex.EncodeToString(c.identity.KeyID()), c.lan.ticketKey, time.Now())
}

// On every Noise session compare signed histories before accepting operations.
// Send the missing suffix, or the conflicting signed entry for a fork check.
func (l *desktopLease) reconcile(f desktopFrame) (desktopFrame, bool, error) {
	c := l.client
	c.account.Lock()
	defer c.account.Unlock()
	trust := &c.account.desktop
	roster := trust.roster
	if !l.allowed() || f.Seq < 0 || f.Seq > broker.DesktopRosterLimit || len(f.Entries) > broker.DesktopRosterLimit {
		return desktopFrame{}, false, broker.ErrDesktopTicket
	}
	if len(f.Entries) > 0 {
		after := f.Seq - len(f.Entries)
		if after > roster.Sequence() {
			return desktopFrame{Kind: "desktop.roster", Seq: roster.Sequence(), Head: roster.Head()}, false, nil
		}
		if after < 0 {
			return desktopFrame{}, false, broker.ErrDesktopRosterMoved
		}
		overlap := min(roster.Sequence()-after, len(f.Entries))
		if overlap > 0 {
			if err := roster.ComparePage(after, f.Entries[:overlap]); err != nil {
				if errors.Is(err, broker.ErrDesktopRosterFork) {
					_ = c.saveDesktopTrustLocked(trust, roster, true)
				}
				return desktopFrame{}, false, err
			}
		}
		if overlap < len(f.Entries) {
			next, err := roster.Accept(f.Entries[overlap:])
			if err != nil || next.Head() != f.Head {
				return desktopFrame{}, false, broker.ErrDesktopRosterEntry
			}
			if err = c.saveDesktopTrustLocked(trust, next, false); err != nil {
				return desktopFrame{}, false, err
			}
			roster = next
		}
	}
	if _, _, err := c.verifyLinkLocked(l.ticket); err != nil {
		return desktopFrame{}, false, err
	}
	own := desktopFrame{Kind: "desktop.roster", Seq: roster.Sequence(), Head: roster.Head()}
	equal := f.Seq == own.Seq && f.Head == own.Head
	if !equal && f.Seq > 0 && f.Seq <= own.Seq {
		own.Entries = roster.Entries()[f.Seq-1:]
	}
	return own, equal, nil
}

func (d *desktopWindow) sync(f desktopFrame) {
	if d.purpose.Load() == jobLease && f.Purpose != jobProtocol {
		d.older.Store(true)
		d.cancel()
		return
	}
	answer, equal, err := d.reconcile(f)
	if err != nil {
		d.cancel()
		return
	}
	if equal && len(f.Entries) == 0 {
		d.synced.Store(true)
		if d.purpose.Load() == jobLease {
			d.attachJob(d.device.Route)
		}
		d.once.Do(func() { close(d.ready) })
		return
	}
	if d.send(d.ctx, answer) != nil {
		d.cancel()
	}
}

func (c *BrokerClient) invalidateDesktopLinksLocked() {
	a := &c.account
	check := func(l *desktopLease) {
		if _, _, err := c.verifyLinkLocked(l.ticket); err != nil || !l.allowed() {
			l.cancel()
		}
	}
	for _, l := range a.links.hosts {
		check(l)
	}
	if d := a.links.window; d != nil {
		check(d.desktopLease)
	}
	for _, job := range a.links.jobs {
		check(job.desktopLease)
	}
	c.revokeMachineJobsLocked()
}

func (a *accountClient) endDesktopLinksLocked() {
	if a.links.stopSocket != nil {
		a.links.stopSocket()
		a.links.stopSocket = nil
	}
	if a.links.window != nil {
		a.links.window.cancel()
		a.links.window = nil
	}
	for _, h := range a.links.hosts {
		h.cancel()
	}
	for _, job := range a.links.jobs {
		job.cancel()
	}
	a.links.jobs = nil
	a.links.hosts = nil
	a.links.addresses = nil
}

// Polling and broker change hints share the account's serialized request
// sequence. An install without a paired phone also needs a presence socket.
func (c *BrokerClient) refreshDesktopLinksLocked(ctx context.Context) {
	a := &c.account
	links := &a.links
	c.mu.Lock()
	server, socket := c.server, c.install
	c.mu.Unlock()
	own := hex.EncodeToString(c.identity.KeyID())
	_, member := a.desktop.roster.Members()[own]
	if server == nil || !c.paidPlan() || a.session.Token == "" || !server.machineLinksOn() || a.desktop.forked || !member || ctx.Err() != nil {
		a.endDesktopLinksLocked()
		return
	}
	if socket != nil {
		select {
		case <-socket.Done():
			socket = nil
		default:
		}
	}
	if socket == nil || links.stopSocket == nil {
		if links.stopSocket != nil {
			links.stopSocket()
		}
		changed := links.changed
		opening, finish := context.WithTimeout(ctx, accountHTTP.Timeout)
		var err error
		socket, err = broker.OpenInstallSocket(opening, c.identity, c.dial, func() {
			select {
			case changed <- struct{}{}:
			default:
			}
		})
		finish()
		if err != nil {
			return
		}
		lifetime, stop := context.WithCancel(ctx)
		links.stopSocket = stop
		c.mu.Lock()
		c.install = socket
		var phone *broker.Pairing
		if c.client != nil && c.pairing != nil {
			p := *c.pairing
			phone = &p
		}
		c.mu.Unlock()
		go func() {
			_ = socket.Serve(lifetime)
			c.mu.Lock()
			if c.install == socket {
				c.install = nil
			}
			c.mu.Unlock()
		}()
		if phone != nil {
			c.startSession(*phone)
		}
	}
	var result struct {
		Links []struct {
			Ticket string `json:"ticket"`
		} `json:"links"`
	}
	if err := c.accountRequest(ctx, http.MethodGet, desktopLinksPath, nil, &result, true); err != nil {
		return
	}
	if links.hosts == nil {
		links.hosts = make(map[string]*desktopLease)
	}
	seen := map[string]bool{}
	for _, v := range result.Links {
		link, pair, err := c.verifyLinkLocked(v.Ticket)
		if err != nil || seen[link.Pairing] {
			continue
		}
		if link.Host != own {
			if d := links.jobs[link.Host]; d != nil && d.ctx.Err() == nil && d.link.Pairing == link.Pairing {
				d.renew(link, v.Ticket)
				seen[link.Pairing] = true
			}
			if d := links.window; d != nil && d.ctx.Err() == nil && d.link.Pairing == link.Pairing && d.ID == link.Host {
				d.renew(link, v.Ticket)
				seen[link.Pairing] = true
			}
			continue
		}
		if prior := links.hosts[link.Pairing]; prior != nil && prior.ctx.Err() == nil {
			if prior.link.Control != link.Control || prior.link.Opener != link.Opener {
				continue
			}
			prior.renew(link, v.Ticket)
		} else {
			lease := c.newDesktopLeaseLocked(server, link, v.Ticket)
			links.hosts[link.Pairing] = lease
			c.startDesktopHost(lease, pair)
		}
		seen[link.Pairing] = true
	}
	for id, h := range links.hosts {
		if !seen[id] {
			h.cancel()
			delete(links.hosts, id)
		}
	}
	for id, job := range links.jobs {
		if !seen[job.link.Pairing] || job.ctx.Err() != nil {
			job.cancel()
			delete(links.jobs, id)
		}
	}
	if d := links.window; d != nil && !seen[d.link.Pairing] {
		d.cancel()
		links.window = nil
	}
}

func (c *BrokerClient) startDesktopHost(l *desktopLease, pair broker.Pairing) {
	dial := func(ctx context.Context) (broker.Transport, error) {
		c.mu.Lock()
		socket := c.install
		c.mu.Unlock()
		if socket == nil || !l.allowed() {
			return nil, broker.ErrDesktopTicket
		}
		return socket.Lane(pair.PairingID, false)
	}
	host := &desktopHost{handler: l.server.routes(), allowed: func() bool { return l.synced.Load() && l.allowed() }}
	var sessionMu sync.Mutex
	var session context.Context
	var client *broker.Client
	client = broker.NewClient(c.identity, pair, dial, func(_ []byte, raw []byte) []byte {
		var f desktopFrame
		if json.Unmarshal(raw, &f) != nil {
			return nil
		}
		if f.Kind == "desktop.roster" {
			kind := uint32(windowLease)
			if f.Purpose == jobProtocol {
				kind = jobLease
			}
			if !l.purpose.CompareAndSwap(0, kind) && l.purpose.Load() != kind {
				return nil
			}
			response, equal, err := l.reconcile(f)
			if err != nil {
				l.cancel()
				return nil
			}
			l.synced.Store(equal)
			if l.send(response) != nil {
				l.cancel()
			} else if equal && kind == jobLease {
				l.attachJob(client.Route)
			}
			return nil
		}
		if l.purpose.Load() == jobLease {
			l.handleJob(f)
			return nil
		}
		if l.purpose.Load() != windowLease {
			return nil
		}
		sessionMu.Lock()
		current := session
		sessionMu.Unlock()
		if current != nil {
			host.receive(current, f)
		}
		return nil
	})
	l.send = func(f desktopFrame) error {
		if !l.allowed() {
			return broker.ErrDesktopTicket
		}
		if l.purpose.Load() == jobLease && f.Kind == "desktop.roster" {
			f.Purpose = jobProtocol
		}
		raw, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if l.purpose.Load() == jobLease && f.Kind == "part" {
			return client.DeliverWhenDirect(raw)
		}
		return client.Deliver(raw)
	}
	go l.sendRemovals()
	host.route, host.send = client.Route, l.send
	client.EnableDirect(c.stun)
	client.OnConnected(func(ctx context.Context) {
		sessionMu.Lock()
		session = ctx
		sessionMu.Unlock()
		<-ctx.Done()
		sessionMu.Lock()
		if session == ctx {
			session = nil
			l.synced.Store(false)
			l.job.Store(nil)
		}
		sessionMu.Unlock()
	})
	client.OnRefused(func(code, detail string) {
		if code == "revoked" || detail == "relay_needs_pro" {
			l.cancel()
		}
	})
	client.OnTelemetry(l.server.queueRunTelemetry)
	if c.lan.allowed != nil {
		go c.serveDesktopLAN(l.ctx, client)
	}
	go func() { defer l.cancel(); _ = client.Run(l.ctx) }()
}

// Phone consent covers this executable. A desktop link has no phone
// evidence, so close its port when the preferred network becomes Public.
func (c *BrokerClient) serveDesktopLAN(ctx context.Context, client *broker.Client) {
	var changes <-chan struct{}
	if c.lan.rules != nil && c.lan.changes != nil {
		var err error
		changes, err = c.lan.changes(ctx)
		if err != nil {
			c.recordPairing("LAN state=desktop_off step=subscribe class=os")
			return
		}
	}
	var listener net.Listener
	defer func() {
		if listener != nil {
			_ = listener.Close()
		}
	}()
	for ctx.Err() == nil {
		allowed, err := c.lan.allowed()
		if err != nil {
			c.recordPairing("LAN state=desktop_off step=firewall class=os")
		}
		if allowed && err == nil {
			if listener == nil {
				listener, err = net.Listen("tcp4", ":0")
				if err != nil {
					c.recordPairing("LAN state=desktop_off step=bind class=os")
				} else {
					go client.ServeLAN(ctx, listener)
				}
			}
			if listener != nil {
				port := listener.Addr().(*net.TCPAddr).Port
				client.SetLANAddresses(func() []string { return localAddresses(port) })
			}
		} else if listener != nil {
			_ = listener.Close()
			listener = nil
			client.SetLANOffer(nil, "")
		}
		select {
		case <-ctx.Done():
			return
		case <-changes:
		}
	}
}

func (s *Server) openDesktopLocked(ctx context.Context, c *BrokerClient, id string) (*desktopWindow, error) {
	return s.openMachineLinkLocked(ctx, c, id, false)
}
func (s *Server) openMachineLinkLocked(ctx context.Context, c *BrokerClient, id string, jobs bool) (*desktopWindow, error) {
	a := &c.account
	if !validDesktopKeyID(id) || !c.paidPlan() || (jobs && !s.machineJobsOn() || !jobs && !s.ConfigSnapshot().AgentNetwork.DesktopEnabled) || a.session.Token == "" {
		return nil, broker.ErrDesktopTicket
	}
	trust, err := c.desktopTrustLocked()
	if err != nil {
		return nil, err
	}
	directory, err := c.desktopDirectoryLocked(ctx)
	if err != nil || !directory.Member || c.refreshDesktopTrustLocked(ctx, trust, directory) != nil || trust.forked {
		return nil, broker.ErrDesktopTicket
	}
	host, ok := trust.roster.Members()[id]
	own := hex.EncodeToString(c.identity.KeyID())
	if !ok || host.Phone() || id == own {
		return nil, broker.ErrDesktopTicket
	}
	var result struct {
		Link struct {
			Ticket string `json:"ticket"`
		} `json:"link"`
	}
	if err = c.accountRequest(ctx, http.MethodPost, desktopLinksPath, map[string]string{"host_key_id": id}, &result, true); err != nil {
		return nil, err
	}
	link, pair, err := c.verifyLinkLocked(result.Link.Ticket)
	if err != nil || link.Host != id || link.Opener != own {
		return nil, broker.ErrDesktopTicket
	}
	if old := a.links.jobs[id]; old != nil && old.ctx.Err() == nil && old.link.Pairing == link.Pairing {
		if jobs {
			return old, nil
		}
		return nil, errors.New("This link is being used for jobs.")
	}
	if jobs && a.links.window != nil && a.links.window.ctx.Err() == nil && a.links.window.link.Pairing == link.Pairing {
		return nil, errors.New("This link is being used for a window.")
	}
	if old := a.links.window; !jobs && old != nil {
		old.cancel()
	}
	d := &desktopWindow{desktopLease: c.newDesktopLeaseLocked(s, link, result.Link.Ticket), Handle: randomDesktopID(), Name: host.Name, ID: id,
		device: broker.NewDeviceClient(trust.control, pair), pending: make(map[string]*desktopResponse), ready: make(chan struct{})}
	if jobs {
		d.purpose.Store(jobLease)
		d.Handle = ""
	} else {
		d.purpose.Store(windowLease)
	}
	d.desktopLease.send = func(f desktopFrame) error { return d.send(d.ctx, f) }
	go d.sendRemovals()
	d.device.EnableDirect(c.stun)
	d.device.OnTelemetry(s.queueRunTelemetry)
	d.device.OnRoute(func(route string) { d.mu.Lock(); d.route = route; d.mu.Unlock() })
	d.device.SetLAN(a.links.addresses[id], func(addresses []string) {
		a.Lock()
		defer a.Unlock()
		if (a.links.window == d || a.links.jobs[id] == d) && d.allowed() {
			if a.links.addresses == nil || len(a.links.addresses) >= 16 {
				a.links.addresses = map[string][]string{}
			}
			a.links.addresses[id] = addresses
		}
	})
	d.device.OnClosed(func(error) { d.cancel() })
	if jobs {
		if a.links.jobs == nil {
			a.links.jobs = map[string]*desktopWindow{}
		}
		a.links.jobs[id] = d
	} else {
		a.links.window = d
	}
	return d, nil
}

func (d *desktopWindow) connect(ctx context.Context) error {
	stop := context.AfterFunc(ctx, d.cancel)
	defer stop()
	err := d.device.Connect(d.ctx, d.client.dial, d.receive, func(event string) {
		if strings.HasPrefix(event, "session ") {
			d.synced.Store(false)
			d.job.Store(nil)
			go func() {
				head, _, err := d.reconcile(desktopFrame{})
				if err != nil || d.send(d.ctx, head) != nil {
					d.cancel()
				}
			}()
		}
	})
	if err != nil {
		d.cancel()
		return err
	}
	go func() { <-d.ctx.Done(); d.device.CloseAndDrop() }()
	select {
	case <-d.ready:
		return nil
	case <-ctx.Done():
		d.cancel()
		return ctx.Err()
	case <-d.ctx.Done():
		if d.older.Load() {
			return errJobVersion
		}
		return broker.ErrDesktopTicket
	}
}

func (s *Server) desktopWindowEndpoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, ok := s.brokerHost().(*BrokerClient)
	if !ok {
		writeError(w, 503, "Account service unavailable.", "desktop")
		return
	}
	a := &c.account
	if strings.HasPrefix(r.URL.Path, "/api/broker/desktop/window/") {
		handle, target, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/api/broker/desktop/window/"), "/")
		a.Lock()
		d := a.links.window
		a.Unlock()
		if d == nil || d.Handle != handle || !d.allowed() || !d.synced.Load() {
			writeError(w, 403, "Open the machine again.", "desktop")
			return
		}
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		d.forward(w, r, "/"+target)
		return
	}
	if r.Method != "POST" {
		method(w)
		return
	}
	var input struct {
		ID     string `json:"id"`
		Handle string `json:"handle"`
	}
	if !decode(w, r, &input) {
		return
	}
	a.Lock()
	if r.URL.Path == "/api/broker/desktop/close" {
		if d := a.links.window; d != nil && d.Handle == input.Handle {
			d.cancel()
			a.links.window = nil
		}
		a.Unlock()
		writeJSON(w, 200, true)
		return
	}
	d, err := s.openDesktopLocked(r.Context(), c, input.ID)
	a.Unlock()
	if err == nil {
		connect, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		err = d.connect(connect)
	}
	if err != nil {
		writeError(w, 409, "Could not open this machine. Check that it is online and linked.", "desktop")
		return
	}
	writeJSON(w, 200, map[string]string{"id": d.ID, "name": d.Name, "handle": d.Handle})
}
