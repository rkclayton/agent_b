package broker

import (
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
)

func TestLANCloseReason847(t *testing.T) {
	for err, want := range map[error]string{io.EOF: "peer", net.ErrClosed: "read_closed", os.ErrDeadlineExceeded: "read_timeout", syscall.ECONNRESET: "read_reset", syscall.ECONNABORTED: "read_aborted"} {
		if got := lanReadEnd(fmt.Errorf("wrapped: %w", err)); got != want {
			t.Errorf("%s want %s", got, want)
		}
	}
	if got := lanIOEnd("write", os.ErrDeadlineExceeded); got != "write_timeout" {
		t.Fatal(got)
	}
}
