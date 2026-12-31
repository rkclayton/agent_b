package llm

import (
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
)

func TestClosedRetryCause(t *testing.T) {
	for _, e := range []error{net.ErrClosed, io.ErrClosedPipe, syscall.EPIPE} {
		if got := (&TransportError{Err: fmt.Errorf("read: %w", e)}).Cause(); got != "closed" {
			t.Fatal(got)
		}
	}
}
