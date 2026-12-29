//go:build !js

package voice

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"

	"crude/internal/network"

	"github.com/pion/ice/v4"
	"github.com/pion/sdp/v3"
	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"
)

// A call has one ICE generation. Let Pion run its checks and read loops on
// the proxy sockets only. Its built-in active TCP dialer bypasses SetNet and
// SetICEProxyDialer. Addresses below are local to ICE, never sent in SDP.
type proxyMux struct {
	paths []*mediaPath
}

type mediaPath struct {
	net.PacketConn
	proxy *network.MediaProxy
	local *net.UDPAddr
	peers []proxyPeer
	lost  chan struct{}
	once  sync.Once
}

type proxyPeer struct{ wire, ice *net.UDPAddr }

// Keep the ICE checklist bounded even for a gateway with many interfaces.
// Each tunnel gets its own virtual port range. The remote priorities use
// the ICE host and relay type preferences (RFC 8445 section 5.1.2.1).
const (
	maxMediaPeers = 16
	udpBase       = 1000
	tcpBase       = 2000
	hostPriority  = 126<<24 | 0xffffff
	relayPriority = 0xffffff
)

func (m *proxyMux) configure(s *webrtc.SettingEngine) {
	s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	s.DisableActiveTCP(true)
	s.SetIPFilter(func(net.IP) bool { return false })
	s.SetICEUDPMux(m)
}

// Use only numeric endpoints offered by the service. A gateway cannot make
// a proxied call leak a DNS query. Keep only the best passive TCP endpoint.
func (m *proxyMux) prepare(ctx context.Context, proxy *network.MediaProxy, answer string) (string, error) {
	var desc sdp.SessionDescription
	if err := desc.UnmarshalString(answer); err != nil || len(desc.MediaDescriptions) != 1 {
		return "", errMediaLost
	}
	media := desc.MediaDescriptions[0]
	var udp []netip.AddrPort
	var tcp netip.AddrPort
	var priority uint32
	extract := func(a sdp.Attribute) bool {
		if a.Key == "end-of-candidates" {
			return true
		}
		if a.Key != "candidate" {
			return false
		}
		c, err := ice.UnmarshalCandidate(a.Value)
		if err != nil || c.Component() != ice.ComponentRTP || c.Port() == 0 {
			return true
		}
		ip, err := netip.ParseAddr(c.Address())
		if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() {
			return true
		}
		addr := netip.AddrPortFrom(ip.Unmap(), uint16(c.Port()))
		switch {
		case c.NetworkType().IsUDP() && len(udp) < maxMediaPeers && !slices.Contains(udp, addr):
			udp = append(udp, addr)
		case c.NetworkType().IsTCP() && c.TCPType() == ice.TCPTypePassive && c.Port() == 443 && (!tcp.IsValid() || c.Priority() > priority):
			tcp, priority = addr, c.Priority()
		}
		return true
	}
	desc.Attributes = slices.DeleteFunc(desc.Attributes, extract)
	media.Attributes = slices.DeleteFunc(media.Attributes, extract)
	datagrams, stream, refused := proxy.Open(ctx, len(udp) > 0, tcp)
	if refused {
		return "", errMediaProxy
	}
	// Distinct virtual ports also distinguish UDP and TCP on the same host
	// and port. The higher remote priority favors a working UDP pair.
	add := func(conn net.PacketConn, targets []netip.AddrPort, port int, rank uint32) {
		if conn == nil {
			return
		}
		path := &mediaPath{PacketConn: conn, proxy: proxy, local: &net.UDPAddr{IP: net.IP{192, 0, 2, 1}, Port: port}, lost: make(chan struct{})}
		m.paths = append(m.paths, path)
		for i, to := range targets {
			virtual := &net.UDPAddr{IP: net.IP{192, 0, 2, 2}, Port: port + i}
			path.peers = append(path.peers, proxyPeer{net.UDPAddrFromAddrPort(to), virtual})
			cand, _ := ice.NewCandidateHost(&ice.CandidateHostConfig{
				Network: "udp", Component: ice.ComponentRTP, Address: virtual.IP.String(),
				Port: virtual.Port, Priority: rank - uint32(i)*256,
			})
			media.WithValueAttribute("candidate", cand.Marshal())
		}
	}
	add(datagrams, udp, udpBase, hostPriority)
	add(stream, []netip.AddrPort{tcp}, tcpBase, relayPriority)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(m.paths) == 0 {
		return "", errMediaLost
	}
	media.WithPropertyAttribute("end-of-candidates")
	raw, err := desc.Marshal()
	return string(raw), err
}

