package broker

import "context"

// WatchConnection binds volatile media to one authenticated pinned session.
type WatchConnection struct {
	ctx     context.Context
	client  *Client
	session *Session
	route   string
}

func (c *Client) WatchLink(ctx context.Context) *WatchConnection {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	return &WatchConnection{ctx, c, session, c.Route()}
}
func (w *WatchConnection) Current() bool {
	if w.ctx.Err() != nil || w.session == nil || w.route != RouteLAN && w.route != RouteDirect {
		return false
	}
	w.client.mu.Lock()
	same := w.session == w.client.session
	w.client.mu.Unlock()
	return same && w.route == w.client.Route()
}
func (w *WatchConnection) Budget() int { return w.client.UnitBudget(true) }
func (w *WatchConnection) Send(ctx context.Context, parts [][]byte) error {
	c := w.client
	ack := make(chan struct{}, len(parts))
	for _, p := range parts {
		if !w.Current() || ctx.Err() != nil {
			return ErrDirectRouteRequired
		}
		tr, id, err := c.live()
		if err != nil {
			return err
		}
		if err = c.send(id, p, tr, deliverySend{liveOnly: true, session: w.session, acknowledged: func() { ack <- struct{}{} }}); err != nil {
			return err
		}
	}
	for range parts {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.ctx.Done():
			return w.ctx.Err()
		case <-ack:
		}
	}
	return nil
}
