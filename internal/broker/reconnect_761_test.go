package broker

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

func TestBriefBrokerLinksKeepBackingOff761(t *testing.T) {
	agent, device, pairing := testPair(t)
	delays := []time.Duration{1, 2, 4, 8, 8, 1}
	links := make([]*scriptedBroker, len(delays))
	for i := range links {
		links[i] = newScriptedBroker(t, agent, device, pairing)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var elapsed atomic.Int64
	dials := 0
	c := NewClient(agent, pairing, func(context.Context) (Transport, error) {
		if dials >= len(links) {
			return nil, io.EOF
		}
		dials++
		return links[dials-1], nil
	}, nil)
	c.now = func() time.Time { return time.Unix(0, elapsed.Load()) }
	waits := make(chan time.Duration, 1)
	next := make(chan time.Time)
	c.wait = func(d time.Duration) <-chan time.Time { waits <- d; return next }
	done := make(chan struct{})
	go func() { defer close(done); _ = c.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for i, link := range links {
		link.authenticate(t)
		link.push(FramePeer, peerPayload{PairingID: hexID(pairing.PairingID), Connected: false})
		held := 200 * time.Millisecond
		if i == len(links)-1 {
			held = time.Minute
		}
		elapsed.Add(int64(held))
		link.closeErr = io.EOF
		close(link.closed)
		select {
		case delay := <-waits:
			t.Log(held, delay)
			if delay != delays[i]*time.Second {
				t.Fatal(i, delay)
			}
			if i < len(links)-1 {
				select {
				case next <- c.now():
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
