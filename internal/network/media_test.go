package network

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"testing"
	"time"
)

// A server can leave either negotiation unanswered. Cancellation must
// interrupt every dial and handshake and leave no connection behind.
func TestCancelMediaProxy(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			proxy := Proxy{Mode: ProxyModeCustom, URL: scheme + "://" + l.Addr().String()}
			var route Route
			route.UseProxy(&proxy)
			endpoint, _ := url.Parse("https://voice.invalid/calls")
			tr := route.Client(0).Transport.(*Transport)
			plan, err := tr.MediaProxy(endpoint)
			if err != nil || plan == nil {
				t.Fatal("missing proxy", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				u, c, refused := plan.Open(ctx, true, netip.MustParseAddrPort("192.0.2.1:443"))
				if u != nil || c != nil || refused {
					t.Error("cancelled call kept a tunnel")
				}
			}()
			var conns []net.Conn
			for len(conns) < 2 {
				_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
				c, err := l.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				conns = append(conns, c)
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				var b [1]byte
				if _, err := io.ReadFull(c, b[:]); err != nil {
					t.Fatal(err)
				}
				if scheme == "https" {
					if b[0] != 22 {
						t.Fatal("plain connection to TLS proxy")
					}
					break
				}
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("hung during handshake")
			}
			for _, c := range conns {
				if _, e := io.Copy(io.Discard, c); e != nil {
					if x, ok := e.(net.Error); ok && x.Timeout() {
						t.Fatal("leaked a socket")
					}
				}
			}
			proxy.DirectCalls = true
			route.UseProxy(&proxy)
			if plan.Current() {
				t.Fatal("ignored policy change")
			}
		})
	}
}

// A SOCKS proxy can send a fragmented or unrelated packet before the
// real one. A fragmented prefix must never reach the decoder.
func TestMediaUDPEnvelope(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	_ = local.SetDeadline(time.Now().Add(2 * time.Second))
	_ = remote.SetDeadline(time.Now().Add(2 * time.Second))
	a := association{Conn: local}
	for _, address := range []string{"192.0.2.77:3478", "[2001:db8::7]:3478"} {
		target := netip.MustParseAddrPort(address)
		want := []byte{0, 0, 0, 1}
		if target.Addr().Is6() {
			want[3] = 4
		}
		want = append(want, target.Addr().AsSlice()...)
		want = binary.BigEndian.AppendUint16(want, target.Port())
		packet := []byte{1, 2, 3}
		want = append(want, packet...)
		done := make(chan error, 1)
		go func() { _, e := a.WriteTo(packet, net.UDPAddrFromAddrPort(target)); done <- e }()
		var wire [100]byte
		n, e := remote.Read(wire[:])
		if e != nil || !bytes.Equal(wire[:n], want) {
			t.Fatalf("envelope: %x %v", wire[:n], e)
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		go func() {
			bad := bytes.Clone(want)
			bad[2] = 1
			bad[len(bad)-1] = 4
			_, _ = remote.Write(bad)
			_, _ = remote.Write(bad[:5])
			_, e := remote.Write(want)
			done <- e
		}()
		n, src, e := a.ReadFrom(wire[:])
		if e != nil || src.String() != address || !bytes.Equal(wire[:n], packet) {
			t.Fatalf("received %x from %v: %v", wire[:n], src, e)
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}

func TestMediaStreamRecords(t *testing.T) {
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	_ = local.SetDeadline(time.Now().Add(2 * time.Second))
	_ = remote.SetDeadline(time.Now().Add(2 * time.Second))
	peer := net.UDPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.77:443"))
	stream := framedMedia{Conn: local, peer: peer}
	var dst [4]byte
	done := make(chan error, 1)
	go func() {
		for _, b := range []byte{0, 0, 0, 3, 1, 2, 3, 0, 8} {
			if _, e := remote.Write([]byte{b}); e != nil {
				done <- e
				return
			}
		}
		done <- nil
	}()
	n, a, err := stream.ReadFrom(dst[:])
	if err != nil || a.String() != peer.String() || n != 3 || !bytes.Equal(dst[:n], []byte{1, 2, 3}) {
		t.Fatalf("record: %x %v %v", dst, a, err)
	}
	if _, _, err = stream.ReadFrom(dst[:]); err != io.ErrShortBuffer {
		t.Fatalf("oversize: %v", err)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

// A proxy that refuses UDP can take longer than the grace period to
// establish the one usable tunnel. A slow second handshake must not keep
// the first one waiting for the whole connection timeout.
func TestMediaSlowHandshake(t *testing.T) {
	for _, stall := range []bool{false, true} {
		t.Run(map[bool]string{false: "slow CONNECT", true: "silent SOCKS"}[stall], func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			var wg sync.WaitGroup
			wg.Go(func() {
				for range 2 {
					c, e := l.Accept()
					if e != nil {
						return
					}
					wg.Go(func() {
						defer c.Close()
						_ = c.SetDeadline(time.Now().Add(8 * time.Second))
						r := bufio.NewReader(c)
						b, e := r.Peek(1)
						if e != nil {
							return
						}
						if b[0] == 5 {
							if !stall {
								return
							}
						} else {
							if _, e := http.ReadRequest(r); e != nil {
								return
							}
							if !stall {
								time.Sleep(2200 * time.Millisecond)
							}
							_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
						}
						_, _ = io.Copy(io.Discard, r)
					})
				}
			})
			var route Route
			route.UseProxy(&Proxy{Mode: ProxyModeCustom, URL: "http://" + l.Addr().String()})
			tr, _ := route.Transport(7*time.Second, 0)
			ep, _ := url.Parse("https://voice.invalid/calls")
			m, _ := tr.(*Transport).MediaProxy(ep)
			start := time.Now()
			u, c, _ := m.Open(t.Context(), true, netip.MustParseAddrPort("192.0.2.77:443"))
			elapsed := time.Since(start)
			if u != nil {
				u.Close()
				t.Error("unexpected UDP")
			}
			if c != nil {
				c.Close()
			}
			l.Close()
			wg.Wait()
			if c == nil || elapsed > 5*time.Second {
				t.Fatalf("working path open=%v after %v", c != nil, elapsed)
			}
		})
	}
}

func TestMediaRefusal(t *testing.T) {
	for _, err := range []error{nil, io.EOF, context.DeadlineExceeded, socks5Refusal(1), socks5Refusal(3), socks5Refusal(4), socks5Refusal(5), socks5Refusal(6), connectStatus(408), connectStatus(429), connectStatus(502)} {
		if mediaRefusal(err) {
			t.Errorf("stopped reconnecting on %v", err)
		}
	}
	for _, err := range []error{ErrProxySignIn, socks5Refusal(7), connectStatus(400), connectStatus(403), connectStatus(407)} {
		if !mediaRefusal(err) {
			t.Errorf("retries a refusal: %v", err)
		}
	}
}
