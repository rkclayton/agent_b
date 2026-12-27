package broker

import (
	"context"
	"errors"
	"net"
	"syscall"

	"golang.org/x/net/websocket"
)

// handshakeErrorClass names why a handshake step failed, from the fixed list the telemetry
// document gives for link.handshake's `error` (item 35e): a broker refusal with its code, a
// connection the endpoint refused, a name that did not resolve, a TLS failure, a wait that
// ran out (the dial's own bound, or a handshake abandoned at its bound), a refused WebSocket
// upgrade, a frame that broke the protocol, a cancel, a connection that could not be made, and
// `other` only for what none of those covers. The second value is the broker's code, for
// `refused` only.
func handshakeErrorClass(step string, err error) (string, string) {
	var problem *Problem
	var dnsErr *net.DNSError
	var netErr net.Error
	var opErr *net.OpError
	var protocol *websocket.ProtocolError
	switch {
	case err == nil:
		return "other", ""
	case errors.As(err, &problem):
		return "refused", linkRefusalCode(err)
	case errors.Is(err, context.Canceled):
		return "canceled", ""
	case errors.Is(err, errHandshakeAbandoned), errors.Is(err, context.DeadlineExceeded):
		return "timeout", ""
	case errors.As(err, &dnsErr):
		return "dns", ""
	case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaConnRefused):
		return "refused", ""
	case step == "tls" || isTLSFailure(err):
		return "tls", ""
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout", ""
	case errors.Is(err, websocket.ErrBadStatus), errors.Is(err, errUpgradeRefused):
		return "upgrade", ""
	case errors.As(err, &protocol):
		return "protocol", ""
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return "connect", ""
	}
	return "other", ""
}

// wsaConnRefused is Windows' "connection refused" (WSAECONNREFUSED); syscall.ECONNREFUSED is
// not what a refused dial wraps there.
const wsaConnRefused = syscall.Errno(10061)
