package kernelruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// This file is a minimal ZMTP 3.0 client with the NULL mechanism
// (https://rfc.zeromq.org/spec/23/). It connects the DEALER, SUB and REQ
// sockets that a Jupyter client needs to one kernel endpoint. Each socket owns
// one goroutine that dials, performs the handshake, reads messages and
// reconnects with back-off until the socket is closed.

const (
	zmtpFlagMore    = 0x01
	zmtpFlagLong    = 0x02
	zmtpFlagCommand = 0x04

	zmtpDealer = "DEALER"
	zmtpSub    = "SUB"
	zmtpReq    = "REQ"

	zmtpDialTimeout      = 2 * time.Second
	zmtpHandshakeTimeout = 5 * time.Second
	zmtpWriteTimeout     = 10 * time.Second
	zmtpMinBackoff       = 20 * time.Millisecond
	zmtpMaxBackoff       = time.Second
	// zmtpMaxMessage bounds one received message. A Jupyter output larger than
	// this is not a usable notebook output; the bound protects the core from
	// a peer that announces a huge frame.
	zmtpMaxMessage = 256 << 20
	// Each socket already has a reader and a consumer. Hand off directly:
	// do not queue multiple full-size notebook outputs behind a stalled UI.
	zmtpInboxSize = 0
)

var (
	errSocketClosed    = errors.New("the kernel connection is closed")
	errMessageTooLarge = errors.New("the kernel sent a message that is too large")
)

type zsocket struct {
	kind     string
	addr     string
	identity []byte

	// ctx stops dialling. Finish cancels it but lets a connected socket read
	// to the end of its stream; Close also closes the stream.
	ctx     context.Context
	cancel  context.CancelFunc
	closing chan struct{}
	done    chan struct{}
	inbox   chan [][]byte

	closeOnce sync.Once

	mu     sync.Mutex
	closed bool
	conn   net.Conn
	ready  chan struct{}

	writeMu sync.Mutex
}

// newSocket starts a socket of kind ("DEALER", "SUB" or "REQ") that connects
// to the TCP address addr. A SUB socket subscribes to every message.
func newSocket(kind, addr string, identity []byte) *zsocket {
	ctx, cancel := context.WithCancel(context.Background())
	s := &zsocket{
		kind:     kind,
		addr:     addr,
		identity: identity,
		ctx:      ctx,
		cancel:   cancel,
		closing:  make(chan struct{}),
		done:     make(chan struct{}),
		inbox:    make(chan [][]byte, zmtpInboxSize),
		ready:    make(chan struct{}),
	}
	go s.loop()
	return s
}

func (s *zsocket) loop() {
	defer close(s.done)
	defer close(s.inbox)
	backoff := zmtpMinBackoff
	for {
		if s.ctx.Err() != nil {
			return
		}
		conn, reader, err := s.connect()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(2*backoff, zmtpMaxBackoff)
			continue
		}
		backoff = zmtpMinBackoff
		s.setConn(conn)
		err = s.read(conn, reader)
		s.clearConn(conn)
		_ = conn.Close()
		if errors.Is(err, errSocketClosed) {
			return
		}
	}
}

func (s *zsocket) connect() (net.Conn, *bufio.Reader, error) {
	dialer := net.Dialer{Timeout: zmtpDialTimeout}
	conn, err := dialer.DialContext(s.ctx, "tcp", s.addr)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(s.ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(zmtpHandshakeTimeout))
	reader := bufio.NewReaderSize(conn, 64<<10)
	if err := zmtpHandshake(conn, reader, s.kind, s.identity); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if s.kind == zmtpSub {
		// ZMTP 3.0 subscription: a message whose body is 0x01 and the topic.
		if _, err := conn.Write(zmtpAppendFrame(nil, 0, []byte{1})); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, reader, nil
}

func (s *zsocket) read(conn net.Conn, reader *bufio.Reader) error {
	for {
		frames, command, err := zmtpReadMessage(reader, zmtpMaxMessage)
		if err != nil {
			return err
		}
		if command {
			if name, _ := zmtpCommandName(frames[0]); name == "PING" {
				s.writeCommandPong(conn, frames[0])
			}
			continue
		}
		if s.kind == zmtpReq {
			frames = zmtpStripEnvelope(frames)
		}
		select {
		case s.inbox <- frames:
		case <-s.closing:
			return errSocketClosed
		}
	}
}

func (s *zsocket) writeCommandPong(conn net.Conn, ping []byte) {
	// PING body: name, TTL (2 bytes), context. PONG echoes the context.
	var context []byte
	if len(ping) >= 1+4+2 {
		context = ping[1+4+2:]
	}
	body := append([]byte{4}, "PONG"...)
	body = append(body, context...)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(zmtpWriteTimeout))
	_, _ = conn.Write(zmtpAppendFrame(nil, zmtpFlagCommand, body))
}

