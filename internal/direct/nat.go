package direct

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/pion/stun/v4"
)

const (
	NATUnknown             = "unknown"
	NATNone                = "none"
	NATEndpointIndependent = "endpoint_independent"
	NATAddressDependent    = "address_dependent"
	natProbeBudget         = time.Second
)

func knownNAT(class string) bool {
	return class == NATNone || class == NATEndpointIndependent || class == NATAddressDependent
}

func classifyNAT(local, primary, secondary netip.AddrPort) string {
	if !primary.IsValid() || !secondary.IsValid() {
		return NATUnknown
	}
	if primary != secondary {
		return NATAddressDependent
	}
	if primary == local {
		return NATNone
	}
	return NATEndpointIndependent
}

// probeNAT uses one socket for both observations and leaves ICE's candidate
// sockets and deadlines alone. Nothing from a reply leaves this function
// except the fixed classification.
func probeNAT(ctx context.Context, primary string) string {
	ctx, cancel := context.WithTimeout(ctx, natProbeBudget)
	defer cancel()
	host, textPort, err := net.SplitHostPort(primary)
	if err != nil {
		return NATUnknown
	}
	port, err := strconv.ParseUint(textPort, 10, 16)
	if err != nil || port == 0 || port == 65535 {
		return NATUnknown
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addresses) == 0 {
		return NATUnknown
	}
	ip := addresses[0].Unmap()
	for _, address := range addresses {
		if address.Unmap().Is4() {
			ip = address.Unmap()
			break
		}
	}
	network := "udp6"
	if ip.Is4() {
		network = "udp4"
	}
	// The route lookup selects the outgoing interface without sending a packet.
	// The two requests use the following unconnected socket on that interface.
	destinations := [2]netip.AddrPort{netip.AddrPortFrom(ip, uint16(port)), netip.AddrPortFrom(ip, uint16(port+1))}
	selectedRoute, err := net.DialUDP(network, nil, net.UDPAddrFromAddrPort(destinations[0]))
	if err != nil {
		return NATUnknown
	}
	routeAddress := selectedRoute.LocalAddr().(*net.UDPAddr)
	_ = selectedRoute.Close()
	socket, err := net.ListenUDP(network, &net.UDPAddr{IP: routeAddress.IP, Zone: routeAddress.Zone})
	if err != nil {
		return NATUnknown
	}
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if socket.SetDeadline(deadline) != nil {
		return NATUnknown
	}
	var transactions [2][stun.TransactionIDSize]byte
	for index, destination := range destinations {
		request, err := stun.Build(stun.TransactionID, stun.BindingRequest)
		if err != nil {
			return NATUnknown
		}
		transactions[index] = request.TransactionID
		if _, err := socket.WriteToUDPAddrPort(request.Raw, destination); err != nil {
			return NATUnknown
		}
	}
	var observed [2]netip.AddrPort
	var buffer [1024]byte
	for !observed[0].IsValid() || !observed[1].IsValid() {
		size, source, err := socket.ReadFromUDPAddrPort(buffer[:])
		if err != nil {
			return NATUnknown
		}
		var response stun.Message
		if !stun.IsMessage(buffer[:size]) || stun.Decode(buffer[:size], &response) != nil || response.Type != stun.BindingSuccess {
			continue
		}
		for index, destination := range destinations {
			if observed[index].IsValid() || source != destination || response.TransactionID != transactions[index] {
				continue
			}
			var mapped stun.XORMappedAddress
			if mapped.GetFrom(&response) == nil && mapped.Port > 0 {
				if mappedIP, ok := netip.AddrFromSlice(mapped.IP); ok {
					observed[index] = netip.AddrPortFrom(mappedIP.Unmap(), uint16(mapped.Port))
				}
			}
		}
	}
	local := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	local = netip.AddrPortFrom(local.Addr().Unmap().WithZone(""), local.Port())
	return classifyNAT(local, observed[0], observed[1])
}
