package broker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"harness/internal/direct"
)

// The LAN route (docs/direct-transport-v1.md § 13, item 3ct): the device opens a TCP
// connection to the PC's last known LAN address, proves it holds the pairing's device
// key, and the ordinary protocol-v1 Noise session runs on the connection. No broker takes
// part and nothing is announced on the network.

// RouteLAN is the route word for a session on the local network.
const RouteLAN = "lan"

const (
	lanCap          = "lan"
	lanMagic        = "agentb-lan/1"
	lanHelloDomain  = "agentb/lan-hello/v1"
	lanHelloMax     = 1024
	lanHelloLimit   = 5 * time.Second
	lanDialLimit    = 3 * time.Second
	lanHeadStart    = 250 * time.Millisecond // the LAN attempt's lead over the broker's
	lanOpening      = 8                      // connections still proving themselves
	lanMaxAddresses = 4
	lanProbeLimit   = 3 * time.Second
	lanWriteLimit   = 45 * time.Second // direct.LossAfter: a peer that takes nothing this long is gone
	lanQueueBytes   = 2 * direct.MaxMessageSize
)

type lanHello struct {
	Version   int    `json:"v"`
	PairingID string `json:"pairing_id"`
	KeyID     string `json:"key_id"`
	Accept    int    `json:"accept"`
	Signature string `json:"signature"`
}

type lanWelcome struct {
	Accept int `json:"accept"`
}

// lanProof is what the device signs: its own domain, so it is never a broker AUTH.
func lanProof(pairingID, agentKeyID, deviceKeyID, nonce []byte) []byte {
	return bytes.Join([][]byte{[]byte(lanHelloDomain), {0}, pairingID, agentKeyID, deviceKeyID, nonce}, nil)
}

// lanChannel is one TCP connection carrying the session's frames, each behind a four-byte
// big-endian length. Length zero is an answer to a ping; length one is a ping.
type lanChannel struct {
	connection net.Conn
	accept     int // the largest message the other end takes

	mu           sync.Mutex
	room         *sync.Cond
	queue        [][]byte
	queued       int
	closed       bool
	closedBy     string
	heard        time.Time
	sent, heard0 int
	reading      sync.Once
}

func newLANChannel(connection net.Conn, accept int) *lanChannel {
	if accept < direct.UnstatedMaxMessage {
		accept = direct.UnstatedMaxMessage
	}
	c := &lanChannel{connection: connection, accept: min(accept, direct.MaxMessageSize), heard: time.Now()}
	c.room = sync.NewCond(&c.mu)
	go c.write()
	return c
}

// Send queues one frame. A full queue makes it wait, except for an ACK, which the reader
// writes and so must never wait for the other end to read.
func (c *lanChannel) Send(frame []byte) error {
	if len(frame) > c.accept {
		return ErrOverPeerLimit
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for !c.closed && c.queued >= lanQueueBytes && !(len(frame) > 1 && frame[1] == FrameAck) {
		c.room.Wait()
	}
	return c.pushLocked(frame)
}

func (c *lanChannel) pushLocked(frame []byte) error {
	if c.closed {
		return direct.ErrRouteClosed
	}
	c.queue = append(c.queue, frame)
	c.queued += len(frame) + 4
	c.room.Broadcast()
	return nil
}

func (c *lanChannel) write() {
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && !c.closed {
			c.room.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return
		}
		frame := c.queue[0]
		c.queue[0] = nil
		c.queue = c.queue[1:]
		c.mu.Unlock()
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(frame)))
		_ = c.connection.SetWriteDeadline(time.Now().Add(lanWriteLimit))
		buffers := net.Buffers{size[:], frame}
		_, err := buffers.WriteTo(c.connection)
		c.mu.Lock()
		c.queued -= len(frame) + 4
		c.room.Broadcast()
		c.mu.Unlock()
		if err != nil {
			_ = c.closeBy(lanIOEnd("write", err))
			return
		}
	}
}

// Read marks the route alive on every piece that arrives, so one long message on a slow
// network is not taken for silence.
func (c *lanChannel) Read(into []byte) (int, error) {
	n, err := c.connection.Read(into)
	if n > 0 {
		c.mu.Lock()
		c.heard = time.Now()
		c.mu.Unlock()
	}
	return n, err
}

