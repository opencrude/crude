package browsersession

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"crude/core/remotelink"
	"crude/internal/termstream"
)

// memCarrier is one end of an in-memory message pipe.
type memCarrier struct {
	in, out chan []byte
	done    chan struct{}
	peer    *memCarrier
	once    sync.Once
}

func memPair() (*memCarrier, *memCarrier) {
	ab, ba := make(chan []byte, 256), make(chan []byte, 256)
	a := &memCarrier{in: ba, out: ab, done: make(chan struct{})}
	b := &memCarrier{in: ab, out: ba, done: make(chan struct{})}
	a.peer, b.peer = b, a
	return a, b
}

func (c *memCarrier) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case m := <-c.in:
		return m, nil
	case <-c.done:
		return nil, io.EOF
	case <-c.peer.done:
		select {
		case m := <-c.in:
			return m, nil
		default:
			return nil, io.EOF
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *memCarrier) WriteMessage(ctx context.Context, b []byte) error {
	select {
	case c.out <- bytes.Clone(b):
		return nil
	case <-c.done:
		return io.ErrClosedPipe
	case <-c.peer.done:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *memCarrier) Close() error { c.once.Do(func() { close(c.done) }); return nil }

// coreHost admits one pairing and remembers the device.
type coreHost struct {
	mu      sync.Mutex
	devices map[string]string // fingerprint to device id
	asked   chan remotelink.PairRequest
}

func (h *coreHost) Device(_ context.Context, id remotelink.PublicIdentity) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if device, ok := h.devices[id.Fingerprint()]; ok {
		return device, nil
	}
	return "", &remotelink.RefusedError{Code: "unknown_device", Message: "This device is not paired."}
}

func (h *coreHost) PairingOpen() bool { return true }

func (h *coreHost) Pair(_ context.Context, r remotelink.PairRequest) (bool, error) {
	h.asked <- r
	return true, nil
}

func (h *coreHost) Register(_ context.Context, id remotelink.PublicIdentity, _ string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.devices[id.Fingerprint()] = id.DeviceID()
	return id.DeviceID(), nil
}

// pageLog is the page side of a session: what a person would see.
type pageLog struct {
	recorder
	mu        sync.Mutex
	sas       chan remotelink.SAS
	pairedTo  chan string
	seed      []byte
	isOpen    chan struct{}
	notices   []termstream.Notification
	withdrawn []string
	keyboard  []byte
	picks     []termstream.Cell
	touch     termstream.Touch
	runOn     string
}

func newPageLog() *pageLog {
	return &pageLog{sas: make(chan remotelink.SAS, 1), pairedTo: make(chan string, 1), isOpen: make(chan struct{}, 1)}
}

func (p *pageLog) Terminal(b []byte) { p.mu.Lock(); p.recorder.Terminal(b); p.mu.Unlock() }
func (p *pageLog) Graphics(c GraphicsChange) {
	p.mu.Lock()
	p.recorder.Graphics(c)
	p.mu.Unlock()
}
func (p *pageLog) Clipboard(s string)              { p.mu.Lock(); p.recorder.Clipboard(s); p.mu.Unlock() }
func (p *pageLog) Pairing(c remotelink.Comparison) { p.sas <- c.SAS }
func (p *pageLog) Connected()                      { p.isOpen <- struct{}{} }
func (p *pageLog) Keyboard(mode byte) {
	p.mu.Lock()
	p.keyboard = append(p.keyboard, mode)
	p.mu.Unlock()
}
func (p *pageLog) PickFiles(cell termstream.Cell) {
	p.mu.Lock()
	p.picks = append(p.picks, cell)
	p.mu.Unlock()
}
func (p *pageLog) Ahead(termstream.Ahead) {}
func (p *pageLog) Sound([]byte)           {}

func (p *pageLog) Touch(state termstream.Touch) {
	p.mu.Lock()
	p.touch = state
	p.mu.Unlock()
}
func (p *pageLog) RunOn(choice string) {
	p.mu.Lock()
	p.runOn = choice
	p.mu.Unlock()
}
func (p *pageLog) Withdraw(key string) {
	p.mu.Lock()
	p.withdrawn = append(p.withdrawn, key)
	p.mu.Unlock()
}
func (p *pageLog) Notify(n termstream.Notification) {
	p.mu.Lock()
	p.notices = append(p.notices, n)
	p.mu.Unlock()
}
func (p *pageLog) Paired(seed []byte, core, device string) {
	p.mu.Lock()
	p.seed = seed
	p.mu.Unlock()
	p.pairedTo <- core + "/" + device
}

type shellEnd struct {
	link  *remotelink.Link
	r     *termstream.Reader
	w     *termstream.Writer
	hello termstream.Hello
}

