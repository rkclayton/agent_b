package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"harness/internal/direct"
)

// planAskLimit bounds asking the server for the plan before one is refused.
const planAskLimit = 10 * time.Second

// deviceLAN is the device's side of the LAN route and of its plan token (item 3ct).
type deviceLAN struct {
	addresses []string // the PC's, last told
	learned   func([]string)
	blocked   func(string)
	skipUntil time.Time            // a LAN connection that opened no session is not tried again at once
	push      *pushRegisterPayload // sent when the broker comes under a LAN route
	dial      Dialer
	plan      PlanToken
	renewed   func(string) // told a plan token this client fetched itself
}

// SetLAN gives the PC's last known LAN addresses ("host:port") for this pairing, and learned
// is called when the PC tells others, inside the encrypted session, for the app to keep
// with the pairing. The LAN is tried first on every Connect; EnableDirect turns it on.
func (d *DeviceClient) SetLAN(addresses []string, learned func([]string)) {
	d.mu.Lock()
	d.lan.addresses, d.lan.learned = lanAddresses(addresses), learned
	d.mu.Unlock()
}

const (
	LANBlockedFirewall      = "firewall"
	LANBlockedPublicNetwork = "public_network"
)

// OnLANBlocked reports each encrypted LAN notice, including live changes.
// An empty string clears a previous block. Pass nil to unregister.
func (d *DeviceClient) OnLANBlocked(f func(string)) {
	d.mu.Lock()
	d.lan.blocked = f
	d.mu.Unlock()
}

// SetPlanToken gives this device's plan token (FetchPlanToken). While it has expired
// Connect returns ErrPlanExpired; a free plan's link ends with ErrRelayNeedsPro when
// neither the LAN nor a direct route opened. A device without one is not limited.
func (d *DeviceClient) SetPlanToken(token string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	plan, err := ReadPlanToken(token, d.identity.KeyID(), d.tickets.key())
	if err == nil {
		d.lan.plan = plan
	}
	return err
}

// OnPlanToken is given each plan token this client fetches for itself, for the app to keep.
func (d *DeviceClient) OnPlanToken(renewed func(string)) {
	d.mu.Lock()
	d.lan.renewed = renewed
	d.mu.Unlock()
}

// freshPlan asks the server for this device's plan now. A plan that would refuse something
// is asked for once more first: it may have changed since the held token was signed.
func (d *DeviceClient) freshPlan(ctx context.Context) (PlanToken, bool) {
	d.mu.Lock()
	base, renewed := d.tickets.Base, d.lan.renewed
	d.mu.Unlock()
	if base == "" {
		return PlanToken{}, false
	}
	token, err := FetchPlanToken(ctx, base, d.identity)
	if err != nil || d.SetPlanToken(token) != nil {
		return PlanToken{}, false
	}
	if renewed != nil {
		renewed(token)
	}
	plan, known := d.planToken()
	return plan, known
}

func (d *DeviceClient) planToken() (plan PlanToken, known bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lan.plan, d.lan.plan.Plan != ""
}

// lanAddresses keeps the entries that name a local address and a port.
func lanAddresses(list []string) []string {
	kept := []string{}
	for _, entry := range list {
		if address, err := net.ResolveTCPAddr("tcp", entry); err == nil && address.Port != 0 && net.ParseIP(hostPart(entry)) != nil && lanPeer(address) && len(kept) < lanMaxAddresses {
			kept = append(kept, entry)
		}
	}
	return kept
}

func hostPart(entry string) string {
	host, _, _ := net.SplitHostPort(entry)
	return host
}

func (d *DeviceClient) learnLAN(plaintext []byte) bool {
	if !bytes.HasPrefix(plaintext, []byte(lanNoticePrefix)) {
		return false
	}
	var notice lanNotice
	if json.Unmarshal(plaintext, &notice) != nil {
		return true
	}
	addresses := lanAddresses(notice.Addresses)
	d.mu.Lock()
	d.lan.addresses = addresses
	learned, blocked := d.lan.learned, d.lan.blocked
	d.mu.Unlock()
	if learned != nil {
		learned(addresses)
	}
	if blocked != nil {
		reason := notice.Blocked
		if len(addresses) > 0 || (reason != LANBlockedFirewall && reason != LANBlockedPublicNetwork) {
			reason = ""
		}
		blocked(reason)
	}
	return true
}