func lanReadEnd(err error) string {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "peer"
	}
	return lanIOEnd("read", err)
}

func lanIOEnd(step string, err error) string {
	var n net.Error
	switch {
	case errors.As(err, &n) && n.Timeout():
		return step + "_timeout"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.Errno(10054)):
		return step + "_reset"
	case errors.Is(err, syscall.ECONNABORTED), errors.Is(err, syscall.Errno(10053)):
		return step + "_aborted"
	case errors.Is(err, net.ErrClosed), errors.Is(err, io.ErrClosedPipe):
		return step + "_closed"
	case errors.Is(err, syscall.EPIPE):
		return step + "_broken_pipe"
	}
	return step + "_failed"
}

func (c *lanChannel) start(receive func([]byte)) {
	c.reading.Do(func() {
		go func() {
			end := "local"
			defer func() { _ = c.closeBy(end) }()
			for {
				var size [4]byte
				if _, err := io.ReadFull(c, size[:]); err != nil {
					end = lanReadEnd(err)
					return
				}
				length := binary.BigEndian.Uint32(size[:])
				if length > direct.MaxMessageSize {
					end = "read_oversize"
					return
				}
				frame := make([]byte, length)
				if _, err := io.ReadFull(c, frame); err != nil {
					end = lanReadEnd(err)
					return
				}
				switch length {
				case 0:
					c.mu.Lock()
					c.heard0++
					c.mu.Unlock()
				case 1:
					c.mu.Lock()
					if len(c.queue) < 64 {
						_ = c.pushLocked(nil)
					}
					c.mu.Unlock()
				default:
					receive(frame)
				}
			}
		}()
	})
}

func (c *lanChannel) WaitBuffered(ctx context.Context, limit uint64) error {
	defer context.AfterFunc(ctx, c.room.Broadcast)()
	c.mu.Lock()
	defer c.mu.Unlock()
	for !c.closed && ctx.Err() == nil && uint64(c.queued) >= limit {
		c.room.Wait()
	}
	if c.closed {
		return direct.ErrRouteClosed
	}
	return ctx.Err()
}

func (c *lanChannel) Keepalive() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent++
	return c.pushLocked([]byte{0})
}

func (c *lanChannel) Keepalives() (sent, heard int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent, c.heard0
}

func (c *lanChannel) PeerMax() int { return c.accept }

// Silent reports actual quiet time. A closed route is a separate loss signal.
func (c *lanChannel) Silent(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return now.Sub(c.heard)
}

func (c *lanChannel) closure() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closedBy
}

func (c *lanChannel) Close() error { return c.closeBy("local") }

func (c *lanChannel) closeBy(end string) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed, c.closedBy = true, end
	c.queue, c.queued = nil, 0
	c.room.Broadcast()
	c.mu.Unlock()
	return c.connection.Close()
}

func writeLAN(connection net.Conn, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = connection.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(raw))), raw...))
	return err
}