// startCore runs the core side of one connection and reads the viewer's
// Hello, as the core's /terminal endpoint does.
func startCore(t *testing.T, ctx context.Context, carrier remotelink.Carrier, identity *remotelink.Identity, host *coreHost) <-chan shellEnd {
	t.Helper()
	ends := make(chan shellEnd, 1)
	go func() {
		defer close(ends)
		link, _, err := remotelink.Accept(ctx, carrier, identity, host)
		if err != nil {
			return
		}
		r := termstream.NewReader(link)
		frame, err := r.Read()
		if err != nil || frame.Kind != termstream.KindHello {
			t.Errorf("first frame %v: %v", frame.Kind, err)
			return
		}
		hello, err := termstream.DecodeHello(frame.Data)
		if err != nil {
			t.Error(err)
			return
		}
		ends <- shellEnd{link: link, r: r, w: termstream.NewWriter(link), hello: hello}
	}()
	return ends
}

type runResult struct {
	end termstream.Close
	err error
}

func startSession(ctx context.Context, s *Session, carrier remotelink.Carrier) <-chan runResult {
	done := make(chan runResult, 1)
	go func() {
		end, err := s.Run(ctx, carrier)
		done <- runResult{end, err}
	}()
	return done
}

func wait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

func TestSessionPairsThenCarriesTheShell(t *testing.T) {
	ctx := t.Context()
	coreIdentity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host := &coreHost{devices: map[string]string{}, asked: make(chan remotelink.PairRequest, 1)}
	page := newPageLog()
	size := termstream.Size{Cols: 50, Rows: 20, Width: 500, Height: 400}
	s := New(Config{Pair: true, DeviceName: "Phone", CoreFingerprint: coreIdentity.Public().Fingerprint(), Size: size}, page)

	browser, coreSide := memPair()
	ends := startCore(t, ctx, coreSide, coreIdentity, host)
	done := startSession(ctx, s, browser)

	shown := wait(t, page.sas, "emoji on the page")
	request := wait(t, host.asked, "pairing request on the core")
	if shown != request.SAS || request.Name != "Phone" {
		t.Fatalf("page shows %v, core shows %v for %q", shown.Symbols(), request.SAS.Symbols(), request.Name)
	}
	s.Answer(true)
	pairedTo := wait(t, page.pairedTo, "paired event")
	page.mu.Lock()
	kept, err := remotelink.IdentityFromSeed(page.seed)
	page.mu.Unlock()
	if err != nil || pairedTo != coreIdentity.Public().Fingerprint()+"/"+kept.Public().DeviceID() ||
		host.devices[kept.Public().Fingerprint()] == "" {
		t.Fatalf("paired to %q (%v); core knows %v", pairedTo, err, host.devices)
	}
	shell := wait(t, ends, "shell stream")
	wait(t, page.isOpen, "connected event")
	if shell.hello.Version != termstream.Version || shell.hello.Size != size {
		t.Fatalf("hello %+v", shell.hello)
	}

	// Output with a size query: the page's geometry answers it as input.
	if err := shell.w.Output([]byte("hi\x1b[18t")); err != nil {
		t.Fatal(err)
	}
	if frame, err := shell.r.Read(); err != nil || frame.Kind != termstream.KindInput || string(frame.Data) != "\x1b[8;20;50t" {
		t.Fatalf("size answer %v %q: %v", frame.Kind, frame.Data, err)
	}
	s.Input([]byte("typed"))
	s.Resize(termstream.Size{Cols: 60, Rows: 30})
	s.Resize(termstream.Size{}) // not a size: never sent
	s.Event(termstream.Event{Kind: termstream.EventActivated, Key: "build"})
	want := []termstream.Frame{
		{Kind: termstream.KindInput, Data: []byte("typed")},
		{Kind: termstream.KindResize, Data: termstream.EncodeSize(termstream.Size{Cols: 60, Rows: 30}, nil)},
		{Kind: termstream.KindEvent, Data: termstream.EncodeEvent(termstream.Event{Kind: termstream.EventActivated, Key: "build"})},
	}
	for _, f := range want {
		frame, err := shell.r.Read()
		if err != nil || frame.Kind != f.Kind || !bytes.Equal(frame.Data, f.Data) {
			t.Fatalf("shell got %v %q (%v), want %v %q", frame.Kind, frame.Data, err, f.Kind, f.Data)
		}
	}

	notice := termstream.Notification{Key: "build", Title: "Build", Body: "Done"}
	_ = shell.w.Write(termstream.KindNotify, termstream.EncodeNotification(notice))
	_ = shell.w.Write(termstream.KindWithdraw, []byte("build"))
	// The shell asks for the on-screen keyboard for code, then puts it away,
	// and asks the device for files to drop on a composer cell.
	_ = shell.w.Write(termstream.KindKeyboard, []byte{termstream.KeyboardKeys})
	_ = shell.w.Write(termstream.KindKeyboard, []byte{termstream.KeyboardHidden})
	_ = shell.w.Write(termstream.KindPickFiles, termstream.EncodeCell(termstream.Cell{X: 40, Y: 51}))
	// A page that follows two ways, with selected text whose end is below it.
	touch := termstream.Touch{Areas: []termstream.TouchArea{{X: 1, Y: 3, W: 43, H: 40, Columns: true, Rows: true}},
		Picked: &termstream.Picked{First: &termstream.Cell{X: 0, Y: 7}}}
	_ = shell.w.Write(termstream.KindTouch, termstream.EncodeTouch(touch))
	_ = shell.w.Write(termstream.KindRunOn, []byte(termstream.RunOnDevice))
	_ = shell.w.Write(termstream.KindClose, termstream.EncodeClose(termstream.Close{Reason: termstream.CloseExited, Message: "The shell quit."}))
	result := wait(t, done, "end of the session")
	if result.err != nil || result.end.Reason != termstream.CloseExited {
		t.Fatalf("session ended with %+v, %v", result.end, result.err)
	}
	page.mu.Lock()
	defer page.mu.Unlock()
	if string(page.text) != "hi" || len(page.notices) != 1 || page.notices[0] != notice || len(page.withdrawn) != 1 {
		t.Fatalf("page saw %q, %+v, %q", page.text, page.notices, page.withdrawn)
	}
	if len(page.keyboard) != 2 || page.keyboard[0] != termstream.KeyboardKeys || page.keyboard[1] != termstream.KeyboardHidden {
		t.Fatalf("page keyboard requests %v, want keys then hidden", page.keyboard)
	}
	if page.runOn != termstream.RunOnDevice {
		t.Fatalf("page moves the shell to %q", page.runOn)
	}
	if !reflect.DeepEqual(page.touch, touch) {
		t.Fatalf("page learned %+v about touch, want %+v", page.touch, touch)
	}
	if len(page.picks) != 1 || page.picks[0] != (termstream.Cell{X: 40, Y: 51}) {
		t.Fatalf("page file requests %v, want one at 40,51", page.picks)
	}

	// The kept seed connects again without pairing.
	again := New(Config{Seed: page.seed, CoreFingerprint: coreIdentity.Public().Fingerprint(), Size: size}, newPageLog())
	browser, coreSide = memPair()
	ends = startCore(t, ctx, coreSide, coreIdentity, host)
	done = startSession(ctx, again, browser)
	shell = wait(t, ends, "shell stream after pairing")
	_ = shell.w.Write(termstream.KindClose, termstream.EncodeClose(termstream.Close{Reason: termstream.CloseReplaced}))
	if result := wait(t, done, "second session end"); result.err != nil || result.end.Reason != termstream.CloseReplaced {
		t.Fatalf("second session: %+v, %v", result.end, result.err)
	}
}

