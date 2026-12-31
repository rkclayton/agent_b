package direct

import (
	"net"
	"net/netip"
	"testing"

	"github.com/pion/webrtc/v4"
)

func TestNearbyRequiresChosenPairOrSharedPublicAddress801(t *testing.T) {
	host := func(segment, id byte) string { return net.IPv4(10, 0, segment, id).String() }
	nearby := host(1, 3)
	networks := []net.Addr{&net.IPNet{IP: net.IPv4(10, 0, 1, 2), Mask: net.CIDRMask(24, 32)}}
	for _, tc := range []struct {
		host, public string
		want         bool
	}{{nearby, "203.0.113.1", true}, {nearby, "203.0.113.2", false}, {nearby, "", false}, {host(2, 3), "203.0.113.1", false}, {sharedSpace.Addr().Next().String(), "203.0.113.1", false}} {
		var here, there observations
		for _, s := range []struct {
			o            *observations
			host, public string
		}{{&here, host(1, 2), "203.0.113.1"}, {&there, tc.host, tc.public}} {
			s.o.add(&webrtc.ICECandidate{Address: s.host, Typ: webrtc.ICECandidateTypeHost})
			s.o.add(&webrtc.ICECandidate{Address: s.public, Typ: webrtc.ICECandidateTypeSrflx})
		}
		if got := here.matches(there, networks); got != tc.want {
			t.Errorf("candidate match %t, want %t", got, tc.want)
		}
		if sameSubnet(here.host[0], netip.MustParseAddr(tc.host), networks) != (tc.host == nearby) {
			t.Error("selected route misclassified")
		}
	}
}
