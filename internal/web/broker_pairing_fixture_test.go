package web

import (
	"context"
	"harness/internal/broker"
	"testing"
)

type pairingLogTransport struct {
	incoming chan []byte
	onSend   func(broker.Frame)
}

func (p *pairingLogTransport) Send(raw []byte) error {
	frame, err := broker.Decode(raw)
	if err == nil {
		p.onSend(frame)
	}
	return err
}
func (p *pairingLogTransport) Receive(ctx context.Context) ([]byte, error) {
	select {
	case raw := <-p.incoming:
		return raw, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (*pairingLogTransport) Close(int, string) error { return nil }

func encodedFrame(t *testing.T, kind byte, payload any) []byte {
	t.Helper()
	raw, err := broker.Encode(kind, payload)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
