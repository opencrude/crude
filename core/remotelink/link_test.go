package remotelink

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// pipeCarrier is an in-memory message carrier.
type pipeCarrier struct {
	in, out   chan []byte
	closed    chan struct{}
	peer      *pipeCarrier
	closeOnce sync.Once
	tamper    func([]byte) []byte
}

func carrierPair() (*pipeCarrier, *pipeCarrier) {
	a2b, b2a := make(chan []byte, 64), make(chan []byte, 64)
	a := &pipeCarrier{in: b2a, out: a2b, closed: make(chan struct{})}
	b := &pipeCarrier{in: a2b, out: b2a, closed: make(chan struct{})}
	a.peer, b.peer = b, a
	return a, b
}

func (c *pipeCarrier) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case m := <-c.in:
		return m, nil
	case <-c.closed:
		return nil, io.EOF
	case <-c.peer.closed:
		select {
		case m := <-c.in:
			return m, nil
		default:
		}
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *pipeCarrier) WriteMessage(ctx context.Context, b []byte) error {
	b = bytes.Clone(b)
	if c.tamper != nil {
		b = c.tamper(b)
	}
	select {
	case c.out <- b:
		return nil
	case <-c.closed:
		return io.ErrClosedPipe
	case <-c.peer.closed:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *pipeCarrier) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

type testHost struct {
	mu       sync.Mutex
	open     bool
	devices  map[PublicIdentity]string
	approve  bool
	pairErr  error
	requests []PairRequest
}

func newTestHost() *testHost { return &testHost{devices: map[PublicIdentity]string{}} }

func (h *testHost) Device(_ context.Context, id PublicIdentity) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if d, ok := h.devices[id]; ok {
		return d, nil
	}
	return "", errors.New("unknown")
}

func (h *testHost) PairingOpen() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.open }

func (h *testHost) Pair(_ context.Context, r PairRequest) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests = append(h.requests, r)
	return h.approve, h.pairErr
}

func (h *testHost) Register(_ context.Context, id PublicIdentity, _ string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.devices[id] = id.DeviceID()
	return id.DeviceID(), nil
}

func mustIdentity(t testing.TB) *Identity {
	t.Helper()
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type acceptResult struct {
	link      *Link
	principal Principal
	err       error
}

func run(t *testing.T, core *Identity, host Host, config ClientConfig, wrap func(device, coreSide *pipeCarrier)) (*Link, ClientResult, acceptResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	device, coreSide := carrierPair()
	if wrap != nil {
		wrap(device, coreSide)
	}
	done := make(chan acceptResult, 1)
	go func() {
		link, principal, err := Accept(ctx, coreSide, core, host)
		done <- acceptResult{link, principal, err}
	}()
	link, result, err := Connect(ctx, device, config)
	server := <-done
	return link, result, server, err
}

func TestPairThenConnect(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.open, host.approve = true, true
	var shown SAS
	link, result, server, err := run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "Phone", CoreFingerprint: core.Public().Fingerprint(), Confirm: func(_ context.Context, s Comparison) (bool, error) {
		shown = s.SAS
		return s.HostFingerprint == core.Public().Fingerprint(), nil
	}}, nil)
	if err != nil || server.err != nil {
		t.Fatalf("pair: %v / %v", err, server.err)
	}
	if !result.Paired || result.Core != core.Public() || server.principal.DeviceID != device.Public().DeviceID() || server.principal.Name != "Phone" {
		t.Fatalf("result %+v principal %+v", result, server.principal)
	}
	if len(host.requests) != 1 || host.requests[0].SAS != shown {
		t.Fatalf("the core and the device showed different emoji: %v vs %v", host.requests, shown)
	}
	exchange(t, link, server.link)

	host.open = false
	link, _, server, err = run(t, core, host, ClientConfig{Identity: device, Core: core.Public()}, nil)
	if err != nil || server.err != nil || server.principal.DeviceID != device.Public().DeviceID() || server.principal.Paired {
		t.Fatalf("connect: %v / %v %+v", err, server.err, server.principal)
	}
	exchange(t, link, server.link)
}

