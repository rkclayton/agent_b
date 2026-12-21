//go:build windows

package web

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRequireOperatorHTTPClientRejectsAgentBProcess(t *testing.T) {
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		result <- requireOperatorHTTPClient(request)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	response, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "descendants") {
			t.Fatalf("error=%v, want Agent_b descendant refusal", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal(fmt.Errorf("timed out waiting for client identity check"))
	}
}

func TestOperatorIdentityAllowsSameAccountOrInteractiveSession(t *testing.T) {
	for _, test := range []struct {
		name                           string
		clientSID, operatorSID         string
		clientSession, operatorSession uint32
		want                           bool
	}{
		{"same account", "S-1-5-21-1", "S-1-5-21-1", 2, 3, true},
		{"same session", "S-1-5-21-1", "S-1-5-21-2", 3, 3, true},
		{"other account and session", "S-1-5-21-1", "S-1-5-21-2", 2, 3, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := operatorIdentityAllowed(test.clientSID, test.operatorSID, test.clientSession, test.operatorSession); got != test.want {
				t.Fatalf("operatorIdentityAllowed()=%t, want %t", got, test.want)
			}
		})
	}
}

func TestRequireOperatorHTTPClientAcceptsExternalOperatorProcess(t *testing.T) {
	addressPath := filepath.Join(t.TempDir(), "address")
	command := exec.Command(os.Args[0], "-test.run=^TestOperatorRequestHelper$")
	command.Env = append(os.Environ(), "AGENTB_OPERATOR_REQUEST_HELPER=1", "AGENTB_OPERATOR_REQUEST_ADDRESS="+addressPath)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if command.ProcessState == nil {
			_ = command.Process.Kill()
			_, _ = command.Process.Wait()
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	var address []byte
	for time.Now().Before(deadline) {
		address, _ = os.ReadFile(addressPath)
		if len(address) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(address) == 0 {
		t.Fatal("helper did not publish its address")
	}
	response, err := http.Get("http://" + string(address))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", response.StatusCode, body)
	}
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorRequestHelper(t *testing.T) {
	if os.Getenv("AGENTB_OPERATOR_REQUEST_HELPER") != "1" {
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addressPath := os.Getenv("AGENTB_OPERATOR_REQUEST_ADDRESS")
	if err := os.WriteFile(addressPath, []byte(listener.Addr().String()), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := requireOperatorHTTPClient(request); err != nil {
			http.Error(writer, err.Error(), http.StatusForbidden)
		} else {
			writer.WriteHeader(http.StatusNoContent)
		}
		close(done)
	})}
	go func() { _ = server.Serve(listener) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal(fmt.Errorf("timed out waiting for parent request"))
	}
	_ = server.Close()
}

// Item 351 check 8: hosted CI once refused the parent test process as "Agent_b or one of
// its descendants". The parent cannot descend from its own child, so the walk had followed
// a stale parent id: Windows keeps an exited parent's id, and the child here had reused it.
// A parent created after its child is not its parent.
func TestAStaleParentIDIsNotAncestry351(t *testing.T) {
	// 300 is the helper; 100 is the test process, whose parent 50 exited and whose id
	// the helper reused — so 50's slot now reads as 300's.
	parents := map[uint32]uint32{100: 300, 300: 100}
	created := map[uint32]int64{100: 10, 300: 20}
	at := func(pid uint32) int64 { return created[pid] }
	if descendsFrom(100, 300, parents, at) {
		t.Fatal("a stale parent id made the parent a descendant of its child")
	}
	// a real descendant is still one
	if !descendsFrom(300, 100, parents, at) {
		t.Fatal("the child is no longer a descendant")
	}
	// an unreadable creation time keeps the link: the check only refuses more
	if !descendsFrom(100, 300, parents, func(uint32) int64 { return 0 }) {
		t.Fatal("an unreadable time dropped a link")
	}
}

// Item 3c1: the app window's browser is started by Agent_b, so its requests came from a
// descendant and every click on Permissions in the window was refused. A process under the
// window's browser is the person at the window; any other descendant is still refused.
func TestTheWindowsBrowserIsThePersonAndOtherChildrenAreNot3c1(t *testing.T) {
	result := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		result <- requireOperatorHTTPClient(request)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	defer SetWindowBrowserProcess(0)
	for _, window := range []bool{false, true} {
		command := exec.Command(os.Args[0], "-test.run=^TestOperatorClientHelper3c1$")
		command.Env = append(os.Environ(), "AGENTB_OPERATOR_CLIENT_URL="+server.URL)
		stdin, err := command.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		SetWindowBrowserProcess(0)
		if window {
			SetWindowBrowserProcess(uint32(command.Process.Pid))
		}
		_ = stdin.Close() // the child asks once the window's id is recorded
		var got error
		select {
		case got = <-result:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the child's request")
		}
		_ = command.Wait()
		if window && got != nil {
			t.Fatalf("a request from the window's browser was refused: %v", got)
		}
		if !window && (got == nil || !strings.Contains(got.Error(), "descendants")) {
			t.Fatalf("a command the agent ran was not refused: %v", got)
		}
	}
}

func TestOperatorClientHelper3c1(t *testing.T) {
	address := os.Getenv("AGENTB_OPERATOR_CLIENT_URL")
	if address == "" {
		return
	}
	_, _ = io.ReadAll(os.Stdin)
	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}
