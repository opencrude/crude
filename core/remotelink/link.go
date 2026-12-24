package remotelink

import (
	"context"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// Carrier moves whole binary messages in order. A WebSocket is the
// production carrier; it provides no confidentiality that the link relies on.
type Carrier interface {
	ReadMessage(ctx context.Context) ([]byte, error)
	WriteMessage(ctx context.Context, b []byte) error
	Close() error
}

// MaxMessage bounds one carrier message in either direction.
const MaxMessage = 64 << 10

const (
	maxRecordData = 32 << 10
	// A sender moves to the next key after this many records, bytes or time,
	// whichever comes first, and erases the old one. Recorded traffic stays
	// unreadable after a later key leak.
	rekeyRecords = 1 << 14
	rekeyBytes   = 64 << 20
	rekeyAfter   = 5 * time.Minute
)

const (
	tagRecord byte = 0x10

	innerData        byte = 0
	innerRekey       byte = 1
	innerPairConfirm byte = 2
	innerPairResult  byte = 3
	innerClose       byte = 4
)

var (
	// ErrClosed reports use of a link after it closed.
	ErrClosed = errors.New("remotelink: closed")
	errRecord = errors.New("remotelink: record failed authentication")
)

type direction struct {
	key     [32]byte
	aead    cipher.AEAD
	counter uint64
	bytes   int
	started time.Time
}

func newDirection(key []byte) direction {
	var d direction
	copy(d.key[:], key)
	d.reset()
	return d
}

func (d *direction) reset() {
	aead, err := chacha20poly1305.New(d.key[:])
	if err != nil {
		panic(err) // fixed key size
	}
	d.aead, d.counter, d.bytes, d.started = aead, 0, 0, time.Now()
}

func (d *direction) ratchet() {
	next, err := hkdf.Expand(sha256.New, d.key[:], "crude link rekey v1", 32)
	if err != nil {
		panic(err)
	}
	copy(d.key[:], next)
	clear(next)
	d.reset()
}

func (d *direction) due() bool {
	return d.counter >= rekeyRecords || d.bytes >= rekeyBytes || time.Since(d.started) >= rekeyAfter
}

func (d *direction) nonce() []byte {
	var n [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(n[4:], d.counter)
	return n[:]
}

// Link is an established, authenticated and encrypted channel. It is an
// ordered byte stream for the session multiplexer above it.
type Link struct {
	carrier Carrier

	writeMu sync.Mutex
	send    direction

	readMu  sync.Mutex
	recv    direction
	pending []byte
	// ahead has the record of a read that began before anyone asked for it.
	ahead chan aheadRecord

	closeOnce sync.Once
	done      chan struct{}
}

func newLink(carrier Carrier, sendKey, recvKey []byte) *Link {
	return &Link{carrier: carrier, send: newDirection(sendKey), recv: newDirection(recvKey), done: make(chan struct{})}
}

func (l *Link) seal(inner byte, data []byte) []byte {
	plain := make([]byte, 0, 1+len(data))
	plain = append(plain, inner)
	plain = append(plain, data...)
	out := make([]byte, 1, 1+len(plain)+chacha20poly1305.Overhead)
	out[0] = tagRecord
	out = l.send.aead.Seal(out, l.send.nonce(), plain, out[:1])
	l.send.counter++
	l.send.bytes += len(plain)
	return out
}

// writeRecord sends one inner record and moves to the next key when due.
func (l *Link) writeRecord(ctx context.Context, inner byte, data []byte) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	return l.writeRecordLocked(ctx, inner, data)
}

func (l *Link) writeRecordLocked(ctx context.Context, inner byte, data []byte) error {
	select {
	case <-l.done:
		return ErrClosed
	default:
	}
	if err := l.carrier.WriteMessage(ctx, l.seal(inner, data)); err != nil {
		return err
	}
	if l.send.due() {
		if err := l.carrier.WriteMessage(ctx, l.seal(innerRekey, nil)); err != nil {
			return err
		}
		l.send.ratchet()
	}
	return nil
}

type aheadRecord struct {
	kind byte
	data []byte
	err  error
}

// readAhead starts the next read now, for a side that waits for something else
// than the peer. A carrier needs a reader all the time: a WebSocket sees the
// peer's pong, and its close, only during a read. The next readRecord takes
// the record. A caller that takes it from the channel instead ends the link.
func (l *Link) readAhead() <-chan aheadRecord {
	ahead := make(chan aheadRecord, 1)
	l.ahead = ahead
	go func() {
		// A canceled read closes a WebSocket, so only closing the link ends it.
		kind, data, err := l.nextRecord(context.Background())
		ahead <- aheadRecord{kind, data, err}
	}()
	return ahead
}

// readRecord returns the next inner record other than a key change.
func (l *Link) readRecord(ctx context.Context) (byte, []byte, error) {
	if l.ahead == nil {
		return l.nextRecord(ctx)
	}
	select {
	case r := <-l.ahead:
		l.ahead = nil
		return r.kind, r.data, r.err
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (l *Link) nextRecord(ctx context.Context) (byte, []byte, error) {
	for {
		msg, err := l.carrier.ReadMessage(ctx)
		if err != nil {
			return 0, nil, err
		}
		if len(msg) < 1+chacha20poly1305.Overhead+1 || len(msg) > MaxMessage || msg[0] != tagRecord {
			return 0, nil, errRecord
		}
		plain, err := l.recv.aead.Open(nil, l.recv.nonce(), msg[1:], msg[:1])
		if err != nil {
			return 0, nil, errRecord
		}
		l.recv.counter++
		l.recv.bytes += len(plain)
		if plain[0] == innerRekey {
			if len(plain) != 1 {
				return 0, nil, errRecord
			}
			l.recv.ratchet()
			continue
		}
		return plain[0], plain[1:], nil
	}
}

// Read returns decrypted session bytes.
func (l *Link) Read(p []byte) (int, error) {
	l.readMu.Lock()
	defer l.readMu.Unlock()
	for len(l.pending) == 0 {
		kind, data, err := l.readRecord(context.Background())
		if err != nil {
			select {
			case <-l.done:
				return 0, io.EOF
			default:
			}
			return 0, err
		}
		switch kind {
		case innerData:
			l.pending = data
		case innerClose:
			return 0, io.EOF
		default:
			return 0, errRecord
		}
	}
	n := copy(p, l.pending)
	l.pending = l.pending[n:]
	return n, nil
}

// Write encrypts session bytes in bounded records.
func (l *Link) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), maxRecordData)]
		if err := l.writeRecord(context.Background(), innerData, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

// Close tells the peer, then closes the carrier. A write that is in progress,
// perhaps stuck behind a peer that stopped reading, does not delay it: the
// peer then sees the carrier end instead of the close record, and the stuck
// write fails as the carrier closes.
func (l *Link) Close() error {
	var err error
	l.closeOnce.Do(func() {
		if l.writeMu.TryLock() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = l.writeRecordLocked(ctx, innerClose, nil)
			cancel()
			l.writeMu.Unlock()
		}
		close(l.done)
		err = l.carrier.Close()
	})
	return err
}
