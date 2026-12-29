package network

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"sync"
	"time"
)

// MediaProxy captures the proxy chosen for one call, not the routes for the
// individual addresses in its answer. Those must never bypass the proxy.
type MediaProxy struct {
	t               *Transport
	endpoint, proxy *url.URL
}

// MediaProxy returns nil only for a direct route or an explicit media bypass.
func (t *Transport) MediaProxy(endpoint *url.URL) (*MediaProxy, error) {
	choice := t.proxy()
	proxy, err := choice.proxyFor(endpoint)
	if err != nil || proxy == nil || choice.DirectCalls {
		return nil, err
	}
	return &MediaProxy{t, endpoint, proxy}, nil
}

// Current reports whether the same route still applies to the call.
func (m *MediaProxy) Current() bool {
	now, err := m.t.MediaProxy(m.endpoint)
	return err == nil && now != nil && now.proxy.String() == m.proxy.String()
}

// Open negotiates both media paths in parallel. The caller owns the
// successful sockets. Refused is true only for explicit, permanent denials
// of every attempted path, never a lost connection or a timeout.
func (m *MediaProxy) Open(ctx context.Context, udp bool, tcp netip.AddrPort) (datagrams, stream net.PacketConn, refused bool) {
	if !m.Current() {
		return nil, nil, false
	}
	handshake, cancel := context.WithTimeout(ctx, m.t.connectTimeout)
	defer cancel()
	// Only shorten the other handshake once one path is ready.
	var grace *time.Timer
	ready := sync.OnceFunc(func() { grace = time.AfterFunc(2*time.Second, cancel) })
	var wg sync.WaitGroup
	var udpErr, tcpErr error
	udp = udp && m.proxy.Scheme != "https" // a mixed port may speak SOCKS5; never downgrade TLS
	if udp {
		wg.Go(func() {
			datagrams, udpErr = m.associate(handshake)
			if datagrams != nil {
				ready()
			}
		})
	}
	if tcp.IsValid() {
		wg.Go(func() {
			var conn net.Conn
			conn, tcpErr = m.t.dialProxyTunnel(handshake, "tcp", tcp.String(), m.proxy)
			if tcpErr == nil {
				stream = &framedMedia{Conn: conn, peer: net.UDPAddrFromAddrPort(tcp)}
				ready()
			}
		})
	}
	wg.Wait()
	if grace != nil {
		grace.Stop()
	}
	if ctx.Err() != nil || !m.Current() {
		if stream != nil {
			_ = stream.Close()
		}
		if datagrams != nil {
			_ = datagrams.Close()
		}
		return nil, nil, false
	}
	refused = (udp || tcp.IsValid()) && (!udp || mediaRefusal(udpErr)) && (!tcp.IsValid() || mediaRefusal(tcpErr))
	return datagrams, stream, refused
}

func mediaRefusal(err error) bool {
	if status, ok := errors.AsType[connectStatus](err); ok {
		return status >= 400 && status < 500 && status != 408 && status != 429
	}
	return errors.Is(err, ErrProxySignIn) || errors.Is(err, socks5Refusal(7)) // command not supported
}

func (m *MediaProxy) associate(ctx context.Context) (net.PacketConn, error) {
	ctl, bound, err := m.t.socks5Command(ctx, "0.0.0.0", 0, m.proxy, 3)
	if err != nil {
		return nil, err
	}
	if !bound.IsValid() || bound.Port() == 0 {
		_ = ctl.Close()
		return nil, net.InvalidAddrError("invalid SOCKS5 relay")
	}
	if bound.Addr().IsUnspecified() {
		bound = netip.AddrPortFrom(ctl.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap(), bound.Port())
	}
	// A connected UDP socket only accepts datagrams from this relay.
	conn, err := m.t.dialer.DialContext(ctx, "udp", bound.String())
	if err != nil {
		_ = ctl.Close()
		return nil, err
	}
	a := &association{Conn: conn, control: ctl}
	// RFC 1928 §6: the TCP connection owns the association. Its loss must
	// also wake a blocked read when the relay sends no more packets.
	a.watch.Go(func() {
		var b [1]byte
		_, _ = ctl.Read(b[:])
		_ = conn.Close()
	})
	return a, nil
}

type association struct {
	net.Conn
	control net.Conn
	watch   sync.WaitGroup
	read    sync.Mutex
	buf     [2048]byte // one ICE datagram and its SOCKS header
}

func (a *association) Close() error {
	_ = a.control.Close()
	a.watch.Wait()
	return nil
}

func (a *association) WriteTo(p []byte, to net.Addr) (int, error) {
	dest, ok := to.(*net.UDPAddr)
	if !ok {
		return 0, net.ErrWriteToConnected
	}
	addr := dest.AddrPort()
	ip := addr.Addr().Unmap()
	b := make([]byte, 4, 22+len(p))
	b[3] = 4
	if ip.Is4() {
		b[3] = 1
	}
	b = append(b, ip.AsSlice()...)
	b = binary.BigEndian.AppendUint16(b, addr.Port())
	if _, err := a.Write(append(b, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (a *association) ReadFrom(dst []byte) (int, net.Addr, error) {
	a.read.Lock()
	defer a.read.Unlock()
	for {
		n, err := a.Read(a.buf[:])
		if err != nil {
			return 0, nil, err
		}
		b := a.buf[:n]
		// Drop malformed or fragmented datagrams (RFC 1928 section 7).
		if n < 10 || b[0] != 0 || b[1] != 0 || b[2] != 0 {
			continue
		}
		off := 8
		switch b[3] {
		case 1:
		case 4:
			off = 20
		default:
			continue
		}
		if n < off+2 || n == len(a.buf) || n-off-2 > len(dst) {
			continue
		}
		src := &net.UDPAddr{IP: append(net.IP(nil), b[4:off]...), Port: int(binary.BigEndian.Uint16(b[off:]))}
		return copy(dst, b[off+2:]), src, nil
	}
}

// ICE-TCP frames every packet, including the connectivity checks and DTLS,
// with a two-byte length (RFC 6544 §7, RFC 4571 §2).
type framedMedia struct {
	net.Conn
	peer        *net.UDPAddr
	read, write sync.Mutex
}

func (s *framedMedia) ReadFrom(dst []byte) (int, net.Addr, error) {
	s.read.Lock()
	defer s.read.Unlock()
	var header [2]byte
	for {
		if _, err := io.ReadFull(s, header[:]); err != nil {
			return 0, nil, err
		}
		n := int(binary.BigEndian.Uint16(header[:]))
		if n == 0 {
			continue
		}
		if n > len(dst) {
			return 0, nil, io.ErrShortBuffer
		}
		_, err := io.ReadFull(s, dst[:n])
		return n, s.peer, err
	}
}

func (s *framedMedia) WriteTo(p []byte, to net.Addr) (int, error) {
	dest, ok := to.(*net.UDPAddr)
	if !ok || dest.AddrPort() != s.peer.AddrPort() || len(p) > 65535 {
		return 0, net.ErrWriteToConnected
	}
	s.write.Lock()
	defer s.write.Unlock()
	b := make([]byte, 2, len(p)+2)
	binary.BigEndian.PutUint16(b, uint16(len(p)))
	if err := writeAll(s, append(b, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}