// connectedSession runs a session that is already paired and returns the
// shell's end of it.
func connectedSession(t *testing.T, ctx context.Context) (*Session, shellEnd, <-chan runResult) {
	t.Helper()
	coreIdentity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	device, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host := &coreHost{devices: map[string]string{device.Public().Fingerprint(): "phone"}}
	s := New(Config{Seed: device.Seed(), CoreFingerprint: coreIdentity.Public().Fingerprint(), Size: termstream.Size{Cols: 80, Rows: 24}}, newPageLog())
	browser, coreSide := memPair()
	ends := startCore(t, ctx, coreSide, coreIdentity, host)
	done := startSession(ctx, s, browser)
	return s, wait(t, ends, "shell stream"), done
}

// Closing the page's session ends it while the shell is quiet; a link read
// alone would wait for the shell forever.
func TestSessionCloseEndsQuietStream(t *testing.T) {
	ctx := t.Context()
	s, shell, done := connectedSession(t, ctx)
	s.Close()
	result := wait(t, done, "end after close")
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("closed session ended with %v", result.err)
	}
	if _, err := shell.r.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("shell read after the page closed: %v", err)
	}
	// A closed session does not start again.
	if _, err := s.Run(ctx, &memCarrier{done: make(chan struct{})}); !errors.Is(err, context.Canceled) {
		t.Fatalf("run after close: %v", err)
	}
}

