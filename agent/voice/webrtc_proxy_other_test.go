//go:build !js

package voice

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/internal/network"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
)

// A mixed proxy forwards signaling and relays either protocol to the same
// loopback Pion peer. The addresses in the answer have no direct listener.
type callProxy struct {
	t                              *testing.T
	udp, tcp, silent               bool
	switching, temporary           bool
	route                          network.Route
	peer                           atomic.Pointer[net.UDPAddr]
	offers, associations, connects atomic.Int32
	udpAudio, tcpAudio             atomic.Int32
	mu                             sync.Mutex
	active                         map[net.Conn]bool
	released                       chan struct{}
}

func TestChatGPTProxy(t *testing.T) {
	for _, tc := range []struct {
		name             string
		udp, tcp, silent bool
	}{
		{"both", true, true, false},
		{"UDP", true, false, false},
		{"TCP", false, true, false},
		{"silent UDP", true, true, true},
		{"refused", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testChatGPTCall(t, &callProxy{
				t: t, udp: tc.udp, tcp: tc.tcp, silent: tc.silent,
				active: make(map[net.Conn]bool), released: make(chan struct{}, 4),
			})
		})
	}
}

func (p *callProxy) checkOffer(offer string) {
	p.offers.Add(1)
	if strings.Contains(offer, "a=candidate:") || strings.Contains(offer, ".local") {
		p.t.Error("the proxy offer included an interface")
	}
	for line := range strings.SplitSeq(offer, "\n") {
		if strings.HasPrefix(line, "c=") || strings.HasPrefix(line, "o=") {
			if !strings.HasSuffix(strings.TrimSpace(line), " 0.0.0.0") {
				p.t.Errorf("non-anonymous address line: %s", line)
			}
		}
	}
}

func (p *callProxy) candidates(answer string) string {
	var lines []string
	for line := range strings.SplitSeq(answer, "\r\n") {
		if raw, ok := strings.CutPrefix(line, "a=candidate:"); ok {
			c, e := ice.UnmarshalCandidate(raw)
			if e != nil || c.Component() != 1 || c.NetworkType() != ice.NetworkTypeUDP4 {
				continue
			}
			p.peer.Store(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: c.Port()})
			continue
		}
		if line != "a=end-of-candidates" && line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(append(lines, "a=candidate:1 1 udp 2130706431 192.0.2.77 3478 typ host", "a=candidate:2 1 tcp 16777215 192.0.2.77 443 typ host tcptype passive", "a=end-of-candidates", ""), "\r\n")
}

func (p *callProxy) listen(server string) network.Proxy {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		p.t.Fatal(e)
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			workers.Go(func() { defer conn.Close(); p.serve(conn, server) })
		}
	})
	p.t.Cleanup(func() {
		l.Close()
		done := make(chan struct{})
		go func() { workers.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			p.t.Error("proxy sockets still open after call close")
		}
	})
	return network.Proxy{Mode: network.ProxyModeCustom, URL: "http://guest:pass@" + l.Addr().String()}
}

func (p *callProxy) serve(c net.Conn, server string) {
	r := bufio.NewReader(c)
	b, e := r.Peek(1)
	if e != nil {
		return
	}
	udp := b[0] == 5
	if udp {
		if !p.expect(r, []byte{5, 1, 2}) {
			return
		}
		_, _ = c.Write([]byte{5, 2})
		if !p.expect(r, []byte("\x01\x05guest\x04pass")) {
			return
		}
		_, _ = c.Write([]byte{1, 0})
		if !p.expect(r, []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}) {
			return
		}
		p.associations.Add(1)
		if !p.udp {
			_, _ = c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
	} else if prefix, _ := r.Peek(7); string(prefix) != "CONNECT" {
		origin, err := net.Dial("tcp", server)
		if err != nil {
			return
		}
		defer origin.Close()
		done := make(chan struct{})
		go func() { defer close(done); _, _ = io.Copy(origin, r); origin.Close() }()
		_, _ = io.Copy(c, origin)
		c.Close()
		<-done
		return
	} else {
		req, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		if req.Host != "192.0.2.77:443" || req.Header.Get("Proxy-Authorization") != "Basic Z3Vlc3Q6cGFzcw==" {
			p.t.Error("incorrect CONNECT or authentication")
			return
		}
		p.connects.Add(1)
		if p.temporary {
			_, _ = io.WriteString(c, "HTTP/1.1 503 Busy\r\n\r\n")
			return
		}
		if !p.tcp {
			_, _ = io.WriteString(c, "HTTP/1.1 403 Refused\r\n\r\n")
			return
		}
	}
	peer := p.peer.Load()
	if peer == nil {
		p.t.Error("missing peer")
		return
	}
	up, e := net.DialUDP("udp4", nil, peer)
	if e != nil {
		p.t.Error(e)
		return
	}
	defer up.Close()
	p.mu.Lock()
	p.active[c] = udp
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.active, c)
		p.mu.Unlock()
		select {
		case p.released <- struct{}{}:
		default:
		}
	}()
	if udp {
		relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			p.t.Error(err)
			return
		}
		defer relay.Close()
		_, _ = c.Write(binary.BigEndian.AppendUint16([]byte{5, 0, 0, 1, 0, 0, 0, 0}, uint16(relay.LocalAddr().(*net.UDPAddr).Port)))
		var sender atomic.Pointer[net.UDPAddr]
		prefix := []byte{0, 0, 0, 1, 192, 0, 2, 77, 13, 150}
		var wg sync.WaitGroup
		wg.Go(func() {
			var buf [2048]byte
			for {
				n, src, err := relay.ReadFromUDP(buf[:])
				if err != nil {
					return
				}
				if !bytes.HasPrefix(buf[:n], prefix) {
					p.t.Error("unexpected UDP destination")
					return
				}
				if p.silent {
					continue
				}
				sender.Store(src)
				packet := buf[len(prefix):n]
				if len(packet) > 1 && packet[1]&127 == 111 {
					p.udpAudio.Add(1)
				}
				_, _ = up.Write(packet)
			}
		})
		wg.Go(func() {
			var buf [2048]byte
			copy(buf[:], prefix)
			for {
				n, err := up.Read(buf[len(prefix):])
				if err != nil {
					return
				}
				_, _ = relay.WriteToUDP(buf[:n+len(prefix)], sender.Load())
			}
		})
		_, _ = io.Copy(io.Discard, r)
		relay.Close()
		up.Close()
		wg.Wait()
		return
	}
	_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n\x00\x00")
	done := make(chan struct{})
	go func() {
		defer close(done)
		var buf [2048]byte
		for {
			n, err := up.Read(buf[2:])
			if err != nil {
				return
			}
			binary.BigEndian.PutUint16(buf[:], uint16(n))
			if _, err = c.Write(buf[:n+2]); err != nil {
				return
			}
		}
	}()
	var buf [2048]byte
	for {
		if _, e = io.ReadFull(r, buf[:2]); e != nil {
			break
		}
		n := int(binary.BigEndian.Uint16(buf[:]))
		if n > len(buf) {
			p.t.Error("invalid frame")
			break
		}
		if _, e = io.ReadFull(r, buf[:n]); e != nil {
			break
		}
		if n > 1 && buf[1]&127 == 111 {
			p.tcpAudio.Add(1)
		}
		_, _ = up.Write(buf[:n])
	}
	up.Close()
	c.Close()
	<-done
}