func readLAN(connection net.Conn, into any) error {
	var size [4]byte
	if _, err := io.ReadFull(connection, size[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length > lanHelloMax {
		return errors.New("lan: the opening is too long")
	}
	raw := make([]byte, length)
	if _, err := io.ReadFull(connection, raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// dialLAN opens the LAN route to the first of the addresses that answers as this PC.
func dialLAN(ctx context.Context, identity Identity, agent Pairing, addresses []string, accept int) (*lanChannel, error) {
	ctx, cancel := context.WithTimeout(ctx, lanDialLimit)
	defer cancel()
	addresses = addresses[:min(len(addresses), lanMaxAddresses)]
	opened := make(chan *lanChannel, len(addresses))
	for _, address := range addresses {
		go func() {
			channel, _ := openLAN(ctx, identity, agent, address, accept)
			opened <- channel
		}()
	}
	for left := len(addresses); left > 0; left-- {
		if channel := <-opened; channel != nil {
			go func() { // a second address of the same PC may have answered too
				for range left - 1 {
					if spare := <-opened; spare != nil {
						_ = spare.Close()
					}
				}
			}()
			return channel, nil
		}
	}
	return nil, errors.New("lan: the PC did not answer at its last known address")
}

func openLAN(ctx context.Context, identity Identity, agent Pairing, address string, accept int) (*lanChannel, error) {
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	opening := make([]byte, len(lanMagic)+32)
	var welcome lanWelcome
	if _, err = io.ReadFull(connection, opening); err == nil && string(opening[:len(lanMagic)]) != lanMagic {
		err = errors.New("lan: another service answered")
	}
	if err == nil {
		proof := lanProof(agent.PairingID, agent.DeviceKeyID, identity.KeyID(), opening[len(lanMagic):])
		err = writeLAN(connection, lanHello{Version: 1, PairingID: hexID(agent.PairingID), KeyID: hexID(identity.KeyID()), Accept: accept,
			Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(identity.SigningSeed), proof))})
	}
	if err == nil {
		err = readLAN(connection, &welcome)
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = connection.Close()
		return nil, err
	}
	return newLANChannel(connection, welcome.Accept), nil
}

// ServeLAN takes the paired device's LAN connections until ctx ends. A connection that
// does not prove the device key within five seconds is closed unanswered.
func (c *Client) ServeLAN(ctx context.Context, listener net.Listener) {
	defer context.AfterFunc(ctx, func() { _ = listener.Close() })()
	defer func() {
		if waiting := c.takeLAN(); waiting != nil {
			_ = waiting.Close()
		}
	}()
	type pending struct {
		net.Conn
		done    chan struct{}
		claimed atomic.Bool
	}
	var opening []*pending
	defer func() {
		for _, p := range opening {
			if !p.claimed.Swap(true) {
				_ = p.Close()
			}
			<-p.done
		}
	}()
	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if !lanPeer(connection.RemoteAddr()) {
			_ = connection.Close()
			continue
		}
		// Make room for a genuine phone even if all eight challenges went idle.
		// Wait for teardown before handing out a new challenge. A verified socket
		// is already owned by the session and cannot be displaced here.
		active := opening[:0]
		for _, p := range opening {
			select {
			case <-p.done:
			default:
				active = append(active, p)
			}
		}
		opening = active
		if len(opening) == lanOpening {
			oldest := opening[0]
			if !oldest.claimed.Swap(true) {
				_ = oldest.Close()
			}
			<-oldest.done
			opening = opening[1:]
		}
		p := &pending{Conn: connection, done: make(chan struct{})}
		opening = append(opening, p)
		go func() {
			defer close(p.done)
			_ = connection.SetDeadline(time.Now().Add(lanHelloLimit))
			accept, err := c.admitLAN(connection)
			if err != nil || ctx.Err() != nil || p.claimed.Swap(true) {
				_ = connection.Close()
				return
			}
			_ = connection.SetDeadline(time.Time{})
			c.lanArrived(newLANChannel(connection, accept))
		}()
	}
}

// lanPeer is an address of a local network: private, link-local or this machine.
func lanPeer(address net.Addr) bool {
	tcp, ok := address.(*net.TCPAddr)
	return ok && (tcp.IP.IsPrivate() || tcp.IP.IsLoopback() || tcp.IP.IsLinkLocalUnicast())
}

func (c *Client) admitLAN(connection net.Conn) (int, error) {
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return 0, err
	}
	if _, err := connection.Write(append([]byte(lanMagic), nonce...)); err != nil {
		return 0, err
	}
	var hello lanHello
	if err := readLAN(connection, &hello); err != nil {
		return 0, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(hello.Signature)
	if err != nil || hello.Version != 1 || hello.PairingID != hexID(c.pairing.PairingID) || hello.KeyID != hexID(c.pairing.DeviceKeyID) ||
		!ed25519.Verify(c.pairing.DeviceSigning, lanProof(c.pairing.PairingID, c.identity.KeyID(), c.pairing.DeviceKeyID, nonce), signature) {
		c.recordEvent("lan connection refused: not the paired phone")
		return 0, errors.New("lan: not the paired device")
	}
	return hello.Accept, writeLAN(connection, lanWelcome{Accept: direct.MaxMessageSize})
}

// lanArrived hands the reader a proven connection; a newer one replaces one still waiting.
func (c *Client) lanArrived(channel *lanChannel) {
	c.mu.Lock()
	old := c.lanNext
	c.lanNext = channel
	c.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	c.signalLAN()
}

func (c *Client) signalLAN() {
	select {
	case c.lanSignal <- struct{}{}:
	default:
	}
}

func (c *Client) takeLAN() *lanChannel {
	c.mu.Lock()
	defer c.mu.Unlock()
	channel := c.lanNext
	c.lanNext = nil
	return channel
}

// dialOrLAN dials the broker, and stops when the phone is already here on the LAN.
func (c *Client) dialOrLAN(ctx context.Context) (Transport, error) {
	type dialed struct {
		transport Transport
		err       error
	}
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan dialed, 1)
	go func() {
		transport, err := c.dial(attempt)
		result <- dialed{transport, err}
	}()
	for {
		select {
		case done := <-result:
			return done.transport, done.err
		case <-c.lanSignal:
		}
		c.mu.Lock()
		waiting := c.lanNext != nil
		c.mu.Unlock()
		if !waiting {
			continue // the signal of a connection already taken
		}
		c.signalLAN() // the attach loop takes it
		go func() {
			if done := <-result; done.transport != nil {
				_ = done.transport.Close(1000, "the phone is on the LAN")
			}
		}()
		return newAbsentBroker(), nil
	}
}

