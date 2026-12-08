package direct

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// openPair opens a loopback route between an agent and a device.
func openPair(t *testing.T) (*Endpoint, *Endpoint, chan []byte, chan []byte) {
	t.Helper()
	agent, device, toAgent, toDevice := pairOfEnds(t)
	agentLocal, err := agent.Local()
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, err := device.Local()
	if err != nil {
		t.Fatal(err)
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

// Item 35k check 2: a message over 64 KiB, of 1 MiB and of 4 MiB crosses a direct route
// whole, both ways. The route used to refuse anything over 65,535 bytes.
func TestLargeMessagesCrossTheRouteBothWays35k(t *testing.T) {
	agent, device, toAgent, toDevice := openPair(t)
	for _, size := range []int{64<<10 + 1, 1 << 20, 4 << 20, MaxMessageSize} {
		for _, way := range []struct {
			name string
			from *Endpoint
			to   chan []byte
		}{{"agent to device", agent, toDevice}, {"device to agent", device, toAgent}} {
			sent := make([]byte, size)
			_, _ = rand.Read(sent)
			if err := way.from.Send(sent); err != nil {
				t.Fatalf("%s, %d bytes: %v", way.name, size, err)
			}
			select {
			case got := <-way.to:
				if !bytes.Equal(got, sent) {
					t.Fatalf("%s, %d bytes: %d bytes arrived and differ", way.name, size, len(got))
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s, %d bytes: nothing arrived", way.name, size)
			}
		}
	}
	if err := agent.Send(make([]byte, MaxMessageSize+1)); err == nil {
		t.Fatal("a message over the route's limit was sent")
	}
}

// Item 35k check 5a: 100 MiB in 1 MiB parts, as the PC sends a file, arrives whole; a stop
// sent mid-transfer waits behind at most one part. AGENTB_35K_BULK_MIB changes the size.
func TestBulkTransferKeepsAStopNearTheFront35k(t *testing.T) {
	total := 100
	if value, err := strconv.Atoi(os.Getenv("AGENTB_35K_BULK_MIB")); err == nil && value > 0 {
		total = value
	}
	agent, _, _, toDevice := openPair(t)
	const part = 1 << 20
	stop := []byte("stop")
	var peak uint64
	sampling := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var stats runtime.MemStats
		for {
			// live bytes: a collection first, so garbage not yet swept is not counted
			runtime.GC()
			runtime.ReadMemStats(&stats)
			peak = max(peak, stats.HeapAlloc)
			select {
			case <-sampling:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	received := sha256.New()
	var receivedBytes int
	var stopAt, stopSent time.Time
	stopBehind := -1
	done := make(chan struct{})
	go func() {
		defer close(done)
		parts := 0
		for parts < total || stopAt.IsZero() {
			select {
			case got := <-toDevice:
				if bytes.Equal(got, stop) {
					stopAt, stopBehind = time.Now(), parts
					continue
				}
				received.Write(got)
				receivedBytes += len(got)
				parts++
			case <-time.After(30 * time.Second):
				return
			}
		}
	}()
	sent := sha256.New()
	chunk := make([]byte, part)
	started := time.Now()
	var sentAtStop int
	for index := range total {
		_, _ = rand.Read(chunk)
		sent.Write(chunk)
		if err := agent.WaitBuffered(context.Background(), part/4); err != nil {
			t.Fatal(err)
		}
		if err := agent.Send(chunk); err != nil {
			t.Fatal(err)
		}
		if index == total/2 {
			// the stop is sent from elsewhere while the transfer goes on
			stopSent, sentAtStop = time.Now(), index+1
			if err := agent.Send(stop); err != nil {
				t.Fatal(err)
			}
		}
	}
	<-done
	elapsed := time.Since(started)
	close(sampling)
	<-sampled
	if receivedBytes != total*part || !bytes.Equal(received.Sum(nil), sent.Sum(nil)) {
		t.Fatalf("%d of %d bytes arrived, or they differ", receivedBytes, total*part)
	}
	if stopAt.IsZero() {
		t.Fatal("the stop did not arrive")
	}
	if stopBehind > sentAtStop {
		t.Fatalf("the stop arrived behind %d parts, sent after %d", stopBehind, sentAtStop)
	}
	t.Logf("BULK %d MiB in %s: %.1f MiB/s; peak live heap %d MiB (both ends in this process); stop arrived %s after it was sent, behind %d of the %d parts sent before it",
		total, elapsed.Round(time.Millisecond), float64(total)/elapsed.Seconds(), peak>>20, stopAt.Sub(stopSent).Round(time.Millisecond), stopBehind, sentAtStop)
}
