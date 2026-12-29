package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
)

type TransportKind string

const (
	TransportDial      TransportKind = "dial"
	TransportConnected TransportKind = "connected"
	TransportStream    TransportKind = "stream"
)

type TransportError struct {
	Kind TransportKind
	Err  error
	// Item 381: what the attempt went out on and how long it waited with no byte back.
	Reused bool
	IdleMS int64
	WaitMS int64
}

// Cause is what ended the attempt, as a fixed word (item 381): timeout, canceled, reset,
// aborted, refused, closed or other.
func (e *TransportError) Cause() string {
	var timeout net.Error
	var errno syscall.Errno
	switch {
	case errors.Is(e.Err, context.Canceled):
		return "canceled"
	case errors.Is(e.Err, context.DeadlineExceeded) || errors.As(e.Err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.As(e.Err, &errno):
		switch errno {
		case 10054, 104: // WSAECONNRESET, ECONNRESET
			return "reset"
		case 10053, 103: // WSAECONNABORTED, ECONNABORTED
			return "aborted"
		case 10061, 111: // WSAECONNREFUSED, ECONNREFUSED
			return "refused"
		}
	case errors.Is(e.Err, io.EOF) || errors.Is(e.Err, io.ErrUnexpectedEOF):
		return "closed"
	}
	return "other"
}

func (e *TransportError) Error() string { return e.Err.Error() }
func (e *TransportError) Unwrap() error { return e.Err }

func TransportKindOf(err error) TransportKind {
	var transport *TransportError
	if errors.As(err, &transport) {
		return transport.Kind
	}
	return ""
}

type StreamFailureKind string

const (
	StreamEmpty          StreamFailureKind = "stream_empty"
	StreamFormat         StreamFailureKind = "stream_format"
	StreamInterrupted    StreamFailureKind = "stream_interrupted"
	StreamIncompleteCall StreamFailureKind = "incomplete_tool_call"
	StreamRefused        StreamFailureKind = "stream_refused"
)

// StreamFailure describes the failed response without retaining its body.
type StreamFailure struct {
	CallFault    *CallFault
	Kind         StreamFailureKind
	Status       int
	Media        string
	Bytes        int64
	Events       int
	End          string
	ProviderType string
	detail       string
	cause        error
}

func (e *StreamFailure) Error() string {
	if e.Status > 0 && e.Status != 200 {
		return fmt.Sprintf("chat stream HTTP %d: %s", e.Status, e.detail)
	}
	return e.detail
}
func (e *StreamFailure) Unwrap() error { return e.cause }

func (e *StreamFailure) RefusalMessage() string {
	if e.Kind != StreamRefused {
		return ""
	}
	return e.detail
}

func (e *StreamFailure) Transient() bool {
	return e != nil && (e.Kind == StreamEmpty || e.Kind == StreamInterrupted || e.Kind == StreamIncompleteCall)
}

func StreamFailureOf(err error) *StreamFailure {
	var failure *StreamFailure
	if errors.As(err, &failure) {
		return failure
	}
	return nil
}

// Diagnostic is suitable for the local log. The provider's refusal sentence
// is for the caller, and is deliberately absent from this record.
func (e *StreamFailure) Diagnostic(attempt int) string {
	return fmt.Sprintf("status=%d media=%s bytes=%d events=%d terminal=%s class=%s attempt=%d",
		e.Status, e.Media, e.Bytes, e.Events, e.End, e.Kind, attempt)
}
