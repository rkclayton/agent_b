package web

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"harness/internal/broker"
)

const (
	maxPendingPhoneRemovals = 128
	maxBrokerPairingRecord  = 8192
	phoneRemovalRetry       = 30 * time.Second
)

type pairingRemovals struct {
	pending  []string // only pairing IDs, in the protected pairing record
	wake     chan struct{}
	stop     context.CancelFunc
	done     <-chan struct{}
	dialDone <-chan struct{}
	closed   bool
}

func validPendingRemovals(pending []string) bool {
	if len(pending) > maxPendingPhoneRemovals {
		return false
	}
	for _, id := range pending {
		decoded, err := hex.DecodeString(id)
		if err != nil || len(decoded) != 16 {
			return false
		}
	}
	return true
}

// forgetPhoneLocked disconnects every local route before touching the store or broker.
func (c *BrokerClient) forgetPhoneLocked(notify bool) error {
	id := c.pairing.PairingID
	c.stopSessionLocked()
	c.pairing, c.device = nil, ""
	c.status = broker.Status{State: "not paired"}
	if c.server != nil {
		c.server.phone.Access.SetPeer("")
	}
	if !notify {
		id = nil
	}
	err := c.queuePhoneRemovalLocked(id)
	if err != nil {
		c.status.LastError = err.Error()
	}
	return err
}

// queuePhoneRemovalLocked also takes back a broker pairing that never became
// active locally, leaving any current phone's stored pairing intact.
func (c *BrokerClient) queuePhoneRemovalLocked(pairingID []byte) error {
	var queueErr error
	started := time.Now()
	if len(pairingID) == 16 {
		id := hex.EncodeToString(pairingID)
		if !slices.Contains(c.removals.pending, id) {
			if len(c.removals.pending) == maxPendingPhoneRemovals {
				queueErr = errors.New("The phone was disconnected. Its removal could not be saved for the broker.")
				c.recordPairing("PC removal step=queue result=full")
			} else {
				c.removals.pending = append(c.removals.pending, id)
			}
		}
	}
	if err := c.writeBrokerPairingState(c.pairing); err != nil {
		c.recordPairing("PC removal step=store result=unavailable elapsed_ms=" + strconv.FormatInt(time.Since(started).Milliseconds(), 10))
		queueErr = errors.New("The phone was disconnected. Its saved pairing could not be cleared.")
	}
	c.startPhoneRemovalWorkerLocked()
	if c.removals.wake != nil {
		select {
		case c.removals.wake <- struct{}{}:
		default:
		}
	}
	return queueErr
}

func (c *BrokerClient) startPhoneRemovalWorkerLocked() {
	if c.server == nil || c.removals.closed || c.removals.stop != nil || len(c.removals.pending) == 0 {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	wake, done := make(chan struct{}, 1), make(chan struct{})
	c.removals.stop, c.removals.wake, c.removals.done = stop, wake, done
	wake <- struct{}{}
	go func() {
		defer close(done)
		tick := time.NewTicker(phoneRemovalRetry)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-tick.C:
			}
			c.notifyWithoutActiveLink(ctx, true)
		}
	}()
}

func (c *BrokerClient) closePhoneRemovalWorker() {
	c.mu.Lock()
	c.removals.closed = true
	stop, done, dialDone := c.removals.stop, c.removals.done, c.removals.dialDone
	c.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
	if dialDone != nil {
		<-dialDone
	}
}

func (c *BrokerClient) notifyWithoutActiveLink(ctx context.Context, unpaired bool) {
	c.mu.Lock()
	if c.removals.closed || len(c.removals.pending) == 0 || (c.pairing == nil) != unpaired || c.cancel != nil || c.removals.dialDone != nil {
		c.mu.Unlock()
		return
	}
	done := make(chan struct{})
	c.removals.dialDone = done
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.removals.dialDone = nil
		close(done)
		c.mu.Unlock()
	}()
	c.notifyPendingRemovals(ctx)
}

// A standalone notification authenticates with the same PC key as pairing.
// Wait for it before dialing, because the broker keeps one link per key.
func (c *BrokerClient) waitPhoneRemovalDial(ctx context.Context) error {
	c.mu.Lock()
	done := c.removals.dialDone
	c.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

func (c *BrokerClient) dialPairedPhone(ctx context.Context) (broker.Transport, error) {
	if err := c.waitPhoneRemovalDial(ctx); err != nil {
		return nil, err
	}
	c.notifyWithoutActiveLink(ctx, false)
	c.mu.Lock()
	socket, pair := c.install, c.pairing
	c.mu.Unlock()
	if socket != nil && pair != nil {
		return socket.Lane(pair.PairingID, true)
	}
	return c.dial(ctx)
}

func (c *BrokerClient) notifyPendingRemovals(ctx context.Context) {
	for ctx.Err() == nil {
		c.mu.Lock()
		if c.removals.closed || len(c.removals.pending) == 0 {
			c.mu.Unlock()
			return
		}
		id := c.removals.pending[0]
		c.mu.Unlock()
		pairingID, err := hex.DecodeString(id)
		if err != nil || len(pairingID) != 16 || c.removePhone(ctx, pairingID) != nil {
			return
		}

		c.mu.Lock()
		pending := c.removals.pending
		c.removals.pending = pending[1:]
		if err := c.writeBrokerPairingState(c.pairing); err != nil {
			c.removals.pending = pending
			c.recordPairing("PC removal step=confirm result=store_unavailable")
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
	}
}
