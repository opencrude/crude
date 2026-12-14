// Package hostterm runs the shell's Bubble Tea programs on a terminal that is
// not this process's console: the browser terminal of a shell that the core
// hosts for a paired device. Its bytes arrive and leave through a stream, so
// the programs get an explicit input, output, size and color profile, and
// never open the controlling terminal of the process that started them.
package hostterm

import (
	"context"
	"io"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/cancelreader"
)

// Terminal is one hosted terminal. Programs run on it one after another (the
// startup chooser, then the workspace shell); each gets its own view of the
// shared input, so no byte typed between two programs is lost.
type Terminal struct {
	Input  *Input
	Output io.Writer
	// Env is the terminal's environment: TERM and COLORTERM of the viewer.
	Env []string
	// Cols and Rows are the viewer's size. After startup, use Resize.
	Cols, Rows int
	// Context ends when the viewer is gone for good. Programs stop with it.
	Context context.Context
	// NerdFont reports that the viewer draws Nerd Font icons.
	NerdFont bool
	// Keyboard, when set, asks the viewer to show or hide its on-screen
	// keyboard. ShowKeyboard calls it off the program's goroutine.
	Keyboard func(show bool)

	mu      sync.Mutex
	program *tea.Program // the newest program on this terminal
	touch   bool
	viewer  chan tea.Msg // viewer reports, delivered in order
	// keyboard holds the newest keyboard request not yet sent.
	keyboard chan bool
}

// ShowKeyboard asks the viewer to show or hide its on-screen keyboard. It
// never blocks the caller: only the newest request is sent.
func (t *Terminal) ShowKeyboard(show bool) {
	if t.Keyboard == nil {
		return
	}
	t.mu.Lock()
	if t.keyboard == nil {
		t.keyboard = make(chan bool, 1)
		go t.sendKeyboard(t.keyboard)
	}
	requests := t.keyboard
	t.mu.Unlock()
	for {
		select {
		case requests <- show:
			return
		default:
		}
		select {
		case <-requests: // replace the older request
		default:
		}
	}
}

func (t *Terminal) sendKeyboard(requests <-chan bool) {
	var gone <-chan struct{}
	if t.Context != nil {
		gone = t.Context.Done()
	}
	for {
		select {
		case <-gone:
			return
		case show := <-requests:
			t.Keyboard(show)
		}
	}
}

// ViewerMsg reports how the person views the terminal. The running program
// receives it when the viewer changes; a new program asks Touch.
type ViewerMsg struct {
	// Touch is true while the person uses a touch screen.
	Touch bool
}

// GestureMsg is a swipe that the viewer recognized, for example
// "swipe-right". The program decides what the swipe does.
type GestureMsg struct{ Name string }

// Touch reports whether the person uses a touch screen now.
func (t *Terminal) Touch() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.touch
}

// SetTouch records the viewer's pointing device and tells the running program.
func (t *Terminal) SetTouch(touch bool) {
	t.mu.Lock()
	changed := t.touch != touch
	t.touch = touch
	t.mu.Unlock()
	if changed {
		t.post(ViewerMsg{Touch: touch})
	}
}

// Gesture passes a swipe to the running program.
func (t *Terminal) Gesture(name string) { t.post(GestureMsg{Name: name}) }

// post hands a viewer report to the newest program, in order, without
// blocking the stream. A flood of reports drops the newest.
func (t *Terminal) post(msg tea.Msg) {
	t.mu.Lock()
	if t.viewer == nil {
		t.viewer = make(chan tea.Msg, 16)
		go t.deliver(t.viewer)
	}
	reports := t.viewer
	t.mu.Unlock()
	select {
	case reports <- msg:
	default:
	}
}

// deliver runs until the viewer is gone. A program that already stopped
// returns from Send at once.
func (t *Terminal) deliver(reports <-chan tea.Msg) {
	var gone <-chan struct{}
	if t.Context != nil {
		gone = t.Context.Done()
	}
	for {
		select {
		case <-gone:
			return
		case msg := <-reports:
			t.mu.Lock()
			p := t.program
			t.mu.Unlock()
			if p != nil {
				p.Send(msg)
			}
		}
	}
}

// ProgramOptions runs a Bubble Tea program on the terminal. The viewer is a
// truecolor terminal, so no profile detection runs on a stream.
func (t *Terminal) ProgramOptions() []tea.ProgramOption {
	options := []tea.ProgramOption{
		tea.WithInput(t.Input),
		tea.WithOutput(t.Output),
		tea.WithRawOutput(),
		tea.WithEnvironment(t.Env),
		tea.WithColorProfile(colorprofile.TrueColor),
		func(p *tea.Program) {
			t.mu.Lock()
			tea.WithWindowSize(t.Cols, t.Rows)(p)
			t.program = p
			t.mu.Unlock()
		},
	}
	if t.Context != nil {
		options = append(options, tea.WithContext(t.Context))
	}
	return options
}

