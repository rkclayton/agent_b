package direct

import (
	"net"
	"net/netip"

	"github.com/pion/webrtc/v4"
)

// RFC 6598 shared addresses are neither public evidence nor local hosts.
var sharedSpace = netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64}), 10)

// Only the current attempt holds addresses. A host address alone cannot
// distinguish two homes using the same private address range.
type observations struct {
	host, public []netip.Addr
}

func (o *observations) add(c *webrtc.ICECandidate) {
	if len(o.host)+len(o.public) >= MaxCandidates {
		return
	}
	ip, err := netip.ParseAddr(c.Address)
	if err != nil || !ip.Is4() {
		return
	}
	switch c.Typ {
	case webrtc.ICECandidateTypeHost:
		if ip.IsPrivate() {
			o.host = append(o.host, ip)
		}
	case webrtc.ICECandidateTypeSrflx:
		if ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedSpace.Contains(ip) {
			o.public = append(o.public, ip)
		}
	}
}

func sameSubnet(local, peer netip.Addr, networks []net.Addr) bool {
	if !local.Is4() || !local.IsPrivate() || !peer.Is4() || !peer.IsPrivate() {
		return false
	}
	for _, addr := range networks {
		if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(net.IP(local.AsSlice())) && n.Contains(net.IP(peer.AsSlice())) {
			return true
		}
	}
	return false
}

func (o observations) matches(peer observations, networks []net.Addr) bool {
	for _, a := range o.public {
		for _, b := range peer.public {
			if a == b {
				for _, local := range o.host {
					for _, remote := range peer.host {
						if sameSubnet(local, remote, networks) {
							return true
						}
					}
				}
				return false
			}
		}
	}
	return false
}

// PhoneNetwork reports evidence for proximity and, separately, whether
// the selected route itself stayed on the local network.
func (a *Attempt) PhoneNetwork() (near, local bool) {
	if a == nil || a.endpoint == nil {
		return
	}
	e := a.endpoint
	networks, err := net.InterfaceAddrs()
	if err != nil {
		return
	}
	if pair, err := e.ice.GetSelectedCandidatePair(); err == nil && pair != nil {
		here, _ := netip.ParseAddr(pair.Local.Address)
		there, _ := netip.ParseAddr(pair.Remote.Address)
		if sameSubnet(here, there, networks) {
			return true, true
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.here.matches(e.there, networks), false
}

// LogAddresses returns only numeric candidates for the opt-in local log.
// The caller must not publish this data on the event bus.
func (a *Attempt) LogAddresses() (local, remote []netip.Addr) {
	if a == nil || a.endpoint == nil {
		return
	}
	e := a.endpoint
	e.mu.Lock()
	defer e.mu.Unlock()
	local = append(append(local, e.here.host...), e.here.public...)
	remote = append(append(remote, e.there.host...), e.there.public...)
	return
}