// GetListenAddresses gives ICE one local candidate per open tunnel.
func (m *proxyMux) GetListenAddresses() []net.Addr {
	var addrs []net.Addr
	for _, p := range m.paths {
		addrs = append(addrs, p.local)
	}
	return addrs
}

// GetConn returns the sole packet connection for this virtual address.
func (m *proxyMux) GetConn(_ string, a net.Addr) (net.PacketConn, error) {
	for _, p := range m.paths {
		if a.String() == p.local.String() {
			return p, nil
		}
	}
	return nil, net.ErrClosed
}

// RemoveConnByUfrag needs no lookup: a call never shares its mux.
func (*proxyMux) RemoveConnByUfrag(string) {}

// Close also covers failure before ICE takes ownership of the paths.
func (m *proxyMux) Close() error {
	for _, p := range m.paths {
		_ = p.Close()
	}
	return nil
}

func (m *proxyMux) selectPath(sender *webrtc.RTPSender) (<-chan struct{}, error) {
	pair, err := sender.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil {
		return nil, errMediaLost
	}
	var selected *mediaPath
	for _, p := range m.paths {
		if p.local.Port == int(pair.Local.Port) {
			selected = p
		} else {
			_ = p.Close()
		}
	}
	if selected == nil {
		return nil, errMediaLost
	}
	return selected.lost, nil
}

func (p *mediaPath) LocalAddr() net.Addr { return p.local }

func (p *mediaPath) Close() error {
	p.once.Do(func() {
		_ = p.PacketConn.Close()
		close(p.lost)
	})
	return nil
}

func (p *mediaPath) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, a, err := p.PacketConn.ReadFrom(b)
		if err != nil {
			_ = p.Close()
			return 0, nil, err
		}
		src := a.(*net.UDPAddr).AddrPort()
		src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
		for _, peer := range p.peers {
			if peer.wire.AddrPort() == src {
				return n, peer.ice, nil
			}
		}
	}
}

func (p *mediaPath) WriteTo(b []byte, a net.Addr) (int, error) {
	if !p.proxy.Current() {
		return 0, errMediaLost
	}
	dst, ok := a.(*net.UDPAddr)
	if !ok {
		return 0, net.ErrWriteToConnected
	}
	for _, peer := range p.peers {
		if peer.ice.Port == dst.Port && peer.ice.IP.Equal(dst.IP) {
			return p.PacketConn.WriteTo(b, peer.wire)
		}
	}
	// The ICE checklist also pairs each local path with the other path's peer.
	return 0, net.ErrWriteToConnected
}

// ICE and RTCP write independently of microphone input. Fence their
// datagrams too, including those between a proxy change and the next tick.
type directNet struct {
	transport.Net
	check func() error
}

func (n *directNet) ListenUDP(kind string, local *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.ListenUDP(kind, local)
	if err != nil {
		return nil, err
	}
	return &directUDP{c, n.check}, nil
}

type directUDP struct {
	transport.UDPConn
	check func() error
}

func (c *directUDP) WriteTo(b []byte, to net.Addr) (int, error) {
	if err := c.check(); err != nil {
		return 0, err
	}
	return c.UDPConn.WriteTo(b, to)
}