// Resize updates the starting grid for subsequent programs as well as the
// active program. The chooser may already have consumed the in-band report
// when the workspace starts.
func (t *Terminal) Resize(cols, rows, width, height int) {
	t.mu.Lock()
	t.Cols, t.Rows = cols, rows
	t.mu.Unlock()
	_, _ = t.Input.Write(ResizeReport(cols, rows, width, height))
}

// Redraw draws the whole screen again for a new viewer: the newest program
// releases the terminal and restores it, which sets every terminal mode
// again, then clears and repaints the screen and uploads its images again.
// A viewer's size arrives separately, as an in-band resize report.
func (t *Terminal) Redraw() {
	t.mu.Lock()
	p := t.program
	t.mu.Unlock()
	if p == nil {
		return
	}
	// Exec releases and restores the terminal inside the program's own event
	// loop. Send returns at once when the program has finished.
	go func() {
		p.Send(tea.Exec(redrawCommand{}, nil)())
		p.Send(tea.ClearScreen())
	}()
}

// redrawCommand is an Exec command that runs nothing: Exec's release and
// restore of the terminal is the whole point.
type redrawCommand struct{}

func (redrawCommand) Run() error          { return nil }
func (redrawCommand) SetStdin(io.Reader)  {}
func (redrawCommand) SetStdout(io.Writer) {}
func (redrawCommand) SetStderr(io.Writer) {}

// ResizeReport is the in-band resize report a terminal sends when its size
// changes (mode 2048): rows, columns and pixel height and width.
func ResizeReport(cols, rows, width, height int) []byte {
	return []byte(ansi.InBandResize(rows, cols, height, width))
}

// Input is the input stream of a hosted terminal. A writer appends bytes;
// the newest reader takes them. A reader that is canceled or replaced takes
// nothing more, so the bytes stay for the next program.
type Input struct {
	mu      sync.Mutex
	changed *sync.Cond
	buf     []byte
	current *reader
	err     error // set once the stream ends
}

// maxPending bounds input that no program reads yet. A viewer that types
// faster than any program reads loses only the newest bytes past the bound.
const maxPending = 1 << 20

// NewInput returns an empty input stream.
func NewInput() *Input {
	in := &Input{}
	in.changed = sync.NewCond(&in.mu)
	return in
}

// Write appends input bytes. It never blocks on a reader.
func (in *Input) Write(p []byte) (int, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.err != nil {
		return 0, in.err
	}
	room := maxPending - len(in.buf)
	in.buf = append(in.buf, p[:min(len(p), max(room, 0))]...)
	in.changed.Broadcast()
	return len(p), nil
}

// CloseWithError ends the stream. Readers return err after the buffered
// bytes, or io.EOF when err is nil.
func (in *Input) CloseWithError(err error) {
	if err == nil {
		err = io.EOF
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.err == nil {
		in.err = err
	}
	in.changed.Broadcast()
}

// CancelReader returns a new view that takes the input from now on. Any
// earlier view takes nothing more. Bubble Tea asks for one each time it
// starts reading input.
func (in *Input) CancelReader() (cancelreader.CancelReader, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	r := &reader{in: in}
	in.current = r
	in.changed.Broadcast()
	return r, nil
}

// Read reads through a new view. Bubble Tea never calls it: it reads
// through views from CancelReader.
func (in *Input) Read(p []byte) (int, error) {
	r, _ := in.CancelReader()
	return r.Read(p)
}

// reader is one input reader's view of the stream.
type reader struct {
	in       *Input
	canceled bool
}

var (
	_ cancelreader.CancelReader = (*reader)(nil)
	_ uv.CancelReaderSource     = (*Input)(nil)
)

func (r *reader) Read(p []byte) (int, error) {
	in := r.in
	in.mu.Lock()
	defer in.mu.Unlock()
	for !r.canceled && in.current == r && len(in.buf) == 0 && in.err == nil {
		in.changed.Wait()
	}
	if r.canceled || in.current != r {
		return 0, cancelreader.ErrCanceled
	}
	if len(in.buf) == 0 {
		return 0, in.err
	}
	n := copy(p, in.buf)
	in.buf = in.buf[n:]
	if len(in.buf) == 0 {
		in.buf = nil
	}
	return n, nil
}

// Cancel ends this view's reads at once without taking any byte.
func (r *reader) Cancel() bool {
	r.in.mu.Lock()
	defer r.in.mu.Unlock()
	r.canceled = true
	r.in.changed.Broadcast()
	return true
}

func (r *reader) Close() error {
	r.Cancel()
	return nil
}
