package kernelruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// fakePeer is the bound side of one ZMTP connection, as a kernel's sockets are.
type fakePeer struct {
	conn   net.Conn
	reader *bufio.Reader
	ready  []byte // the client's READY body
}

func listenPeer(t *testing.T) (net.Listener, string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, l.Addr().String()
}

func acceptPeer(t *testing.T, l net.Listener, socketType string) *fakePeer {
	t.Helper()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	var greeting [64]byte
	if _, err := io.ReadFull(reader, greeting[:]); err != nil {
		t.Fatal(err)
	}
	if greeting[0] != 0xFF || greeting[9] != 0x7F || greeting[10] != 3 || string(bytes.TrimRight(greeting[12:32], "\x00")) != "NULL" {
		t.Fatalf("bad client greeting %v", greeting)
	}
	var mine [64]byte
	mine[0], mine[9], mine[10], mine[11] = 0xFF, 0x7F, 3, 1
	copy(mine[12:], "NULL")
	if _, err := conn.Write(mine[:]); err != nil {
		t.Fatal(err)
	}
	frames, command, err := zmtpReadMessage(reader, 1<<20)
	if err != nil || !command {
		t.Fatalf("READY: %v %v", command, err)
	}
	name, data := zmtpCommandName(frames[0])
	if name != "READY" {
		t.Fatalf("command %q", name)
	}
	body := append([]byte{5}, "READY"...)
	body = zmtpAppendProperty(body, "Socket-Type", []byte(socketType))
	if _, err := conn.Write(zmtpAppendFrame(nil, zmtpFlagCommand, body)); err != nil {
		t.Fatal(err)
	}
	return &fakePeer{conn: conn, reader: reader, ready: data}
}

func (p *fakePeer) send(t *testing.T, frames ...[]byte) {
	t.Helper()
	var buf []byte
	for i, f := range frames {
		var flags byte
		if i < len(frames)-1 {
			flags = zmtpFlagMore
		}
		buf = zmtpAppendFrame(buf, flags, f)
	}
	if _, err := p.conn.Write(buf); err != nil {
		t.Fatal(err)
	}
}

func (p *fakePeer) recv(t *testing.T) [][]byte {
	t.Helper()
	frames, command, err := zmtpReadMessage(p.reader, 1<<30)
	if err != nil || command {
		t.Fatalf("recv: command=%v err=%v", command, err)
	}
	return frames
}