func (p *callProxy) expect(r io.Reader, b []byte) bool {
	got := make([]byte, len(b))
	if _, e := io.ReadFull(r, got); e != nil || !bytes.Equal(b, got) {
		p.t.Error("unexpected SOCKS5 negotiation")
		return false
	}
	return true
}

func (p *callProxy) check(t *testing.T) {
	t.Helper()
	// Reading the first packet on the winner does not order the other
	// socket's FIN or the relay goroutines it wakes. Require their exit too.
	deadline := time.After(2 * time.Second)
	p.mu.Lock()
	for len(p.active) > 1 {
		p.mu.Unlock()
		select {
		case <-p.released:
		case <-deadline:
			t.Fatal("losing tunnel still active")
		}
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	if n := len(p.active); n != 1 {
		t.Fatalf("%d tunnels after selection", n)
	}
	if p.associations.Load() != p.offers.Load() || p.connects.Load() != p.offers.Load() {
		t.Fatal("did not open both paths")
	}
	for _, udp := range p.active {
		if udp != (p.udp && !p.silent) {
			t.Fatalf("selected UDP = %v", udp)
		}
		if udp && p.udpAudio.Load() == 0 || !udp && p.tcpAudio.Load() == 0 {
			t.Error("audio bypassed proxy")
		}
	}
}

func (p *callProxy) checkAndDrop(t *testing.T) {
	t.Helper()
	p.check(t)
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.active {
		c.Close()
	}
}

func TestMediaTemporaryProxyFailure(t *testing.T) {
	testChatGPTCall(t, &callProxy{t: t, temporary: true})
}

// STUN and control packets travel independently of Append. Exercise the
// writes at the packet boundary without waiting for the call watcher.
type mediaWrites struct {
	transport.UDPConn
	count int
}

func (w *mediaWrites) WriteTo(b []byte, _ net.Addr) (int, error) { w.count++; return len(b), nil }

func TestMediaRouteBlocksOldPackets(t *testing.T) {
	c := client(t, "chatgpt", "https://voice.invalid/v1", Realtime)
	var route network.Route
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeDirect})
	c.http = route.Client(0)
	endpoint, err := c.endpoint(c.service.Path, false)
	if err != nil {
		t.Fatal(err)
	}
	wire := &mediaWrites{}
	direct := directUDP{wire, func() error { return c.directMedia(endpoint) }}
	addr := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 443}
	send := func(conn net.PacketConn, want int, allowed bool) {
		t.Helper()
		_, err := conn.WriteTo([]byte{1}, addr)
		if (err == nil) != allowed || wire.count != want {
			t.Fatalf("allowed=%v: %d writes, %v", allowed, wire.count, err)
		}
	}
	send(&direct, 1, true)
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeCustom, URL: "http://proxy.invalid:1080"})
	send(&direct, 1, false)
	proxy, err := c.mediaProxy(endpoint)
	if proxy == nil || err != nil {
		t.Fatal("missing proxy")
	}
	path := &mediaPath{PacketConn: wire, proxy: proxy, peers: []proxyPeer{{wire: addr, ice: addr}}}
	send(path, 2, true)
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeCustom, URL: "http://other.invalid:1080"})
	send(path, 2, false)
	route.UseProxy(&network.Proxy{Mode: network.ProxyModeDirect})
	send(path, 2, false)
}
