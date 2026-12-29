package app

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"crude/app/webshell"
	"crude/core/remotelink"
	"crude/internal/termstream"
)

// fakeShell stands in for the web shell child process. The test reads what
// the core sends into it and writes what the shell would print.
type fakeShell struct {
	device         string
	stdinR         *io.PipeReader
	stdinW         *io.PipeWriter
	stdoutR        *io.PipeReader
	stdoutW        *io.PipeWriter
	in             *termstream.Reader
	out            *termstream.Writer
	exited, killed chan struct{}
	exitOnce       sync.Once
}

func newFakeShell(device string) *fakeShell {
	s := &fakeShell{device: device, exited: make(chan struct{}), killed: make(chan struct{}, 1)}
	s.stdinR, s.stdinW = io.Pipe()
	s.stdoutR, s.stdoutW = io.Pipe()
	s.in, s.out = termstream.NewReader(s.stdinR), termstream.NewWriter(s.stdoutW)
	return s
}

func (s *fakeShell) Stdin() io.WriteCloser { return s.stdinW }
func (s *fakeShell) Stdout() io.Reader     { return s.stdoutR }
func (s *fakeShell) Wait() error           { <-s.exited; return nil }
func (s *fakeShell) Kill() {
	select {
	case s.killed <- struct{}{}:
	default:
	}
	s.exit()
}

// exit ends the process: its output closes and Wait returns.
func (s *fakeShell) exit() {
	s.exitOnce.Do(func() {
		_ = s.stdoutW.Close()
		_ = s.stdinR.Close()
		close(s.exited)
	})
}

// expect reads the next frame that the core sent into the shell. The round
// trips that the core measures come at any time and are not that frame
// (roundTrip reads them).
func (s *fakeShell) expect(t *testing.T, kind termstream.Kind) []byte {
	t.Helper()
	frame, err := s.in.Read()
	for err == nil && isRoundTrip(frame) {
		frame, err = s.in.Read()
	}
	if err != nil || frame.Kind != kind {
		t.Fatalf("shell got %v %q (%v), want %v", frame.Kind, frame.Data, err, kind)
	}
	return frame.Data
}

func isRoundTrip(frame termstream.Frame) bool {
	if frame.Kind != termstream.KindEvent {
		return false
	}
	event, err := termstream.DecodeEvent(frame.Data)
	return err == nil && event.Kind == termstream.EventLink
}

// quitOnStop exits the fake shell when the core closes its input, as the
// real shell saves its drafts and quits.
func (s *fakeShell) quitOnStop() {
	go func() {
		for {
			if _, err := s.in.Read(); err != nil {
				s.exit()
				return
			}
		}
	}()
}

type shellStarts struct {
	mu     sync.Mutex
	shells chan *fakeShell
	count  int
}

func installFakeShells(h *coreRemote) *shellStarts {
	starts := &shellStarts{shells: make(chan *fakeShell, 8)}
	h.terminals.mu.Lock()
	h.terminals.start = func(device string, _ bool) (shellProcess, error) {
		starts.mu.Lock()
		starts.count++
		starts.mu.Unlock()
		shell := newFakeShell(device)
		starts.shells <- shell
		return shell, nil
	}
	h.terminals.mu.Unlock()
	return starts
}

// browser is one browser tab's terminal connection.
type browser struct {
	link *remotelink.Link
	in   *termstream.Reader
	out  *termstream.Writer
}

func openBrowser(t *testing.T, h *coreRemote, address string, identity *remotelink.Identity, hello termstream.Hello) *browser {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(address, "http") + "terminal"
	socket, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	link, _, err := remotelink.Connect(ctx, remotelink.WebSocket(socket), remotelink.ClientConfig{Identity: identity, CoreFingerprint: h.access.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = link.Close() })
	b := &browser{link: link, in: termstream.NewReader(link), out: termstream.NewWriter(link)}
	if err := b.out.Write(termstream.KindHello, termstream.EncodeHello(hello)); err != nil {
		t.Fatal(err)
	}
	return b
}