// slowOwner answers a request only when the test says so.
type slowOwner struct {
	*testHost
	asked, withdrawn chan struct{}
	answer           chan bool
}

func (h slowOwner) Pair(ctx context.Context, _ PairRequest) (bool, error) {
	close(h.asked)
	select {
	case ok := <-h.answer:
		return ok, nil
	case <-ctx.Done():
		close(h.withdrawn)
		return false, ctx.Err()
	}
}

// readerCount tells how many reads of a carrier are waiting.
type readerCount struct {
	*pipeCarrier
	waiting atomic.Int32
}

func (c *readerCount) ReadMessage(ctx context.Context) ([]byte, error) {
	c.waiting.Add(1)
	defer c.waiting.Add(-1)
	return c.pipeCarrier.ReadMessage(ctx)
}

// A device that opened a pairing link answers at once. While the owner takes
// their time the core must go on reading: without a reader a WebSocket misses
// the pong, and the core drops a healthy phone in the middle of the question.
func TestOwnerCanTakeTheirTime(t *testing.T) {
	for _, leaves := range []bool{false, true} {
		core, device := mustIdentity(t), mustIdentity(t)
		host := slowOwner{testHost: newTestHost(), asked: make(chan struct{}), withdrawn: make(chan struct{}), answer: make(chan bool)}
		host.open = true
		deviceSide, coreSide := carrierPair()
		counted := &readerCount{pipeCarrier: coreSide}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		accepted := make(chan acceptResult, 1)
		go func() {
			link, principal, err := Accept(ctx, counted, core, host)
			accepted <- acceptResult{link, principal, err}
		}()
		answered := make(chan struct{})
		type connection struct {
			link *Link
			err  error
		}
		connected := make(chan connection, 1)
		go func() {
			link, _, err := Connect(ctx, deviceSide, ClientConfig{Identity: device, CoreFingerprint: core.Public().Fingerprint(), Pair: true, DeviceName: "Phone",
				Confirm: func(context.Context, Comparison) (bool, error) { close(answered); return true, nil }})
			connected <- connection{link, err}
		}()
		<-host.asked
		<-answered
		// The confirmation is read, and then the core reads on.
		deadline := time.Now().Add(5 * time.Second)
		for len(coreSide.in) > 0 || counted.waiting.Load() == 0 {
			if time.Now().After(deadline) {
				t.Fatal("nothing reads the link while the owner decides")
			}
			time.Sleep(time.Millisecond)
		}
		if leaves {
			_ = deviceSide.Close()
			select {
			case <-host.withdrawn:
			case <-ctx.Done():
				t.Fatal("the owner still sees the question of a device that left")
			}
			if r := <-accepted; r.err == nil || len(host.devices) != 0 {
				t.Fatalf("a device that left was paired: %v", r.err)
			}
			<-connected
			continue
		}
		host.answer <- true
		server, client := <-accepted, <-connected
		if server.err != nil || client.err != nil {
			t.Fatalf("pairing failed: core %v, device %v", server.err, client.err)
		}
		exchange(t, client.link, server.link) // nothing read ahead is lost
	}
}

func exchange(t *testing.T, a, b *Link) {
	t.Helper()
	want := bytes.Repeat([]byte("crude"), 30000) // several records
	go func() { _, _ = a.Write(want) }()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(b, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("device to core: %v", err)
	}
	go func() { _, _ = b.Write(want[:10]) }()
	if _, err := io.ReadFull(a, got[:10]); err != nil || !bytes.Equal(got[:10], want[:10]) {
		t.Fatalf("core to device: %v", err)
	}
	_ = a.Close()
	if _, err := b.Read(got); !errors.Is(err, io.EOF) {
		t.Fatalf("close did not reach the peer: %v", err)
	}
}

