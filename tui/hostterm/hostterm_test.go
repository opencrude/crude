package hostterm

import (
	"bytes"
	"crude/internal/termstream"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/internal/terminalvt"

	tea "charm.land/bubbletea/v2"
	"github.com/muesli/cancelreader"
)

func TestInputGoesToTheNewestView(t *testing.T) {
	in := NewInput()
	first, _ := in.CancelReader()
	_, _ = in.Write([]byte("ab"))
	buf := make([]byte, 8)
	if n, err := first.Read(buf); err != nil || string(buf[:n]) != "ab" {
		t.Fatalf("first view read %q, %v", buf[:n], err)
	}
	// A new program takes over: the old view takes nothing more, and bytes
	// typed in between wait for the new one.
	_, _ = in.Write([]byte("cd"))
	second, _ := in.CancelReader()
	if _, err := first.Read(buf); !errors.Is(err, cancelreader.ErrCanceled) {
		t.Fatalf("replaced view: %v", err)
	}
	if n, err := second.Read(buf); err != nil || string(buf[:n]) != "cd" {
		t.Fatalf("second view read %q, %v", buf[:n], err)
	}
}

func TestInputCancelWakesBlockedRead(t *testing.T) {
	in := NewInput()
	r, _ := in.CancelReader()
	done := make(chan error, 1)
	go func() {
		_, err := r.Read(make([]byte, 1))
		done <- err
	}()
	r.Cancel()
	if err := <-done; !errors.Is(err, cancelreader.ErrCanceled) {
		t.Fatalf("canceled read: %v", err)
	}
	// Canceling took no byte.
	_, _ = in.Write([]byte("x"))
	next, _ := in.CancelReader()
	buf := make([]byte, 1)
	if n, err := next.Read(buf); err != nil || n != 1 || buf[0] != 'x' {
		t.Fatalf("after cancel: %q, %v", buf[:n], err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInputCloseAfterBufferedBytes(t *testing.T) {
	in := NewInput()
	_, _ = in.Write([]byte("last"))
	in.CloseWithError(nil)
	in.CloseWithError(errors.New("a later error does not replace the first"))
	got, err := io.ReadAll(readerOf(in))
	if err != nil || string(got) != "last" {
		t.Fatalf("read %q, %v", got, err)
	}
	if _, err := in.Write([]byte("more")); !errors.Is(err, io.EOF) {
		t.Fatalf("write after close: %v", err)
	}

	failed := NewInput()
	cause := errors.New("viewer gone")
	failed.CloseWithError(cause)
	if _, err := failed.Read(make([]byte, 1)); !errors.Is(err, cause) {
		t.Fatalf("closed with error: %v", err)
	}
}

func readerOf(in *Input) io.Reader { r, _ := in.CancelReader(); return r }

func TestInputBoundsPendingBytes(t *testing.T) {
	in := NewInput()
	n, err := in.Write(make([]byte, maxPending+100))
	if err != nil || n != maxPending+100 {
		t.Fatalf("write = %d, %v: a writer is never refused", n, err)
	}
	_, _ = in.Write([]byte("dropped"))
	in.CloseWithError(nil)
	got, _ := io.ReadAll(readerOf(in))
	if len(got) != maxPending {
		t.Fatalf("kept %d bytes, want the bound %d", len(got), maxPending)
	}
}

func TestResizeReport(t *testing.T) {
	if got := string(ResizeReport(80, 24, 640, 480)); got != "\x1b[48;24;80;480;640t" {
		t.Fatalf("report %q", got)
	}
}

type lockedBuffer struct {
	mu    sync.Mutex
	b     bytes.Buffer
	wrote chan struct{}
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case l.wrote <- struct{}{}:
	default:
	}
	return l.b.Write(p)
}

// waitFor returns once the output after offset satisfies ok.
func (l *lockedBuffer) waitFor(t *testing.T, offset int, what string, ok func(string) bool) {
	t.Helper()
	for !ok(l.String()[offset:]) {
		select {
		case <-l.wrote:
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s in %q", what, l.String()[offset:])
		}
	}
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// probe records what a program on the hosted terminal receives.
type probe struct {
	sizes  chan tea.WindowSizeMsg
	keys   chan string
	viewer chan tea.Msg
}

func (p probe) Init() tea.Cmd { return nil }
func (p probe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.sizes <- msg
	case ViewerMsg, GestureMsg:
		p.viewer <- msg
	case tea.KeyPressMsg:
		p.keys <- msg.String()
		if msg.String() == "q" {
			return p, tea.Quit
		}
	}
	return p, nil
}
func (p probe) View() tea.View {
	v := tea.NewView("hosted\nsecond\nthird")
	v.AltScreen = true
	return v
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

// A program on the hosted terminal draws to the stream, gets keys and
// in-band resizes from it, and draws again for a new viewer.
func TestProgramOnHostedTerminal(t *testing.T) {
	out := &lockedBuffer{wrote: make(chan struct{}, 1)}
	ctx := t.Context()
	terminal := &Terminal{Input: NewInput(), Output: out, Env: []string{"TERM=xterm-ghostty"}, Cols: 40, Rows: 10, Context: ctx}
	terminal.Redraw() // no program yet: nothing to do
	p := probe{sizes: make(chan tea.WindowSizeMsg, 8), keys: make(chan string, 8), viewer: make(chan tea.Msg, 8)}
	program := tea.NewProgram(p, terminal.ProgramOptions()...)
	done := make(chan error, 1)
	go func() { _, err := program.Run(); done <- err }()

	if size := receive(t, p.sizes, "first size"); size.Width != 40 || size.Height != 10 {
		t.Fatalf("first size %+v", size)
	}
	// The browser receives a raw stream, not a PTY that maps LF to CRLF.
	out.waitFor(t, 0, "first frame", func(s string) bool { return strings.Contains(s, "third") })
	engine, err := terminalvt.New(terminalvt.Options{Cols: 40, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	engine.Feed([]byte(out.String()))
	grid, err := engine.Rows(terminalvt.RowRequest{Start: -1, Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	for y, want := range []string{"hosted", "second", "third"} {
		for x, ch := range want {
			if got := grid.Cells[y][x].Text; got != string(ch) {
				t.Errorf("row %d col %d = %q; want %q at the start of the row", y, x, got, want)
				break
			}
		}
	}
	terminal.Resize(60, 20, 600, 400)
	for {
		size := receive(t, p.sizes, "resize")
		if size.Width == 60 && size.Height == 20 {
			break
		}
	}
	// The viewer's device and swipes reach the program in order; an
	// unchanged device is not reported again.
	terminal.SetTouch(true)
	terminal.SetTouch(true)
	terminal.Gesture(`{"name":"swipe-right","columns":9}`)
	if got := receive(t, p.viewer, "touch report"); got != (ViewerMsg{Touch: true}) {
		t.Fatalf("first viewer report %#v", got)
	}
	if got := receive(t, p.viewer, "swipe"); !reflect.DeepEqual(got, GestureMsg{Name: "swipe-right", Columns: 9}) {
		t.Fatalf("second viewer report %#v; want the swipe, not a repeated touch report", got)
	}
	// A drag comes with its distance. A program that is behind gets the
	// newest position, and the end of the drag after it.
	for columns := range 100 {
		terminal.Gesture(termstream.Gesture{Name: termstream.GestureDrag, Columns: float64(columns - 50), X: 12, Y: 4}.Key())
	}
	terminal.Gesture(termstream.Gesture{Name: termstream.GestureDragEnd}.Key())
	newest := -51.0
	for {
		got := receive(t, p.viewer, "drag")
		if reflect.DeepEqual(got, GestureMsg{Name: termstream.GestureDragEnd}) {
			break
		}
		drag, ok := got.(GestureMsg)
		if !ok || drag.Name != termstream.GestureDrag || drag.X != 12 || drag.Y != 4 || drag.Columns <= newest {
			t.Fatalf("drag report %#v after column %v", got, newest)
		}
		newest = drag.Columns
	}
	if newest != 49 {
		t.Fatalf("the last drag position was %v, want 49", newest)
	}
	// The new viewer gets every terminal mode set again (bracketed paste off
	// at the release, on at the restore) and the screen drawn again.
	before := len(out.String())
	terminal.Redraw()
	out.waitFor(t, before, "redraw", func(s string) bool {
		release := strings.Index(s, "\x1b[?2004l")
		if release < 0 {
			return false
		}
		restore := strings.Index(s[release:], "\x1b[?2004h")
		return restore >= 0 && strings.Contains(s[release+restore:], "hosted")
	})
	_, _ = terminal.Input.Write([]byte("x"))
	if key := receive(t, p.keys, "key"); key != "x" {
		t.Fatalf("key %q", key)
	}
	_, _ = terminal.Input.Write([]byte("q"))
	receive(t, p.keys, "quit key")
	if err := receive(t, done, "program end"); err != nil {
		t.Fatal(err)
	}
	next := tea.NewProgram(p, terminal.ProgramOptions()...)
	go func() { _, err := next.Run(); done <- err }()
	if size := receive(t, p.sizes, "workspace size"); size.Width != 60 || size.Height != 20 {
		t.Errorf("workspace reverted to the original size: %+v", size)
	}
	if !terminal.Touch() {
		t.Error("the next program cannot learn that the viewer uses touch")
	}
	next.Quit()
	if err := receive(t, done, "workspace end"); err != nil {
		t.Fatal(err)
	}
}

// TestShowKeyboardSendsNewestRequest checks that keyboard requests never
// block the program and that a slow viewer gets the newest one, not a
// backlog of old ones.
func TestShowKeyboardSendsNewestRequest(t *testing.T) {
	sent := make(chan byte, 8)
	picked := make(chan struct{}, 1)
	release := make(chan struct{})
	terminal := &Terminal{Context: t.Context(), Keyboard: func(mode byte) {
		select {
		case picked <- struct{}{}:
		default:
		}
		<-release // a slow stream
		sent <- mode
	}}
	terminal.ShowKeyboard(termstream.KeyboardText)
	// Wait until the first request is on its way. Otherwise the sender can
	// take any request of the burst, and the test cannot know which.
	receive(t, picked, "first keyboard request on its way")
	for range 50 {
		terminal.ShowKeyboard(termstream.KeyboardHidden)
		terminal.ShowKeyboard(termstream.KeyboardText)
	}
	terminal.ShowKeyboard(termstream.KeyboardHidden)
	close(release)
	if receive(t, sent, "keyboard request") != termstream.KeyboardText {
		t.Fatal("the request on its way changed")
	}
	if receive(t, sent, "newest keyboard request") != termstream.KeyboardHidden {
		t.Fatal("the viewer got an old request: want the keyboard hidden")
	}
	terminal.ShowKeyboard(termstream.KeyboardText)
	if receive(t, sent, "next keyboard request") != termstream.KeyboardText {
		t.Fatal("a backlog of old requests reached the viewer")
	}
	(&Terminal{}).ShowKeyboard(termstream.KeyboardText) // a console has no viewer keyboard
}