// attachLANs puts each LAN connection under this transport for as long as ctx lasts.
func (c *Client) attachLANs(ctx context.Context, route *routeTransport) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.lanSignal:
			if channel := c.takeLAN(); channel != nil {
				route.attachLAN(channel)
			}
		}
	}
}

// startLAN makes the LAN route this transport session's; units wait until it is pinned.
func (c *Client) startLAN(route *routeTransport) {
	c.endDirect()
	c.mu.Lock()
	c.directNow = &directState{route: route, decided: make(chan struct{}), started: c.now(), lan: true, relayFallback: true}
	c.mu.Unlock()
}

// pinLAN is the session ready on the LAN connection.
func (c *Client) pinLAN(route *routeTransport) {
	route.pin()
	c.mu.Lock()
	state := c.directNow
	c.lanPeer = c.session
	c.signalLANLocked()
	c.directMax = route.peerMax()
	took := c.now().Sub(state.started)
	c.routes.add(RouteLAN, took)
	c.mu.Unlock()
	close(state.decided)
	c.recordEvent("lan route pinned in " + took.Round(time.Millisecond).String())
}

// LANChanges wakes the owner after a route decision or a phone report.
func (c *Client) LANChanges() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lanChanges == nil {
		c.lanChanges = make(chan struct{}, 1)
	}
	return c.lanChanges
}

func (c *Client) signalLANLocked() {
	select {
	case c.lanChanges <- struct{}{}:
	default:
	}
}

func (c *Client) PhoneNetwork() (near, local, unreachable bool) {
	c.mu.Lock()
	s := c.directNow
	if s == nil || c.session == nil {
		c.mu.Unlock()
		return
	}
	pinned := s.route != nil && s.route.Pinned()
	attempt := s.attempt
	lan := s.lan
	recent := c.now().Sub(s.started) < 45*time.Second
	c.mu.Unlock()
	if lan {
		return pinned, pinned, false
	}
	if !pinned && !recent {
		return
	}
	near, local = attempt.PhoneNetwork()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.directNow != s || c.session == nil {
		return false, false, false
	}
	return near, pinned && local, near && c.lanFailed == c.session
}

// SetLANOffer updates the connected phone, including withdrawal of a
// previous block. The caller supplies a fixed word or an address list.
func (c *Client) SetLANOffer(list []string, blocked string) {
	if blocked != "firewall" && blocked != "public_network" {
		blocked = ""
	}
	if blocked != "" {
		list = nil
	}
	c.mu.Lock()
	c.lanAddresses = func() []string { return list }
	c.lanBlocked = blocked
	c.lanFailed = nil
	c.lanOffered = nil
	c.mu.Unlock()
	c.tellLAN()
}