func TestRefusals(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	var refused *RefusedError
	_, _, _, err := run(t, core, host, ClientConfig{Identity: device, Core: core.Public()}, nil)
	if !errors.As(err, &refused) || refused.Code != CodeUnknownDevice {
		t.Fatalf("unknown device: %v", err)
	}
	_, _, _, err = run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", Confirm: func(context.Context, Comparison) (bool, error) { return true, nil }}, nil)
	if !errors.As(err, &refused) || refused.Code != CodePairingClosed {
		t.Fatalf("closed window: %v", err)
	}
	host.open = true
	_, _, server, err := run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", Confirm: func(context.Context, Comparison) (bool, error) { return true, nil }}, nil)
	if !errors.As(err, &refused) || refused.Code != CodePairingRefused || server.err == nil {
		t.Fatalf("owner said no: %v / %v", err, server.err)
	}
	// A typed refusal from the host reaches the device with its code, and a
	// long message is cut at a character boundary, not inside one.
	long := strings.Repeat("é", 400)
	host.pairErr = &RefusedError{Code: CodeBusy, Message: long}
	_, _, server, err = run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", Confirm: func(context.Context, Comparison) (bool, error) { return true, nil }}, nil)
	if !errors.As(err, &refused) || refused.Code != CodeBusy || !utf8.ValidString(refused.Message) || !strings.HasPrefix(long, refused.Message) || len(refused.Message) != 512 || server.err == nil {
		t.Fatalf("typed refusal: %v / %v", err, server.err)
	}
	host.pairErr = nil
	host.approve = true
	_, _, server, err = run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", Confirm: func(context.Context, Comparison) (bool, error) { return false, nil }}, nil)
	if !errors.Is(err, ErrPairingMismatch) || server.err == nil || len(host.devices) != 0 {
		t.Fatalf("device said no: %v / %v %v", err, server.err, host.devices)
	}
	other := mustIdentity(t)
	_, _, _, err = run(t, core, host, ClientConfig{Identity: device, Core: other.Public()}, nil)
	if !errors.Is(err, ErrCoreIdentity) {
		t.Fatalf("pinned identity: %v", err)
	}
	_, _, _, err = run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", CoreFingerprint: other.Public().Fingerprint(), Confirm: func(context.Context, Comparison) (bool, error) { return true, nil }}, nil)
	if !errors.Is(err, ErrCoreIdentity) {
		t.Fatalf("QR fingerprint: %v", err)
	}
}

// TestTamperedRecord checks that a changed byte ends the link.
func TestTamperedRecord(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.devices[device.Public()] = "d"
	var armed bool
	var mu sync.Mutex
	link, _, server, err := run(t, core, host, ClientConfig{Identity: device, Core: core.Public()}, func(d, _ *pipeCarrier) {
		d.tamper = func(b []byte) []byte {
			mu.Lock()
			defer mu.Unlock()
			if armed && len(b) > 5 {
				b[len(b)-1] ^= 1
			}
			return b
		}
	})
	if err != nil || server.err != nil {
		t.Fatal(err, server.err)
	}
	mu.Lock()
	armed = true
	mu.Unlock()
	go func() { _, _ = link.Write([]byte("hello")) }()
	if _, err := server.link.Read(make([]byte, 5)); !errors.Is(err, errRecord) {
		t.Fatalf("tampered record: %v", err)
	}
}

