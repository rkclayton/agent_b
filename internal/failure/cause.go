// Package failure keeps local explanations and their content-free reporting classes together.
package failure

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"syscall"
)

type Cause struct{ Class, Reason, Next string }

// Keys are local. Class uses the narrower vocabulary accepted for error and tool.result.
var causes = map[string]Cause{
	"timeout":   {"timeout", "connection timed out", "Check the connection and try again."},
	"cancelled": {"cancelled", "the request was cancelled", "Try again when ready."},
	"refused":   {"not_found", "connection refused", "Check the server address and that the service is running."},
	"dns":       {"not_found", "name not resolved", "Check the server name and network connection."},
	"hostname":  {"denied", "certificate not valid for this name", "Check the server name against its certificate."},
	"tls":       {"denied", "certificate not trusted", "Check the device clock and the server certificate."},
	"closed":    {"network", "the connection closed early", "Check the connection and try again."},
	"reset":     {"network", "the connection was reset", "Check the service and try again."},
	"aborted":   {"network", "the connection was aborted", "Check the connection and try again."},
	"network":   {"network", "the server could not be reached", "Check the network and server address."},
	"access":    {"denied", "access was denied", "Check the folder permissions and try again."},
	"missing":   {"not_found", "the file or folder was not found", "Check the location and try again."},
	"disk_full": {"unavailable", "the disk is full", "Free some space and try again."},
	"invalid":   {"invalid_args", "an argument is invalid", "Check the values and try again."},
	"parse":     {"parse", "the response could not be read", "Check the response format and try again."},
	"auth":      {"denied", "the server denied access", "Check sign-in and permissions."},
	"not_found": {"not_found", "the server could not find that resource", "Check the address."},
	"too_large": {"too_large", "the request is too large", "Send less data."},
	"busy":      {"unavailable", "the service is busy", "Wait a moment and try again."},
	"server":    {"unavailable", "the service could not complete the request", "Try again later."},
	"request":   {"bad_request", "the server rejected the request", "Check the address and request parameters."},
	"clock":     {"timeout", "This PC's clock is %d seconds %s.", "Turn on Set time automatically in Windows."},
	"unknown":   {"internal", "", "Check the local log for details."},
}

func Lookup(code string) Cause {
	c, ok := causes[code]
	if !ok {
		return causes["unknown"]
	}
	return c
}

func HTTP(status int) Cause {
	switch status {
	case 401, 403:
		return Lookup("auth")
	case 404, 410:
		return Lookup("not_found")
	case 408, 504:
		return Lookup("timeout")
	case 413:
		return Lookup("too_large")
	case 429:
		return Lookup("busy")
	}
	if status >= 500 {
		return Lookup("server")
	}
	return Lookup("request")
}

func Code(err error) string {
	var dns *net.DNSError
	var timeout net.Error
	var host x509.HostnameError
	var authority x509.UnknownAuthorityError
	var certificate x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	var op *net.OpError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.Errno(10061)):
		return "refused"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &host):
		return "hostname"
	case errors.As(err, &authority), errors.As(err, &certificate), errors.As(err, &verification):
		return "tls"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.Errno(10054)):
		return "reset"
	case errors.Is(err, syscall.ECONNABORTED), errors.Is(err, syscall.Errno(10053)):
		return "aborted"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed), errors.Is(err, io.ErrClosedPipe), errors.Is(err, syscall.EPIPE):
		return "closed"
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	case errors.Is(err, fs.ErrPermission):
		return "access"
	case errors.Is(err, syscall.ENOSPC):
		return "disk_full"
	case errors.Is(err, fs.ErrInvalid):
		return "invalid"
	case errors.As(err, &syntax), errors.As(err, &mismatch):
		return "parse"
	case errors.As(err, &op):
		return "network"
	}
	return "unknown"
}

func (c Cause) Message(operation string, err error) string {
	if c.Reason == "" {
		return fmt.Sprintf("%s: %v (%T). %s", operation, err, err, c.Next)
	}
	return operation + ": " + c.Reason + ". " + c.Next
}

func Clock(seconds int64) string {
	if seconds >= -20 && seconds <= 20 {
		return ""
	}
	direction := "ahead"
	if seconds < 0 {
		direction = "behind"
		seconds = -seconds
	}
	c := Lookup("clock")
	return fmt.Sprintf(c.Reason, seconds, direction) + " " + c.Next
}