func (s *zsocket) setConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		// Close ran during the handshake; the reader sees the closed stream.
		_ = conn.Close()
		return
	}
	s.conn = conn
	close(s.ready)
}

func (s *zsocket) clearConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == conn {
		s.conn = nil
		s.ready = make(chan struct{})
	}
}

// Send writes one multipart message. It waits for a connection until ctx ends.
func (s *zsocket) Send(ctx context.Context, frames [][]byte) error {
	for {
		s.mu.Lock()
		conn, ready := s.conn, s.ready
		s.mu.Unlock()
		if conn != nil {
			return s.write(conn, frames)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.closing:
			return errSocketClosed
		case <-s.done:
			return errSocketClosed
		}
	}
}

func (s *zsocket) write(conn net.Conn, frames [][]byte) error {
	if s.kind == zmtpReq {
		frames = append([][]byte{{}}, frames...)
	}
	var buf []byte
	for i, frame := range frames {
		var flags byte
		if i < len(frames)-1 {
			flags = zmtpFlagMore
		}
		buf = zmtpAppendFrame(buf, flags, frame)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(zmtpWriteTimeout))
	if _, err := conn.Write(buf); err != nil {
		// The reader sees the closed stream and reconnects.
		_ = conn.Close()
		return fmt.Errorf("send to the kernel: %w", err)
	}
	return nil
}

// Recv returns the next message. It fails once the socket stopped and every
// received message was read.
func (s *zsocket) Recv() ([][]byte, error) {
	frames, ok := <-s.inbox
	if !ok {
		return nil, errSocketClosed
	}
	return frames, nil
}

// Finish stops reconnecting. A connected socket keeps reading until its peer
// closes the stream, so messages sent before a process exit are delivered.
// After wait it closes the socket.
func (s *zsocket) Finish(wait time.Duration) {
	s.cancel()
	select {
	case <-s.done:
	case <-time.After(wait):
	}
	s.Close()
}

// Close stops the socket and joins its goroutine.
func (s *zsocket) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.closing)
		s.mu.Lock()
		s.closed = true
		if s.conn != nil {
			_ = s.conn.Close()
		}
		s.mu.Unlock()
	})
	<-s.done
}

func zmtpHandshake(conn net.Conn, reader *bufio.Reader, kind string, identity []byte) error {
	var greeting [64]byte
	greeting[0], greeting[9] = 0xFF, 0x7F
	greeting[10], greeting[11] = 3, 0
	copy(greeting[12:32], "NULL")
	if _, err := conn.Write(greeting[:]); err != nil {
		return err
	}
	var peer [64]byte
	if _, err := io.ReadFull(reader, peer[:]); err != nil {
		return fmt.Errorf("read the ZMTP greeting: %w", err)
	}
	if peer[0] != 0xFF || peer[9]&0x01 != 0x01 || peer[10] < 3 {
		return errors.New("the peer does not speak ZMTP 3")
	}
	if mechanism := string(bytes.TrimRight(peer[12:32], "\x00")); mechanism != "NULL" {
		return fmt.Errorf("the peer requires the %q security mechanism", mechanism)
	}
	body := append([]byte{5}, "READY"...)
	body = zmtpAppendProperty(body, "Socket-Type", []byte(kind))
	if kind != zmtpSub {
		body = zmtpAppendProperty(body, "Identity", identity)
	}
	if _, err := conn.Write(zmtpAppendFrame(nil, zmtpFlagCommand, body)); err != nil {
		return err
	}
	frames, command, err := zmtpReadMessage(reader, 64<<10)
	if err != nil {
		return fmt.Errorf("read the ZMTP handshake: %w", err)
	}
	if !command {
		return errors.New("the peer sent a message before its handshake")
	}
	name, data := zmtpCommandName(frames[0])
	switch name {
	case "READY":
	case "ERROR":
		if len(data) > 0 && int(data[0]) <= len(data)-1 {
			return fmt.Errorf("the peer refused the connection: %s", data[1:1+int(data[0])])
		}
		return errors.New("the peer refused the connection")
	default:
		return fmt.Errorf("unexpected ZMTP command %q", name)
	}
	peerType, err := zmtpProperty(data, "Socket-Type")
	if err != nil {
		return err
	}
	if !zmtpCompatible(kind, string(peerType)) {
		return fmt.Errorf("a %s socket cannot talk to a %s socket", kind, peerType)
	}
	return nil
}