// expect reads frames until one of kind arrives and returns it.
// expect reads the browser's next frame, which must be kind. A frame the
// core drops fails the test instead of blocking it.
func (b *browser) expect(t *testing.T, kind termstream.Kind) []byte {
	t.Helper()
	type read struct {
		frame termstream.Frame
		err   error
	}
	next := make(chan read, 1)
	go func() {
		frame, err := b.in.Read()
		next <- read{frame, err}
	}()
	select {
	case r := <-next:
		if r.err != nil || r.frame.Kind != kind {
			t.Fatalf("browser got %v %q (%v), want %v", r.frame.Kind, r.frame.Data, r.err, kind)
		}
		return r.frame.Data
	case <-time.After(10 * time.Second):
		t.Fatalf("browser got no %v frame", kind)
		return nil
	}
}

func (b *browser) expectClose(t *testing.T, reason string) termstream.Close {
	t.Helper()
	c, err := termstream.DecodeClose(b.expect(t, termstream.KindClose))
	if err != nil || c.Reason != reason {
		t.Fatalf("close %+v (%v), want %s", c, err, reason)
	}
	if _, err := b.in.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("link after close: %v", err)
	}
	return c
}

func nextShell(t *testing.T, starts *shellStarts) *fakeShell {
	t.Helper()
	select {
	case s := <-starts.shells:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("no shell started")
		return nil
	}
}

var phoneSize = termstream.Size{Cols: 48, Rows: 30, Width: 480, Height: 600}

func TestWebTerminalRelaysOneShellPerDevice(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")

	first := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell := nextShell(t, starts)
	if size, err := termstream.DecodeSize(shell.expect(t, termstream.KindAttach)); err != nil || size != phoneSize {
		t.Fatalf("attach size %+v: %v", size, err)
	}
	if shell.device != identity.Public().DeviceID() {
		t.Fatalf("shell runs for %q, want the paired device", shell.device)
	}

	// Both directions, every frame kind the stream allows.
	_ = shell.out.Output([]byte("\x1b[32mready\x1b[0m"))
	if got := first.expect(t, termstream.KindOutput); string(got) != "\x1b[32mready\x1b[0m" {
		t.Fatalf("output %q", got)
	}
	notice := termstream.EncodeNotification(termstream.Notification{Key: "k", Title: "Tests", Body: "passed"})
	_ = shell.out.Write(termstream.KindNotify, notice)
	_ = shell.out.Write(termstream.KindWithdraw, []byte("k"))
	_ = shell.out.Write(termstream.KindKeyboard, []byte{termstream.KeyboardText})
	_ = shell.out.Write(termstream.KindPickFiles, termstream.EncodeCell(termstream.Cell{X: 4, Y: 41}))
	first.expect(t, termstream.KindNotify)
	first.expect(t, termstream.KindWithdraw)
	if got := first.expect(t, termstream.KindKeyboard); len(got) != 1 || got[0] != termstream.KeyboardText {
		t.Fatalf("keyboard %v", got)
	}
	if cell, err := termstream.DecodeCell(first.expect(t, termstream.KindPickFiles)); err != nil || cell != (termstream.Cell{X: 4, Y: 41}) {
		t.Fatalf("file chooser at %+v: %v", cell, err)
	}
	_ = first.out.Write(termstream.KindInput, []byte("echo hi\r"))
	_ = first.out.Write(termstream.KindResize, termstream.EncodeSize(termstream.Size{Cols: 90, Rows: 40}, nil))
	_ = first.out.Write(termstream.KindEvent, termstream.EncodeEvent(termstream.Event{Kind: termstream.EventActivated, Key: "k"}))
	if got := shell.expect(t, termstream.KindInput); string(got) != "echo hi\r" {
		t.Fatalf("input %q", got)
	}
	shell.expect(t, termstream.KindResize)
	shell.expect(t, termstream.KindEvent)

	// A second tab on the same device takes the same shell, redrawn for its
	// size; the first tab hears why it closed.
	tabletSize := termstream.Size{Cols: 120, Rows: 50}
	second := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: tabletSize})
	if size, _ := termstream.DecodeSize(shell.expect(t, termstream.KindAttach)); size != tabletSize {
		t.Fatalf("second attach %+v", size)
	}
	first.expectClose(t, termstream.CloseReplaced)
	_ = shell.out.Output([]byte("redrawn"))
	if got := second.expect(t, termstream.KindOutput); string(got) != "redrawn" {
		t.Fatalf("second output %q", got)
	}
	starts.mu.Lock()
	count := starts.count
	starts.mu.Unlock()
	if count != 1 {
		t.Fatalf("%d shells started for one device", count)
	}

	// The shell quits on its own with a reason: the viewer sees that reason.
	_ = shell.out.Write(termstream.KindClose, termstream.EncodeClose(termstream.Close{Reason: termstream.CloseExited, Message: "You closed Crude."}))
	shell.exit()
	if c := second.expectClose(t, termstream.CloseExited); c.Message != "You closed Crude." {
		t.Fatalf("close message %q", c.Message)
	}

	// The next tab starts a new shell.
	openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	again := nextShell(t, starts)
	again.expect(t, termstream.KindAttach)
	again.quitOnStop()
}