// TestRekey sends past the record limit and checks both sides keep up.
func TestRekey(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.devices[device.Public()] = "d"
	link, _, server, err := run(t, core, host, ClientConfig{Identity: device, Core: core.Public()}, nil)
	if err != nil || server.err != nil {
		t.Fatal(err, server.err)
	}
	first := link.send.key
	go func() {
		for i := range rekeyRecords + 10 {
			if _, err := link.Write([]byte{byte(i)}); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 1)
	for i := range rekeyRecords + 10 {
		if _, err := io.ReadFull(server.link, buf); err != nil || buf[0] != byte(i) {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if link.send.key == first || server.link.recv.key != link.send.key {
		t.Fatal("keys did not move forward together")
	}
}

// TestRelayCannotSwapIdentity models an attacker who relays a pairing but
// signs with its own identity: the commitment no longer matches.
func TestRelayCannotSwapIdentity(t *testing.T) {
	core, device, attacker := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.open, host.approve = true, true
	_, _, server, err := run(t, core, host, ClientConfig{Identity: device, Pair: true, DeviceName: "x", Confirm: func(context.Context, Comparison) (bool, error) { return true, nil }}, func(d, _ *pipeCarrier) {
		d.tamper = func(b []byte) []byte {
			if len(b) > 0 && b[0] == msgDevice {
				copy(b[1+x25519Size:], attacker.Public().Bytes())
			}
			return b
		}
	})
	if err == nil || server.err == nil || len(host.devices) != 0 {
		t.Fatalf("swapped identity was admitted: %v / %v", err, server.err)
	}
}

func TestHostEmoji(t *testing.T) {
	const pin = "abcdefghijklmnopqrstuvwxyz234567"
	for _, value := range []string{pin, strings.ToUpper(pin)} {
		if got := HostEmoji(value); got != "🐴 🚀 🌳 🦋" {
			t.Fatalf("host identity changed: %q", got)
		}
	}
	if HostEmoji(pin[:31]+"6") != "🌳 🐝 🎈 🎲" || HostEmoji(pin[:31]+"0") != "" || HostEmoji("") != "" {
		t.Fatal("expected a complete host fingerprint")
	}
}

func TestSASTable(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range emojiTable {
		if seen[e.Symbol] || seen[e.Name] || e.Name == "" {
			t.Fatalf("duplicate or empty %q", e)
		}
		seen[e.Symbol], seen[e.Name] = true, true
	}
	a, b := deriveSAS([]byte("a")), deriveSAS([]byte("b"))
	if a == b || deriveSAS([]byte("a")) != a {
		t.Fatal("SAS is not a function of its input")
	}
}

func TestTruncateText(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 64, "short"},
		{"abcdef", 3, "abc"},
		{"aé", 2, "a"},
		{"🙂🙂", 5, "🙂"},
		{"bad\xffbyte", 64, "bad\uFFFDbyte"},
	} {
		if got := truncateText(c.in, c.n); got != c.want {
			t.Errorf("truncateText(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// TestCloseDoesNotWaitForStuckWrite fills the carrier while the peer reads
// nothing. Close must still return at once and fail the stuck write, and the
// peer must see the link fail.
func TestCloseDoesNotWaitForStuckWrite(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.devices[device.Public()] = "d"
	link, _, server, err := run(t, core, host, ClientConfig{Identity: device, Core: core.Public()}, nil)
	if err != nil || server.err != nil {
		t.Fatal(err, server.err)
	}
	// Fill the carrier, so the next write waits for a reader that never
	// comes. Whether Close starts before or after that write takes the
	// lock, it must not wait for it.
	out := link.carrier.(*pipeCarrier).out
	for len(out) < cap(out) {
		out <- []byte{tagRecord}
	}
	stuck := make(chan error, 1)
	go func() {
		_, err := link.Write([]byte("x"))
		stuck <- err
	}()
	closed := make(chan error, 1)
	go func() { closed <- link.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for a write that cannot finish")
	}
	if err := <-stuck; err == nil {
		t.Fatal("stuck write did not fail")
	}
	// The filler messages are not sealed records: the peer fails on the
	// first one, which is how it learns that this link is unusable.
	if _, err := server.link.Read(make([]byte, 1)); err == nil {
		t.Fatal("peer read succeeded on a closed link")
	}
}

// renamingHost registers a device under an ID of its own choosing.
type renamingHost struct{ *testHost }

func (h renamingHost) Register(context.Context, PublicIdentity, string) (string, error) {
	return "another-name", nil
}

// TestRegisterKeepsDeviceID refuses a pairing that a host stores under an ID
// other than the identity's own, because the device names itself by that ID
// every time it connects after.
func TestRegisterKeepsDeviceID(t *testing.T) {
	core, device := mustIdentity(t), mustIdentity(t)
	host := newTestHost()
	host.open, host.approve = true, true
	_, _, server, err := run(t, core, renamingHost{host}, ClientConfig{
		Identity: device, Core: core.Public(), Pair: true, DeviceName: "x",
		Confirm: func(context.Context, Comparison) (bool, error) { return true, nil },
	}, nil)
	if err == nil || server.err == nil {
		t.Fatalf("renamed device was admitted: %v / %v", err, server.err)
	}
}