func zmtpCompatible(kind, peer string) bool {
	switch kind {
	case zmtpDealer:
		return peer == "ROUTER" || peer == "DEALER" || peer == "REP"
	case zmtpSub:
		return peer == "PUB" || peer == "XPUB"
	case zmtpReq:
		return peer == "REP" || peer == "ROUTER"
	}
	return false
}

func zmtpAppendFrame(buf []byte, flags byte, body []byte) []byte {
	if len(body) > 255 {
		buf = append(buf, flags|zmtpFlagLong)
		buf = binary.BigEndian.AppendUint64(buf, uint64(len(body)))
	} else {
		buf = append(buf, flags, byte(len(body)))
	}
	return append(buf, body...)
}

func zmtpAppendProperty(buf []byte, name string, value []byte) []byte {
	buf = append(buf, byte(len(name)))
	buf = append(buf, name...)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(value)))
	return append(buf, value...)
}

// zmtpProperty finds a property in READY command metadata.
func zmtpProperty(data []byte, want string) ([]byte, error) {
	for len(data) > 0 {
		n := int(data[0])
		if len(data) < 1+n+4 {
			return nil, errors.New("malformed ZMTP metadata")
		}
		name := string(data[1 : 1+n])
		size := binary.BigEndian.Uint32(data[1+n : 1+n+4])
		data = data[1+n+4:]
		if uint64(size) > uint64(len(data)) {
			return nil, errors.New("malformed ZMTP metadata")
		}
		if equalFoldASCII(name, want) {
			return data[:size], nil
		}
		data = data[size:]
	}
	return nil, fmt.Errorf("the peer did not send %s", want)
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

func zmtpCommandName(body []byte) (string, []byte) {
	if len(body) == 0 || int(body[0]) > len(body)-1 {
		return "", nil
	}
	n := int(body[0])
	return string(body[1 : 1+n]), body[1+n:]
}

// zmtpReadMessage reads one message or command. Bound the total payload and
// the list of frame descriptors separately: even an empty frame costs three
// words, and a single full-size payload must still fit.
func zmtpReadMessage(reader *bufio.Reader, limit int) (frames [][]byte, command bool, err error) {
	const frameBytes = 3 * (strconv.IntSize / 8)
	maxFrames := max(1, limit/frameBytes)
	remaining := limit
	for {
		if len(frames) >= maxFrames {
			return nil, false, errMessageTooLarge
		}
		flags, err := reader.ReadByte()
		if err != nil {
			return nil, false, err
		}
		if flags&^(zmtpFlagMore|zmtpFlagLong|zmtpFlagCommand) != 0 {
			return nil, false, fmt.Errorf("invalid ZMTP frame flags 0x%02x", flags)
		}
		var size uint64
		if flags&zmtpFlagLong != 0 {
			var long [8]byte
			if _, err := io.ReadFull(reader, long[:]); err != nil {
				return nil, false, err
			}
			size = binary.BigEndian.Uint64(long[:])
		} else {
			short, err := reader.ReadByte()
			if err != nil {
				return nil, false, err
			}
			size = uint64(short)
		}
		if size > uint64(remaining) {
			return nil, false, errMessageTooLarge
		}
		remaining -= int(size)
		body, err := zmtpReadBody(reader, int(size))
		if err != nil {
			return nil, false, err
		}
		if flags&zmtpFlagCommand != 0 {
			if len(frames) > 0 || flags&zmtpFlagMore != 0 {
				return nil, false, errors.New("a ZMTP command must be one frame")
			}
			return [][]byte{body}, true, nil
		}
		frames = append(frames, body)
		if flags&zmtpFlagMore == 0 {
			return frames, false, nil
		}
	}
}

func zmtpReadBody(reader *bufio.Reader, size int) ([]byte, error) {
	// A length header alone must not reserve a large output. Wait for
	// the socket's existing read buffer to fill before allocating the
	// final slice. Read the rest straight into it, without a second copy.
	if size > reader.Size() {
		if prefix, err := reader.Peek(reader.Size()); err != nil {
			if err == io.EOF && len(prefix) != 0 {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	body := make([]byte, size)
	_, err := io.ReadFull(reader, body)
	return body, err
}

// zmtpStripEnvelope removes a REQ reply's envelope: the frames up to and
// including the first empty delimiter.
func zmtpStripEnvelope(frames [][]byte) [][]byte {
	for i, frame := range frames {
		if len(frame) == 0 {
			return frames[i+1:]
		}
	}
	return frames
}
