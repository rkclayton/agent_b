//go:build linux && cgo && linuxdesktop

package hostplatform

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestLinuxNativeWindowLifecycle(t *testing.T) {
	if os.Getenv("AGENTB_TEST_NATIVE_DESKTOP") != "1" {
		t.Skip("requires isolated virtual desktop")
	}
	if version, err := NativeWindowAvailable(); err != nil {
		t.Fatal(err)
	} else {
		t.Log("WebKitGTK", version)
	}
	loaded := make(chan struct{}, 1)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<title>Agent_b - Fixture</title><body>fixture</body>")
		select {
		case loaded <- struct{}{}:
		default:
		}
	}))
	defer fixture.Close()
	closed := make(chan error, 1)
	asked := make(chan struct{}, 1)
	profile := t.TempDir()
	// WebKit's network helper can finish flushing its cache after the GTK
	// window loop returns. Let that shutdown finish before TempDir's removal.
	t.Cleanup(func() {
		for deadline := time.Now().Add(5 * time.Second); ; {
			if err := os.RemoveAll(profile); err == nil {
				return
			} else if time.Now().After(deadline) {
				t.Errorf("remove closed WebKit profile: %v", err)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	go func() {
		closed <- RunNativeWindow(fixture.URL+"/chat", profile, "Agent_b", func() bool {
			select {
			case asked <- struct{}{}:
			default:
			}
			return false
		})
	}()
	defer NativeWindowAction("close-now", "")
	select {
	case <-loaded:
	case err := <-closed:
		t.Fatalf("window closed early: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("webview did not load fixture")
	}
	if !NativeWindowVisible() {
		t.Fatal("window not visible")
	}
	if !NativeWindowAction("close", "") {
		t.Fatal("close action unavailable")
	}
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("close guard was not called")
	}
	if !NativeWindowVisible() {
		t.Fatal("window closed despite guard")
	}
	if !NativeWindowAction("close-now", "") {
		t.Fatal("confirmed close unavailable")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("window did not close")
	}
}