func recvTimeout(t *testing.T, s *zsocket) [][]byte {
	t.Helper()
	type result struct {
		frames [][]byte
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		f, err := s.Recv()
		ch <- result{f, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.frames
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for a message")
		return nil
	}
}

func TestZMTPDealerRoundTrip(t *testing.T) {
	l, addr := listenPeer(t)
	s := newSocket(zmtpDealer, addr, []byte("ident"))
	defer s.Close()
	peer := acceptPeer(t, l, "ROUTER")
	if id, err := zmtpProperty(peer.ready, "Identity"); err != nil || string(id) != "ident" {
		t.Fatalf("identity %q %v", id, err)
	}
	if kind, _ := zmtpProperty(peer.ready, "socket-type"); string(kind) != "DEALER" {
		t.Fatalf("socket type %q", kind)
	}
	big := bytes.Repeat([]byte("x"), 70000)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Send(ctx, [][]byte{[]byte("a"), {}, big}); err != nil {
		t.Fatal(err)
	}
	got := peer.recv(t)
	if len(got) != 3 || string(got[0]) != "a" || len(got[1]) != 0 || !bytes.Equal(got[2], big) {
		t.Fatalf("peer got %d frames", len(got))
	}
	// A PING from the peer is answered and not delivered as a message.
	ping := append([]byte{4}, "PING"...)
	ping = append(ping, 0, 10, 'c', 't', 'x')
	if _, err := peer.conn.Write(zmtpAppendFrame(nil, zmtpFlagCommand, ping)); err != nil {
		t.Fatal(err)
	}
	frames, command, err := zmtpReadMessage(peer.reader, 1<<20)
	if err != nil || !command {
		t.Fatalf("pong: %v %v", command, err)
	}
	if name, data := zmtpCommandName(frames[0]); name != "PONG" || string(data) != "ctx" {
		t.Fatalf("pong = %q %q", name, data)
	}
	peer.send(t, []byte("reply"), big)
	in := recvTimeout(t, s)
	if len(in) != 2 || string(in[0]) != "reply" || !bytes.Equal(in[1], big) {
		t.Fatalf("socket got %q", in[0])
	}
}

func TestZMTPReqAndSub(t *testing.T) {
	l, addr := listenPeer(t)
	req := newSocket(zmtpReq, addr, nil)
	defer req.Close()
	peer := acceptPeer(t, l, "REP")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := req.Send(ctx, [][]byte{[]byte("ping")}); err != nil {
		t.Fatal(err)
	}
	got := peer.recv(t)
	if len(got) != 2 || len(got[0]) != 0 || string(got[1]) != "ping" {
		t.Fatalf("REQ envelope %q", got)
	}
	peer.send(t, []byte{}, []byte("ping"))
	if in := recvTimeout(t, req); len(in) != 1 || string(in[0]) != "ping" {
		t.Fatalf("REQ reply %q", in)
	}

	l2, addr2 := listenPeer(t)
	sub := newSocket(zmtpSub, addr2, nil)
	defer sub.Close()
	pub := acceptPeer(t, l2, "XPUB")
	if subscribe := pub.recv(t); len(subscribe) != 1 || !bytes.Equal(subscribe[0], []byte{1}) {
		t.Fatalf("subscription %q", subscribe)
	}
	pub.send(t, []byte("topic"), []byte("body"))
	if in := recvTimeout(t, sub); len(in) != 2 || string(in[1]) != "body" {
		t.Fatalf("SUB got %q", in)
	}
}

func TestZMTPReconnectsAfterDrop(t *testing.T) {
	l, addr := listenPeer(t)
	s := newSocket(zmtpDealer, addr, []byte("id"))
	defer s.Close()
	first := acceptPeer(t, l, "ROUTER")
	_ = first.conn.Close()
	second := acceptPeer(t, l, "ROUTER")
	second.send(t, []byte("again"))
	if in := recvTimeout(t, s); string(in[0]) != "again" {
		t.Fatalf("got %q", in)
	}
}

func TestZMTPRejectsOversizedFrame(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteByte(zmtpFlagLong)
	_ = binary.Write(&buf, binary.BigEndian, uint64(1)<<62)
	if _, _, err := zmtpReadMessage(bufio.NewReader(&buf), zmtpMaxMessage); !errors.Is(err, errMessageTooLarge) {
		t.Fatalf("err = %v", err)
	}
	// The limit covers the whole message, not one frame.
	var multi []byte
	multi = zmtpAppendFrame(multi, zmtpFlagMore, make([]byte, 600))
	multi = zmtpAppendFrame(multi, 0, make([]byte, 600))
	if _, _, err := zmtpReadMessage(bufio.NewReader(bytes.NewReader(multi)), 1000); !errors.Is(err, errMessageTooLarge) {
		t.Fatalf("multi-frame err = %v", err)
	}
	if _, _, err := zmtpReadMessage(bufio.NewReader(bytes.NewReader([]byte{0x80, 0})), 10); err == nil {
		t.Fatal("reserved flag bits accepted")
	}
}

// A peer that accepts the connection but never greets must not keep the
// socket's goroutine alive after Close.
func TestZMTPCloseDuringStalledHandshake(t *testing.T) {
	l, addr := listenPeer(t)
	s := newSocket(zmtpDealer, addr, nil)
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while the handshake was stalled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Send(ctx, [][]byte{[]byte("x")}); !errors.Is(err, errSocketClosed) {
		t.Fatalf("send after close: %v", err)
	}
	if _, err := s.Recv(); !errors.Is(err, errSocketClosed) {
		t.Fatalf("recv after close: %v", err)
	}
}

func TestZMTPRejectsIncompatiblePeer(t *testing.T) {
	l, addr := listenPeer(t)
	s := newSocket(zmtpSub, addr, nil)
	defer s.Close()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	var greeting [64]byte
	_, _ = io.ReadFull(reader, greeting[:])
	var mine [64]byte
	mine[0], mine[9], mine[10] = 0xFF, 0x7F, 3
	copy(mine[12:], "NULL")
	_, _ = conn.Write(mine[:])
	_, _, _ = zmtpReadMessage(reader, 1<<20)
	body := zmtpAppendProperty(append([]byte{5}, "READY"...), "Socket-Type", []byte("ROUTER"))
	_, _ = conn.Write(zmtpAppendFrame(nil, zmtpFlagCommand, body))
	// The client closes the connection instead of subscribing.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := zmtpReadMessage(reader, 1<<20); err == nil {
		t.Fatal("client kept talking to an incompatible peer")
	}
}

func TestZMTPSendWaitsForConnection(t *testing.T) {
	l, addr := listenPeer(t)
	_ = l.Close() // nothing listens yet
	s := newSocket(zmtpDealer, addr, nil)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := s.Send(ctx, [][]byte{[]byte("x")}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	l2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("the port was taken: %v", err)
	}
	defer func() { _ = l2.Close() }()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Send(ctx, [][]byte{[]byte("late")})
	}()
	peer := acceptPeer(t, l2, "ROUTER")
	if got := peer.recv(t); string(got[0]) != "late" {
		t.Fatalf("got %q", got)
	}
}