func TestWebTerminalRevokeStopsShell(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")

	tab := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell := nextShell(t, starts)
	shell.expect(t, termstream.KindAttach)
	shell.quitOnStop()
	if err := h.access.Revoke(t.Context(), identity.Public().DeviceID()); err != nil {
		t.Fatal(err)
	}
	tab.expectClose(t, termstream.CloseRevoked)
	select {
	case <-shell.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("revoked device's shell kept running")
	}
	select {
	case <-shell.killed:
		t.Fatal("a shell that quit on its input was killed")
	default:
	}
}

func TestWebTerminalRejoinPreservesCallLabel(t *testing.T) {
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")
	hello := termstream.Hello{Version: termstream.Version, Size: phoneSize}
	tab := openBrowser(t, h, address, identity, hello)
	shell := nextShell(t, starts)
	shell.expect(t, termstream.KindAttach)
	defer shell.quitOnStop() // the frame assertions own the reader until then
	_ = tab.link.Close()
	hello.Call = strings.Repeat("q", termstream.CallTagSize)
	back := openBrowser(t, h, address, identity, hello)
	message, err := termstream.DecodeHello(shell.expect(t, termstream.KindRejoin))
	if err != nil || message != hello {
		t.Fatalf("call changed: %+v %v", message, err)
	}
	_ = shell.out.Write(termstream.KindSound, termstream.SoundReceipt(hello.Call, 31))
	if got := back.expect(t, termstream.KindSound); string(got) != string(termstream.SoundReceipt(hello.Call, 31)) {
		t.Fatal("wrong conversation")
	}
	_ = back.link.Close()
}

func TestWebTerminalGracePeriodKeepsShell(t *testing.T) {
	s := remoteHostSettings(t, true)
	s.SessionGraceSeconds = 1
	h, _ := remoteHostFixture(t, s)
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")

	tab := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell := nextShell(t, starts)
	shell.expect(t, termstream.KindAttach)
	// The phone drops off the network and comes back within the grace period.
	_ = tab.link.Close()
	back := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell.expect(t, termstream.KindAttach)
	_ = shell.out.Output([]byte("still here"))
	if got := back.expect(t, termstream.KindOutput); string(got) != "still here" {
		t.Fatalf("output after reconnect %q", got)
	}
	// Gone for longer than the grace period: the shell's input closes.
	_ = back.link.Close()
	shell.quitOnStop()
	select {
	case <-shell.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("shell outlived its grace period")
	}
}

