package direct

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// openPairStating opens a loopback route to a device that accepts deviceAccept bytes in
// one message. The agent is told the device accepts told (zero: what the device states).
func openPairStating(t *testing.T, deviceAccept, told int) (*Endpoint, *Endpoint, chan []byte, chan []byte) {
	t.Helper()
	agent, device, toAgent, toDevice := pairOfEndsAccepting(t, deviceAccept)
	agentLocal, err := agent.Local()
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, err := device.Local()
	if err != nil {
		t.Fatal(err)
	}
	if told != 0 {
		deviceLocal.MaxMessage = told
	}
	ctx, cancel := context.WithTimeout(context.Background(), SetupBudget)
	defer cancel()
	errs := make(chan error, 2)
	go func() { errs <- agent.Start(ctx, deviceLocal) }()
	go func() { errs <- device.Start(ctx, agentLocal) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("the route did not open: %v", err)
		}
	}
	return agent, device, toAgent, toDevice
}

// routeAlive is whether a small message still crosses agent to device.
func routeAlive(agent *Endpoint, toDevice chan []byte) bool {
	probe := []byte("still there")
	if agent.Send(probe) != nil {
		return false
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-toDevice:
			if bytes.Equal(got, probe) {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// Item 35s W0 (1): before this item the agent took every peer to accept 8 MiB + 6. A
// 6 MiB message to a device that accepts 5,242,880 then never arrives and the route is
// lost, as the iPhone's report found.
func TestW0ASixMiBMessageToAFiveMiBPeerIsLost35s(t *testing.T) {
	agent, device, _, toDevice := openPairStating(t, 5<<20, MaxMessageSize)
	defer agent.Close()
	defer device.Close()
	sent := make([]byte, 6<<20)
	_, _ = rand.Read(sent)
	sendErr := agent.Send(sent)
	arrived := false
	select {
	case got := <-toDevice:
		arrived = bytes.Equal(got, sent)
	case <-time.After(10 * time.Second):
	}
	alive := routeAlive(agent, toDevice)
	t.Logf("W0: send error %v; arrived %v; route alive after %v", sendErr, arrived, alive)
	if arrived {
		t.Fatal("a message over the device's limit arrived; the finding is not reproduced")
	}
}

// Item 35s check 3 (the route): the agent sends nothing over the limit the device states.
// A larger message is refused at the sender and the route stays up; one at the limit
// crosses whole.
func TestNothingOverTheStatedLimitGoesOnTheRoute35s(t *testing.T) {
	for _, limit := range []int{262144, 5242880, MaxMessageSize} {
		agent, device, _, toDevice := openPairStating(t, limit, 0)
		if agent.PeerMax() != limit {
			t.Fatalf("stated %d, the agent sends under %d", limit, agent.PeerMax())
		}
		if limit < MaxMessageSize {
			if err := agent.Send(make([]byte, limit+1)); err == nil {
				t.Fatalf("stated %d: a message of %d was put on the route", limit, limit+1)
			}
		}
		sent := make([]byte, limit)
		_, _ = rand.Read(sent)
		if err := agent.Send(sent); err != nil {
			t.Fatalf("stated %d: a message at the limit was refused: %v", limit, err)
		}
		select {
		case got := <-toDevice:
			if !bytes.Equal(got, sent) {
				t.Fatalf("stated %d: %d bytes arrived and differ", limit, len(got))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("stated %d: the message at the limit did not arrive", limit)
		}
		if !routeAlive(agent, toDevice) {
			t.Fatalf("stated %d: the route did not survive", limit)
		}
		agent.Close()
		device.Close()
	}
}

// Item 35s (a), (c): the caps word states the limit; none states nothing, and nothing is
// taken as UnstatedMaxMessage; a limit outside the bounds is brought inside them.
func TestTheCapsWordStatesTheLimit35s(t *testing.T) {
	cases := []struct {
		caps []string
		want int
	}{
		{[]string{CapDirect, CapKeepalive, MaxMessageWord(5242880)}, 5242880},
		{[]string{CapDirect, CapKeepalive}, UnstatedMaxMessage},
		{[]string{CapDirect, MaxMessageWord(1024)}, FloorMaxMessage},
		{[]string{CapDirect, MaxMessageWord(64 << 20)}, MaxMessageSize},
		{[]string{CapDirect, CapMaxMessage + "x"}, UnstatedMaxMessage},
	}
	for _, c := range cases {
		if got := PeerMaxMessage(c.caps); got != c.want {
			t.Fatalf("%v: %d, want %d", c.caps, got, c.want)
		}
	}
	if MaxMessageWord(MaxMessageSize) != "max-message-8388614" {
		t.Fatalf("the word is %q", MaxMessageWord(MaxMessageSize))
	}
}

// Item 35s check 2: the vectors' message_limit cases give the limit this code sends under.
func TestTheMessageLimitVectors35s(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "direct-transport-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Revision int `json:"revision"`
		Limit    struct {
			Prefix   string `json:"word_prefix"`
			Unstated int    `json:"unstated_limit"`
			Floor    int    `json:"floor"`
			Ceiling  int    `json:"ceiling"`
			Cases    []struct {
				Caps  []string `json:"caps"`
				Limit int      `json:"limit"`
			} `json:"cases"`
		} `json:"message_limit"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	limit := file.Limit
	if file.Revision < 5 || limit.Prefix != CapMaxMessage || limit.Unstated != UnstatedMaxMessage || limit.Floor != FloorMaxMessage || limit.Ceiling != MaxMessageSize || len(limit.Cases) == 0 {
		t.Fatalf("the vectors and the code differ: %+v", file)
	}
	for _, c := range limit.Cases {
		if got := PeerMaxMessage(c.Caps); got != c.Limit {
			t.Fatalf("%v: %d, the vectors say %d", c.Caps, got, c.Limit)
		}
	}
}
