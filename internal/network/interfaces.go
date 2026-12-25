package network

import (
	"cmp"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// RemoteInterface is the best address of one family on an active adapter.
// A virtual adapter or tunnel is still available for an explicit choice.
type RemoteInterface struct {
	Name    string
	Address string
	Virtual bool
	Tunnel  bool
}

type adapterKind uint8

const (
	unknownAdapter adapterKind = iota
	physicalAdapter
	virtualAdapter
	tunnelAdapter
)

type candidate struct {
	iface  net.Interface
	kind   adapterKind
	prefix netip.Prefix
}

// RemoteInterfaces only reads local adapter information. The routing lookup
// sends no datagram. In particular, it does not test reachability over a VPN.
func RemoteInterfaces() []RemoteInterface {
	interfaces, _ := net.Interfaces()
	var addresses []candidate
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		kind := platformAdapter(iface)
		for _, addr := range addrs {
			prefix, err := netip.ParsePrefix(addr.String())
			if err == nil {
				addresses = append(addresses, candidate{iface, kind, prefix})
			}
		}
	}
	return rankInterfaces(addresses, routeAddress("udp4", "192.0.2.1:9"), routeAddress("udp6", "[2001:db8::1]:9"))
}

func routeAddress(family, target string) netip.Addr {
	conn, err := net.Dial(family, target)
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

// Physical LAN evidence outweighs the default route. A tunnel can own that
// route, use a private subnet and have an entirely ordinary interface name.
func rankInterfaces(addresses []candidate, route4, route6 netip.Addr) []RemoteInterface {
	type ranked struct {
		RemoteInterface
		score int
	}
	var rankedIPs []ranked
	for _, c := range addresses {
		ip := c.prefix.Addr().Unmap()
		if !validInterfaceName(c.iface.Name) || !ip.IsGlobalUnicast() || c.iface.Flags&net.FlagUp == 0 || c.iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		kind := c.kind
		name := strings.ToLower(c.iface.Name)
		switch {
		case c.iface.Flags&net.FlagPointToPoint != 0 || kind == tunnelAdapter:
			kind = tunnelAdapter
		case kind == physicalAdapter:
		case hasPrefix(name, "utun", "tun", "tap", "wg", "ppp", "ipsec", "tailscale", "zerotier", "wireguard") || strings.Contains(name, "vpn"):
			kind = tunnelAdapter
		case hasPrefix(name, "docker", "veth", "br-", "virbr", "vmnet", "vboxnet", "bridge", "podman", "cni", "flannel"):
			kind = virtualAdapter
		}
		routed := ip == route4 || ip == route6
		// Each higher bit outranks the flags below it. A routed virtual NIC
		// is a better last resort than an isolated container bridge, never than
		// an ordinary LAN. Within an adapter, prefer IPv4 for phone compatibility.
		score := 0
		if kind == physicalAdapter {
			score |= 1 << 7
		}
		if kind == physicalAdapter || kind == unknownAdapter {
			score |= 1 << 6
		}
		if c.iface.Flags&net.FlagRunning != 0 {
			score |= 1 << 5
		}
		if ip.Is4() {
			score |= 1 << 4
		}
		if c.prefix.Bits() < c.prefix.Addr().BitLen()-1 {
			score |= 1 << 3
		}
		if c.iface.Flags&net.FlagBroadcast != 0 && len(c.iface.HardwareAddr) != 0 {
			score |= 1 << 2
		}
		if routed {
			score |= 1 << 1
		}
		if ip.IsPrivate() {
			score |= 1
		}
		rankedIPs = append(rankedIPs, ranked{RemoteInterface{c.iface.Name, ip.String(), kind == virtualAdapter, kind == tunnelAdapter}, score})
	}
	slices.SortFunc(rankedIPs, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Address, b.Address))
	})
	var out []RemoteInterface
	type key struct {
		name   string
		family string
	}
	seen := make(map[key]bool)
	for _, r := range rankedIPs {
		k := key{r.Name, AddressFamily(r.Address)}
		if !seen[k] {
			seen[k] = true
			out = append(out, r.RemoteInterface)
		}
	}
	return out
}

func hasPrefix(name string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