type brokerOpened struct {
	transport    Transport
	connectionID string
	err          error
}

// openBroker is one authenticated broker connection for this pairing.
func (d *DeviceClient) openBroker(ctx context.Context, dial Dialer, pairID []byte) brokerOpened {
	t, err := d.dialDevice(ctx, dial)
	if err != nil {
		return brokerOpened{err: err}
	}
	started := d.now()
	connectionID, err := d.authenticate(ctx, t)
	if err != nil {
		d.reportHandshake("hello", started, err)
	} else if len(pairID) == 16 {
		peerStarted := d.now()
		if err = deviceSend(t, FramePeerQuery, peerQueryPayload{PairingID: hexID(pairID)}); err != nil {
			d.reportHandshake("peer", peerStarted, err)
		}
	}
	if err != nil {
		_ = t.Close(1000, "auth failed")
		return brokerOpened{err: err}
	}
	return brokerOpened{transport: t, connectionID: connectionID}
}

// open starts the LAN attempt, and the broker's a quarter of a second behind it; the first
// that is ready carries the link. background, when set, brings the broker under a LAN route.
func (d *DeviceClient) open(ctx context.Context, dial Dialer, pairID []byte) (t Transport, connectionID string, background func(), err error) {
	plan, known := d.planToken()
	if known && plan.Expired(d.now()) {
		if plan, known = d.freshPlan(ctx); !known || plan.Expired(d.now()) {
			return nil, "", nil, ErrPlanExpired
		}
	}
	free := known && plan.Plan != "paid"
	d.mu.Lock()
	d.lan.dial = dial
	directOn, addresses, agent, accept := d.directOn, d.lan.addresses, d.agent, d.directAccept
	if d.now().Before(d.lan.skipUntil) || !directOn || len(pairID) != 16 {
		addresses = nil
	}
	d.mu.Unlock()
	if accept == 0 {
		accept = direct.MaxMessageSize
	}
	lanCtx, stopLAN := context.WithCancel(ctx)
	defer stopLAN()
	lan := make(chan *lanChannel, 1)
	lead := time.NewTimer(0)
	if len(addresses) > 0 {
		lead.Reset(lanHeadStart)
		go func() {
			channel, _ := dialLAN(lanCtx, d.identity, agent, addresses, accept)
			lan <- channel
		}()
	} else {
		lan = nil
	}
	defer lead.Stop()
	var broker chan brokerOpened
	startBroker := func() {
		if broker == nil {
			broker = make(chan brokerOpened, 1)
			go func() { broker <- d.openBroker(ctx, dial, pairID) }()
		}
	}
	var refused error
	var ready *brokerOpened
	for {
		select {
		case <-lead.C:
			startBroker()
		case channel := <-lan:
			lan = nil
			if channel == nil {
				if refused != nil {
					return nil, "", nil, refused
				}
				if ready != nil {
					if directOn {
						ready.transport = newRouteTransport(ready.transport)
					}
					return ready.transport, ready.connectionID, nil, nil
				}
				startBroker()
				continue
			}
			t = newRouteTransport(newAbsentBroker())
			route := asRoute(t)
			d.startLAN(ctx, route)
			route.attachLAN(channel)
			if ready != nil {
				broker <- *ready
			}
			return t, "", func() { d.brokerUnderLAN(ctx, route, broker) }, nil
		case opened := <-broker:
			if opened.err != nil {
				if lan == nil {
					return nil, "", nil, opened.err
				}
				refused = opened.err // the LAN may still answer
				continue
			}
			if lan != nil && free {
				ready = &opened // a Free link needs the LAN: let that attempt end first
				continue
			}
			if lan != nil {
				go func(late <-chan *lanChannel) {
					if channel := <-late; channel != nil {
						_ = channel.Close()
					}
				}(lan)
			}
			if directOn {
				opened.transport = newRouteTransport(opened.transport) // item 34d
			}
			return opened.transport, opened.connectionID, nil, nil
		}
	}
}

