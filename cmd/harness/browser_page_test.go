package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Edge's own dialog, listed first, refused the drawing written into it.
func TestTheDrawingPageIsNeverOneOfEdgesOwn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"type":"page","url":"edge://sync-confirmation-dialog/","webSocketDebuggerUrl":"ws://dialog"},{"type":"background_page","url":"chrome-extension://x/","webSocketDebuggerUrl":"ws://extension"},{"type":"page","url":"about:blank","webSocketDebuggerUrl":"ws://ours"}]`)
	}))
	defer server.Close()
	address, err := browserPageURL(context.Background(), server.Listener.Addr().(*net.TCPAddr).Port)
	if err != nil || address != "ws://ours" {
		t.Fatalf("address=%q err=%v", address, err)
	}
}
