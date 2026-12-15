package broker

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// Check 4 of item 35e: a handshake that fails each listed way is recorded under its class, and
// `other` only for what the list does not cover.
func TestFailedHandshakeIsRecordedUnderItsClass35e(t *testing.T) {
	dialErr := func(inner error) error {
		return fmt.Errorf("broker dial: %w", &net.OpError{Op: "dial", Net: "tcp", Err: inner})
	}
	cases := []struct {
		name, step, class, code string
		err                     error
	}{
		{"broker refusal with its code", "hello", "refused", "auth_failed", &Problem{Code: "auth_failed", Fatal: true}},
		{"broker refusal, undocumented code", "hello", "refused", "", &Problem{Code: "not_a_documented_code"}},
		{"handshake abandoned", "hello", "timeout", "", errHandshakeAbandoned},
		{"dial bound ran out", "dial", "timeout", "", fmt.Errorf("broker dial timeout: %w", context.DeadlineExceeded)},
		{"network timeout", "dial", "timeout", "", dialErr(timeoutError{})},
		{"name lookup", "dial", "dns", "", dialErr(&net.DNSError{Err: "no such host", Name: "stand-in.invalid", IsNotFound: true})},
		{"connection refused", "dial", "refused", "", dialErr(os.NewSyscallError("connectex", syscall.ECONNREFUSED))},
		{"connection refused on windows", "dial", "refused", "", dialErr(os.NewSyscallError("connectex", wsaConnRefused))},
		{"tls", "tls", "tls", "", fmt.Errorf("broker dial: %w", x509.UnknownAuthorityError{})},
		{"tls by its words", "dial", "tls", "", errors.New("tls: handshake failure")},
		{"canceled", "hello", "canceled", "", context.Canceled},
		{"refused upgrade after the dial", "hello", "upgrade", "", websocket.ErrBadStatus},
		{"broken frame", "hello", "protocol", "", &websocket.ProtocolError{ErrorString: "bad frame"}},
		{"network unreachable after the dial", "hello", "connect", "", dialErr(errors.New("network is unreachable"))},
		// the document gives a failed dial five words: a dial that failed any other way is other
		{"network unreachable at the dial", "dial", "other", "", dialErr(errors.New("network is unreachable"))},
		{"refused upgrade at the dial", "dial", "other", "", websocket.ErrBadStatus},
		{"nothing the list covers", "hello", "other", "", errors.New("something new")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := failedHandshakeFields(tc.step, 120*time.Millisecond, tc.err, 3, 4*time.Second)
			if fields["outcome"] != "failed" || fields["error"] != tc.class || fields["step"] != tc.step || fields["attempt"] != 3 || fields["backoff_ms"] != int64(4000) || fields["elapsed_ms"] != int64(120) {
				t.Fatalf("fields = %v, want error %s", fields, tc.class)
			}
			if code, present := fields["code"]; tc.code == "" && present || tc.code != "" && code != tc.code {
				t.Fatalf("code = %v, want %q", code, tc.code)
			}
		})
	}
	if fields := failedHandshakeFields("hello", time.Second, errors.New("x"), 5000, 100*24*time.Hour); fields["attempt"] != 999 || fields["backoff_ms"] != int64(2147483647) {
		t.Fatalf("not saturated: %v", fields)
	}
	if fields := failedHandshakeFields("peer", time.Second, errHandshakeAbandoned, 2, time.Second); len(fields) != 2 {
		t.Fatalf("a peer handshake keeps its own record: %v", fields)
	}
}
