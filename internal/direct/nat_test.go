package direct

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/stun/v4"
)

func TestNATClassificationVectors35l(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "direct-transport-v1-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct{ Local, Primary, Secondary, NAT string } `json:"nat_classification"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors.Cases) != 4 {
		t.Fatalf("expected four NAT vectors: %v", err)
	}
	loopback := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	mapping := map[string]netip.AddrPort{
		"local":     netip.AddrPortFrom(loopback, 40000),
		"mapping_a": netip.AddrPortFrom(loopback, 40001),
		"mapping_b": netip.AddrPortFrom(loopback, 40002),
	}
	for _, vector := range vectors.Cases {
		if got := classifyNAT(mapping[vector.Local], mapping[vector.Primary], mapping[vector.Secondary]); got != vector.NAT {
			t.Errorf("want %s, got %s", vector.NAT, got)
		}
	}
}

// natStandIn uses adjacent UDP listeners. Even in the silent case it reports
// receipt of both probes so the test can check they used the same source socket.
func natStandIn(t *testing.T, want string) (string, [2]<-chan netip.AddrPort) {
	t.Helper()
	address := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	var first, second *net.UDPConn
	for range 20 {
		var err error
		first, err = net.ListenUDP("udp4", address)
		if err != nil {
			t.Fatal("opening the primary STUN stand-in failed")
		}
		port := first.LocalAddr().(*net.UDPAddr).Port
		if port < 65535 {
			second, err = net.ListenUDP("udp4", &net.UDPAddr{IP: address.IP, Port: port + 1})
			if err == nil {
				break
			}
		}
		_ = first.Close()
	}
	if second == nil {
		t.Fatal("opening the secondary STUN stand-in failed")
	}
	var sources [2]<-chan netip.AddrPort
	for index, socket := range []*net.UDPConn{first, second} {
		t.Cleanup(func() { _ = socket.Close() })
		arrivals := make(chan netip.AddrPort, 16)
		sources[index] = arrivals
		go func() {
			var buffer [1024]byte
			for {
				length, peer, err := socket.ReadFromUDPAddrPort(buffer[:])
				if err != nil {
					return
				}
				var request stun.Message
				if stun.Decode(buffer[:length], &request) != nil || request.Type != stun.BindingRequest {
					continue
				}
				select {
				case arrivals <- peer:
				default:
				}
				if want == NATUnknown && index == 1 {
					continue
				}
				port := int(peer.Port())
				if want == NATEndpointIndependent || want == NATAddressDependent {
					port = port%65533 + 1
				}
				if want == NATAddressDependent {
					port += index
				}
				reply, err := stun.Build(stun.NewTransactionIDSetter(request.TransactionID), stun.BindingSuccess,
					stun.XORMappedAddress{IP: peer.Addr().AsSlice(), Port: port})
				if err == nil {
					_, _ = socket.WriteToUDPAddrPort(reply.Raw, peer)
				}
			}
		}()
	}
	return first.LocalAddr().String(), sources
}

func waitForNAT(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !condition() {
		t.Fatal("NAT observation did not complete")
	}
}

func TestNATProbeRecordsSameSocketMappings35l(t *testing.T) {
	for _, class := range []string{NATNone, NATEndpointIndependent, NATAddressDependent, NATUnknown} {
		t.Run(class, func(t *testing.T) {
			stunAddress, source := natStandIn(t, class)
			pair := newTestPair(t)
			attempt, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, STUN: stunAddress,
				Loopback: true, Send: func(byte, Frame) error { return nil }})
			if err != nil {
				t.Fatal("could not start fixture attempt")
			}
			defer attempt.endpoint.Close()
			var secondary netip.AddrPort
			select {
			case secondary = <-source[1]:
			case <-time.After(2 * time.Second):
				t.Fatal("the secondary destination received no request")
			}
			matched := false
			for guard := time.After(2 * time.Second); !matched; {
				select {
				case primary := <-source[0]:
					matched = primary == secondary
				case <-guard:
					t.Fatal("the two diagnostic requests did not share a local socket")
				}
			}
			if class != NATUnknown {
				waitForNAT(t, func() bool { return attempt.result().NAT == class })
			}
			if result := attempt.Fail(ClassPeerTimeout); result.NAT != class {
				t.Fatalf("record class %q, want %q", result.NAT, class)
			}
		})
	}
}

func TestAgentRecordsBothDependentWhenRouteFails35l(t *testing.T) {
	stunAddress, _ := natStandIn(t, NATAddressDependent)
	pair := newTestPair(t)
	broker := &stubBroker{}
	withoutCandidates := func(send Send) Send {
		return func(kind byte, frame Frame) error {
			if kind == FrameCandidate {
				return nil
			}
			return send(kind, frame)
		}
	}
	deviceReady := make(chan *Attempt, 1)
	broker.onOffer = func(frame Frame) {
		device, err := Answer(Config{Role: Device, Peer: pair.devicePeer, Relay: pair.relay, STUN: stunAddress,
			Loopback: true, Send: withoutCandidates(broker.deviceSend)}, frame)
		if err != nil {
			deviceReady <- nil
			return
		}
		broker.mu.Lock()
		broker.device = device
		broker.mu.Unlock()
		deviceReady <- device
	}
	agent, err := Offer(Config{Role: Agent, Peer: pair.agentPeer, Relay: pair.relay, STUN: stunAddress,
		Loopback: true, Send: withoutCandidates(broker.agentSend)})
	if err != nil {
		t.Fatal("could not start fixture offer")
	}
	defer agent.endpoint.Close()
	broker.setAgent(agent)
	device := <-deviceReady
	if device == nil {
		t.Fatal("could not start fixture answer")
	}
	defer device.endpoint.Close()
	waitForNAT(t, func() bool {
		agent.mu.Lock()
		defer agent.mu.Unlock()
		return agent.localNAT == NATAddressDependent && agent.peerNAT == NATAddressDependent
	})
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	endpoint, result := agent.Wait(ctx)
	if endpoint != nil || result.NAT != NATAddressDependent || result.Class != ClassNATBoth {
		t.Fatalf("attempt stage %q, failure class %q, NAT %q", result.Stage, result.Class, result.NAT)
	}
}