func (c *Client) lanReport(session *Session, unit []byte) bool {
	if len(unit) > 128 || !bytes.Contains(unit, []byte("lan.unreachable")) {
		return false
	}
	var report struct {
		V    int
		Kind string
	}
	if json.Unmarshal(unit, &report) != nil || report.V != 1 || report.Kind != "lan.unreachable" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if session != nil && session == c.session && session == c.lanOffered && c.lanFailed != session {
		c.lanFailed = session
		c.signalLANLocked()
	}
	return true
}

// SetLANAddresses supplies the addresses for the current and future phone sessions.
// Replacing the supplier wakes the sender even when the phone is already connected.
func (c *Client) SetLANAddresses(addresses func() []string) {
	c.mu.Lock()
	c.lanAddresses = addresses
	c.lanBlocked = ""
	c.mu.Unlock()
	c.tellLAN()
}

type lanNotice struct {
	Version   int      `json:"v"`
	Kind      string   `json:"kind"`
	Addresses []string `json:"addresses"`
	Blocked   string   `json:"blocked,omitempty"`
}

const lanNoticePrefix = `{"v":1,"kind":"lan.address",`

func (c *Client) tellLAN() {
	select {
	case c.lanNotice <- struct{}{}:
	default:
	}
}

func (c *Client) sendLANNotices(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.lanNotice:
			c.sendLANNotice()
		}
	}
}

func (c *Client) sendLANNotice() {
	c.mu.Lock()
	addresses, session, blocked := c.lanAddresses, c.lanPeer, c.lanBlocked
	active := session != nil && session == c.session
	c.mu.Unlock()
	if !active || addresses == nil {
		return
	}
	list := addresses()
	if len(list) > lanMaxAddresses {
		list = list[:lanMaxAddresses]
	}
	unit, err := json.Marshal(lanNotice{Version: 1, Kind: "lan.address", Blocked: blocked, Addresses: append([]string{}, list...)})
	if err != nil {
		return
	}
	started := c.now()
	transport, id, err := c.live()
	if err == nil {
		err = c.send(id, unit, transport, deliverySend{session: session})
		if err == nil && len(list) > 0 {
			c.mu.Lock()
			if session == c.session && c.lanBlocked == "" {
				c.lanOffered = session
			}
			c.mu.Unlock()
		}
	}
	if err != nil {
		c.recordEvent(fmt.Sprintf("LAN notice failed step=dispatch class=delivery addresses=%d elapsed_ms=%d", len(list), max(0, c.now().Sub(started).Milliseconds())))
	}
}

// absentBroker stands where the broker connection goes while there is none.
type absentBroker struct {
	done chan struct{}
	once sync.Once
}

var errBrokerAbsent = errors.New("broker: not connected; the phone is on the LAN")

func newAbsentBroker() *absentBroker { return &absentBroker{done: make(chan struct{})} }

func (a *absentBroker) Send([]byte) error            { return errBrokerAbsent }
func (a *absentBroker) Generation() uint64           { return 0 }
func (a *absentBroker) DropData() [][]byte           { return nil }
func (a *absentBroker) SendFor(uint64, []byte) error { return errBrokerAbsent }
func (a *absentBroker) Close(int, string) error {
	a.once.Do(func() { close(a.done) })
	return nil
}
func (a *absentBroker) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-a.done:
	case <-ctx.Done():
	}
	return nil, errBrokerAbsent
}

// PhoneLogAddresses is read only by the paired PC's private writer.
func (c *Client) PhoneLogAddresses() (local, remote []netip.Addr) {
	c.mu.Lock()
	s := c.directNow
	if s == nil {
		c.mu.Unlock()
		return
	}
	a, route, lan := s.attempt, s.route, s.lan
	c.mu.Unlock()
	if !lan {
		return a.LogAddresses()
	}
	if route == nil {
		return
	}
	route.mu.Lock()
	defer route.mu.Unlock()
	if ch, ok := route.endpoint.(*lanChannel); ok {
		if v, ok := ch.connection.LocalAddr().(*net.TCPAddr); ok {
			local = append(local, v.AddrPort().Addr().Unmap())
		}
		if v, ok := ch.connection.RemoteAddr().(*net.TCPAddr); ok {
			remote = append(remote, v.AddrPort().Addr().Unmap())
		}
	}
	return
}