// startLAN makes the LAN route this link's; the PC runs the session on it.
func (d *DeviceClient) startLAN(ctx context.Context, route *routeTransport) {
	state := &deviceDirect{route: route, decided: make(chan struct{}), lan: true}
	d.mu.Lock()
	d.directNow = state
	d.mu.Unlock()
	go func() {
		select {
		case <-state.decided:
		case <-ctx.Done():
		case <-time.After(handshakeLimit):
			d.mu.Lock()
			d.lan.skipUntil = d.now().Add(time.Minute)
			d.mu.Unlock()
			route.fail(errors.New("lan: the PC opened no session"))
		}
	}()
}

// brokerUnderLAN connects the broker beneath a LAN route, for push registration, removal
// notices and the way back when the LAN is left. The link does not depend on it.
func (d *DeviceClient) brokerUnderLAN(ctx context.Context, route *routeTransport, first chan brokerOpened) {
	backoff := time.Second
	d.mu.Lock()
	dial, pairID := d.lan.dial, d.agent.PairingID
	d.mu.Unlock()
	for {
		var opened brokerOpened
		if first != nil {
			opened, first = <-first, nil
		} else {
			opened = d.openBroker(ctx, dial, pairID)
		}
		select {
		case <-route.stopped:
			if opened.transport != nil {
				_ = opened.transport.Close(1000, "done")
			}
			return
		default:
		}
		if opened.err == nil {
			route.replaceBroker(opened.transport)
			d.mu.Lock()
			if d.removal != nil && asRoute(d.link) == route {
				d.removal.connectionID = opened.connectionID
			}
			push := d.lan.push
			d.mu.Unlock()
			if push != nil {
				_ = deviceSend(opened.transport, FramePushRegister, *push)
			}
			return
		}
		var problem *Problem
		if errors.As(opened.err, &problem) && problem.Fatal {
			route.fail(problem)
			return
		}
		select {
		case <-route.stopped:
			return
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = nextReconnectBackoff(backoff, false)
	}
}

// sendPush registers now, or when the broker comes under a LAN route.
func (d *DeviceClient) sendPush(t Transport, payload pushRegisterPayload) error {
	d.mu.Lock()
	d.lan.push = &payload
	d.mu.Unlock()
	if route := asRoute(t); route != nil && route.onLAN() && route.absent() {
		return nil
	}
	return deviceSend(t, FramePushRegister, payload)
}

// settleRelay is a link left with the relay alone, every other attempt having ended. The
// plan decides whether it stays, and a held Free token only after the server says so again.
func (d *DeviceClient) settleRelay(route *routeTransport, changed func(string)) {
	stay := func() {
		if changed != nil {
			changed(RouteRelay)
		}
	}
	if plan, known := d.planToken(); !known || plan.Plan == "paid" {
		stay()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), planAskLimit)
		defer cancel()
		plan, known := d.freshPlan(ctx)
		select {
		case <-route.stopped:
			return
		default:
		}
		if route.Pinned() {
			return
		}
		if known && plan.Plan != "paid" {
			route.fail(ErrRelayNeedsPro)
			return
		}
		stay()
	}()
}

// watchPlan pauses an open link at the moment its plan token expires.
func (d *DeviceClient) watchPlan(serving context.Context, t Transport) {
	for {
		plan, known := d.planToken()
		if !known {
			return
		}
		if plan.Expired(time.Now()) {
			ask, cancel := context.WithTimeout(serving, planAskLimit)
			plan, known = d.freshPlan(ask)
			cancel()
			if serving.Err() != nil {
				return
			}
			if !known || plan.Expired(time.Now()) {
				break
			}
		}
		select {
		case <-serving.Done():
			return
		case <-time.After(time.Until(plan.Expires.Add(ticketClockSlack)) + time.Second):
		}
	}
	if route := asRoute(t); route != nil {
		route.fail(ErrPlanExpired)
	} else {
		_ = t.Close(1000, "plan expired")
	}
}
