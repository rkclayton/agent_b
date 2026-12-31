package failure

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"strings"
	"testing"
)

func TestKnownAndUnclassifiedCauses(t *testing.T) {
	for err, want := range map[error]string{&net.DNSError{Err: "test"}: "dns", io.ErrUnexpectedEOF: "closed", fs.ErrPermission: "access", fs.ErrNotExist: "missing", errors.New("permission denied"): "unknown"} {
		wrapped := fmt.Errorf("operation: %w", err)
		if got := Code(wrapped); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	for status, want := range map[int]string{401: "denied", 404: "not_found", 503: "unavailable", 408: "timeout", 413: "too_large", 400: "bad_request"} {
		if c := HTTP(status); c.Class != want || c.Next == "" {
			t.Errorf("HTTP %d: %+v", status, c)
		}
	}
	err := errors.New("local diagnosis")
	msg := Lookup(Code(err)).Message("Chat (write)", err)
	for _, s := range []string{"Chat (write)", "local diagnosis", fmt.Sprintf("%T", err)} {
		if !strings.Contains(msg, s) {
			t.Fatal(msg)
		}
	}
}