func TestWebTerminalRefusesBadViewers(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")

	h.terminals.mu.Lock()
	h.terminals.start = func(string, bool) (shellProcess, error) { return nil, errors.New("no shell here") }
	h.terminals.mu.Unlock()
	failed := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	if c := failed.expectClose(t, termstream.CloseFailed); !strings.Contains(c.Message, "no shell here") {
		t.Fatalf("failure message %q", c.Message)
	}

	starts := installFakeShells(h)
	old := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version + 1, Size: phoneSize})
	old.expectClose(t, termstream.CloseVersion)

	tiny := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: termstream.Size{}})
	if _, err := tiny.in.Read(); err == nil {
		t.Fatal("a viewer with no size got a shell")
	}

	tab := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell := nextShell(t, starts)
	shell.expect(t, termstream.KindAttach)
	shell.quitOnStop()
	// Output is the shell's to send, never the viewer's.
	_ = tab.out.Write(termstream.KindOutput, []byte("forged"))
	if _, err := tab.in.Read(); err == nil {
		t.Fatal("a viewer that sent output kept its stream")
	}
	starts.mu.Lock()
	defer starts.mu.Unlock()
	if starts.count != 1 {
		t.Fatalf("%d shells started; refused viewers must start none", starts.count)
	}
}

func TestWebShellEnvironment(t *testing.T) {
	env := webShellEnv("/home/crude", []string{
		"PATH=/bin", "TERM=xterm-kitty", "term_program=iTerm.app", "TMUX=/tmp/t", "LANG=en_US.UTF-8", "KITTY_WINDOW_ID=3",
	})
	got := strings.Join(env, "\n")
	for _, want := range []string{"PATH=/bin", "LANG=en_US.UTF-8", "TERM=xterm-ghostty", "TERM_PROGRAM=ghostty", "COLORTERM=truecolor"} {
		if !strings.Contains(got, want) {
			t.Errorf("environment lacks %s:\n%s", want, got)
		}
	}
	for _, gone := range []string{"xterm-kitty", "iTerm", "TMUX", "KITTY_WINDOW_ID"} {
		if strings.Contains(got, gone) {
			t.Errorf("environment keeps %s:\n%s", gone, got)
		}
	}
}

func TestWebShellDrainsOversizedErrors(t *testing.T) {
	for _, prefix := range []string{"", "opening the shell failed\n"} {
		var tail lastLines
		input := strings.NewReader(prefix + strings.Repeat("x", 128<<10) + "\n")
		tail.read(input)
		want := strings.TrimSpace(prefix)
		if want == "" {
			want = "Crude could not read the shell error."
		}
		if input.Len() != 0 || tail.last() != want {
			t.Fatalf("unread bytes = %d, last line = %q", input.Len(), tail.last())
		}
	}
}

func TestShellFailureMessageIsOneShortLine(t *testing.T) {
	long := strings.Repeat("é", 400)
	msg := webshell.FailureMessage(errors.New(long + "\nsecond line"))
	if strings.Contains(msg, "second") || len(msg) > len("Crude stopped: ")+300 || !strings.HasPrefix(msg, "Crude stopped: é") {
		t.Fatalf("message %q", msg)
	}
	if !validWebShellDevice("LQe-s9mEdUi_1eLxPmFOmx90") || validWebShellDevice("../etc") || validWebShellDevice("") ||
		validWebShellDevice(strings.Repeat("a", 65)) {
		t.Fatal("device ID check")
	}
}

// The core measures the round trip to the browser with its keep-alive and
// tells the shell, which shows it as the connection signal.
func TestWebTerminalTellsTheShellItsRoundTrip(t *testing.T) {
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	starts := installFakeShells(h)
	address := remoteHostAddress(h)
	identity := remotePairDevice(t, h, address, "Phone")
	first := openBrowser(t, h, address, identity, termstream.Hello{Version: termstream.Version, Size: phoneSize})
	shell := nextShell(t, starts)
	shell.expect(t, termstream.KindAttach)
	go func() { _, _ = first.in.Read() }() // a browser answers pings while it reads
	sample := make(chan string, 1)
	go func() {
		for {
			frame, err := shell.in.Read()
			if err != nil {
				return
			}
			if isRoundTrip(frame) {
				event, _ := termstream.DecodeEvent(frame.Data)
				sample <- event.Key
				return
			}
		}
	}()
	select {
	case key := <-sample:
		if micros, err := strconv.ParseInt(key, 10, 64); err != nil || micros <= 0 {
			t.Fatalf("round trip %q", key)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the shell never heard the round trip")
	}
}