func TestSessionInputBacklog(t *testing.T) {
	s := New(Config{}, newPageLog())
	size := termstream.Size{Rows: 10, Cols: 20}
	key := []byte{'a'}
	for range termstream.MaxPayload + 1 {
		s.Input(key)
	}
	key[0] = 'b'
	s.Resize(size)
	s.Input(key)
	if len(s.queue) != 4 {
		t.Errorf("%d frames retained for %d bytes; want two input frames, resize and final key", len(s.queue), s.queued)
	} else if !bytes.Equal(s.queue[0].payload, bytes.Repeat([]byte{'a'}, termstream.MaxPayload)) ||
		string(s.queue[1].payload) != "a" || s.queue[2].kind != termstream.KindResize || string(s.queue[3].payload) != "b" {
		t.Error("queued input lost its bytes or crossed the resize")
	}
	s.Close()
	s.Input(key)
	if s.queue != nil || s.queued != 0 {
		t.Errorf("closed session retained %d queued bytes", s.queued)
	}
}

func TestBlockedInputStaysChargedUntilWritten(t *testing.T) {
	s := New(Config{}, newPageLog())
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.cancel = cancel
	s.Input(bytes.Repeat([]byte("x"), maxQueuedInput))
	done := make(chan error, 1)
	go func() { done <- s.pump(ctx, termstream.NewWriter(w)) }()
	// Consume just the frame kind. Even the first payload is still pending.
	first := make([]byte, 1)
	if _, err := io.ReadFull(r, first); err != nil || first[0] != byte(termstream.KindInput) {
		t.Fatalf("input frame did not start: %v", err)
	}
	s.Input([]byte("y"))
	if ctx.Err() == nil {
		t.Error("a blocked batch freed credit for another paste")
	}
	s.Close()
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done, "input writer shutdown"); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("blocked write ended with %v", err)
	}
	if s.queued != 0 || s.queue != nil {
		t.Fatal("the closed writer retained queued input")
	}
}

// A shell that takes no input ends the session once the queue is full,
// instead of letting the page grow without limit.
func TestSessionInputOverflowEndsSession(t *testing.T) {
	ctx := t.Context()
	s, _, done := connectedSession(t, ctx)
	chunk := make([]byte, 1<<20)
	for range 64 {
		s.Input(chunk)
	}
	result := wait(t, done, "end after overflow")
	if result.err == nil || result.err.Error() != "the shell is not taking input" {
		t.Fatalf("overflow ended with %v", result.err)
	}
}

func TestSessionEndsWithoutCloseFrame(t *testing.T) {
	ctx := t.Context()
	_, shell, done := connectedSession(t, ctx)
	_ = shell.link.Close()
	if result := wait(t, done, "end after link close"); !errors.Is(result.err, io.ErrUnexpectedEOF) {
		t.Fatalf("shell left without Close: %v", result.err)
	}

	_, shell, done = connectedSession(t, ctx)
	_ = shell.w.Write(termstream.KindHello, nil)
	if result := wait(t, done, "end after bad frame"); !errors.Is(result.err, termstream.ErrFrame) {
		t.Fatalf("unexpected frame: %v", result.err)
	}

	_, shell, done = connectedSession(t, ctx)
	_ = shell.w.Write(termstream.KindNotify, []byte{9})
	if result := wait(t, done, "end after bad notification"); !errors.Is(result.err, termstream.ErrFrame) {
		t.Fatalf("bad notification: %v", result.err)
	}
}

func TestSessionRefusesToConnectUnpaired(t *testing.T) {
	carrier := &memCarrier{done: make(chan struct{})}
	s := New(Config{Size: termstream.Size{Cols: 1, Rows: 1}}, newPageLog())
	if _, err := s.Run(context.Background(), carrier); err == nil {
		t.Fatal("an unpaired browser connected without pairing")
	}
	select {
	case <-carrier.done:
	default:
		t.Fatal("carrier left open")
	}
}

func TestPairingMismatchIsRefused(t *testing.T) {
	ctx := t.Context()
	coreIdentity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host := &coreHost{devices: map[string]string{}, asked: make(chan remotelink.PairRequest, 1)}
	page := newPageLog()
	s := New(Config{Pair: true, DeviceName: "Phone", CoreFingerprint: coreIdentity.Public().Fingerprint(), Size: termstream.Size{Cols: 1, Rows: 1}}, page)
	browser, coreSide := memPair()
	startCore(t, ctx, coreSide, coreIdentity, host)
	done := startSession(ctx, s, browser)
	wait(t, page.sas, "emoji")
	s.Answer(false)
	if result := wait(t, done, "end after mismatch"); !errors.Is(result.err, remotelink.ErrPairingMismatch) {
		t.Fatalf("mismatch ended with %v", result.err)
	}
	if len(host.devices) != 0 {
		t.Fatal("core registered a device the person refused")
	}
}
