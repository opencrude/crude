// Package webshell connects a Crude shell to a page terminal through a
// terminal stream (internal/termstream) instead of a console. The core hosts
// such a shell for a paired browser, and the browser can run one itself.
package webshell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"crude/internal/termstream"
	"crude/tui/desktopnotify"
	"crude/tui/hostterm"
)

// Host is the page terminal and the notifier of one shell.
type Host struct {
	Terminal *hostterm.Terminal
	Notifier *Notifier

	frames *termstream.Reader
	out    *termstream.Writer
	sound  *viewerSound
}

// Open reads the viewer's size from the first frame and prepares its
// terminal. Programs on the terminal stop with ctx. env names the terminal
// type and its colors.
func Open(ctx context.Context, in io.Reader, out io.Writer, env []string) (*Host, error) {
	h := &Host{frames: termstream.NewReader(in), out: termstream.NewWriter(out)}
	first, err := h.frames.Read()
	if err != nil {
		return nil, fmt.Errorf("read the first frame of the web shell: %w", err)
	}
	size, err := firstSize(first)
	if err != nil {
		return nil, err
	}
	// A freshly started shell has no conversation to restore. Reply from
	// the shell, not from under the core's viewer lock.
	if first.Kind == termstream.KindRejoin {
		if err := h.out.Write(termstream.KindSound, []byte{termstream.SoundClose}); err != nil {
			return nil, err
		}
	}
	input := hostterm.NewInput()
	// The page draws with the font it ships, which has the Nerd Font icons.
	h.Terminal = &hostterm.Terminal{Input: input, Output: h.out.OutputWriter(), Env: env, Cols: size.Cols, Rows: size.Rows, Context: ctx, NerdFont: true, ShapeCells: true}
	// The shell asks for the on-screen keyboard when the person taps into
	// text and puts it away when the focus leaves text.
	h.Terminal.Keyboard = func(mode byte) { _ = h.out.Write(termstream.KindKeyboard, []byte{mode}) }
	// The composer's Attach opens the device's own file chooser.
	h.Terminal.PickFiles = func(x, y int) {
		_ = h.out.Write(termstream.KindPickFiles, termstream.EncodeCell(termstream.Cell{X: x, Y: y}))
	}
	// The page follows fingers itself, so it must know what they can move.
	h.Terminal.TouchState = func(state termstream.Touch) { _ = h.out.Write(termstream.KindTouch, termstream.EncodeTouch(state)) }
	// Content around the view lets the page scroll before a frame arrives.
	h.Terminal.Ahead = func(rows termstream.Ahead) {
		for _, part := range termstream.EncodeAhead(rows) {
			_ = h.out.Write(termstream.KindAhead, part)
		}
	}
	// Voice uses the person's own microphone and speakers, on the page.
	h.sound = &viewerSound{out: h.out}
	h.Terminal.Sound = h.sound.open
	// The person can choose where this shell runs. Only the page can move it.
	h.Terminal.RunOn = func(choice string) { _ = h.out.Write(termstream.KindRunOn, []byte(choice)) }
	h.Notifier = newNotifier(h.out)
	// The pixel size reaches the shell as a terminal would report it, so
	// images know the cell size from the first frame.
	_, _ = input.Write(hostterm.ResizeReport(size.Cols, size.Rows, size.Width, size.Height))
	return h, nil
}

// firstSize reads the size from the core's Attach or the page's own Hello.
func firstSize(first termstream.Frame) (termstream.Size, error) {
	var size termstream.Size
	var err error
	switch first.Kind {
	case termstream.KindAttach:
		size, err = termstream.DecodeSize(first.Data)
	case termstream.KindHello, termstream.KindRejoin:
		var hello termstream.Hello
		hello, err = termstream.DecodeHello(first.Data)
		size = hello.Size
	default:
		err = termstream.ErrFrame
	}
	if err != nil || !size.Valid() {
		return termstream.Size{}, errors.New("the web shell must start with a valid size")
	}
	return size, nil
}

// End tells the viewer why the shell ended. err is nil after a normal exit.
func (h *Host) End(err error) error {
	end := termstream.Close{Reason: termstream.CloseExited, Message: "You closed Crude."}
	if err != nil {
		end = termstream.Close{Reason: termstream.CloseFailed, Message: FailureMessage(err)}
	}
	return h.out.Write(termstream.KindClose, termstream.EncodeClose(end))
}

// FailureMessage is one short line for the browser. It never carries
// more than the first line of the error.
func FailureMessage(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	if len(line) > 300 {
		line = line[:300]
		for !utf8.ValidString(line) {
			line = line[:len(line)-1]
		}
	}
	return "Crude stopped: " + line
}

// Pump moves the stream's frames into the hosted terminal until the stream
// ends. It returns the reason the stream ended, and the terminal's input ends
// with it.
func (h *Host) Pump() error {
	err := h.pump()
	h.Terminal.Input.CloseWithError(err)
	return err
}

func (h *Host) pump() error {
	terminal, notifier := h.Terminal, h.Notifier
	for {
		frame, err := h.frames.Read()
		if err != nil {
			return err
		}
		switch frame.Kind {
		case termstream.KindInput:
			_, _ = terminal.Input.Write(frame.Data)
		case termstream.KindRejoin:
			hello, err := termstream.DecodeHello(frame.Data)
			if err != nil || !hello.Size.Valid() || hello.Call == "" {
				return errors.New("web shell: invalid conversation attachment")
			}
			h.sound.rejoin(hello.Call)
			terminal.Redraw()
			terminal.Resize(hello.Size.Cols, hello.Size.Rows, hello.Size.Width, hello.Size.Height)
		case termstream.KindResize, termstream.KindAttach:
			size, err := termstream.DecodeSize(frame.Data)
			if err != nil || !size.Valid() {
				return errors.New("web shell: invalid size")
			}
			if frame.Kind == termstream.KindAttach {
				terminal.Redraw()
				h.sound.rejoin("")
			}
			terminal.Resize(size.Cols, size.Rows, size.Width, size.Height)
		case termstream.KindAudio:
			in, err := termstream.DecodeAudio(frame.Data)
			if err != nil {
				return err
			}
			h.sound.period(in)
		case termstream.KindEvent:
			event, err := termstream.DecodeEvent(frame.Data)
			if err != nil {
				return err
			}
			switch event.Kind {
			case termstream.EventPointer:
				terminal.SetTouch(event.Key == termstream.PointerTouch)
			case termstream.EventGesture:
				terminal.Gesture(event.Key)
			case termstream.EventKeyboard:
				terminal.SetKeyboardShown(event.Key == termstream.KeyboardShown)
			case termstream.EventRunOn:
				terminal.SetRunsOn(termstream.ParseRunOn(event.Key))
			case termstream.EventLink:
				if micros, err := strconv.ParseInt(event.Key, 10, 64); err == nil && micros > 0 {
					terminal.SetRoundTrip(time.Duration(micros) * time.Microsecond)
				}
			default:
				notifier.viewerEvent(event)
			}
		default:
			return fmt.Errorf("web shell: unexpected frame %d", frame.Kind)
		}
	}
}

// Notifier shows the shell's desktop notifications on the browser that
// views it. The browser reports whether it can show them and which one the
// person clicked.
type Notifier struct {
	out    *termstream.Writer
	events chan desktopnotify.Event
}

// Notification text bounds match the desktop notifier's.
const (
	noticeTitle = 120
	noticeBody  = 400
	noticeKey   = 200
)

func newNotifier(out *termstream.Writer) *Notifier {
	return &Notifier{out: out, events: make(chan desktopnotify.Event, 64)}
}

// Show sends a notification to the page.
func (n *Notifier) Show(note desktopnotify.Notification) {
	frame := termstream.Notification{Key: Clip(note.Key, noticeKey), Title: Clip(note.Title, noticeTitle), Body: Clip(note.Body, noticeBody), Quiet: note.Quiet, Silent: note.Silent}
	if err := n.out.Write(termstream.KindNotify, termstream.EncodeNotification(frame)); err != nil {
		n.emit(desktopnotify.Event{Kind: desktopnotify.Failed, Key: note.Key, Err: err})
		return
	}
	n.emit(desktopnotify.Event{Kind: desktopnotify.Shown, Key: note.Key})
}

// Withdraw takes a notification away from the device.
func (n *Notifier) Withdraw(key string) {
	_ = n.out.Write(termstream.KindWithdraw, []byte(Clip(key, noticeKey)))
}

// Events tells what became of the notifications.
func (n *Notifier) Events() <-chan desktopnotify.Event { return n.events }

func (n *Notifier) viewerEvent(event termstream.Event) {
	switch event.Kind {
	case termstream.EventActivated:
		n.emit(desktopnotify.Event{Kind: desktopnotify.Activated, Key: event.Key})
	case termstream.EventNotificationsReady:
		n.emit(desktopnotify.Event{Kind: desktopnotify.Ready})
	case termstream.EventNotificationsDenied:
		n.emit(desktopnotify.Event{Kind: desktopnotify.Ready, Err: desktopnotify.ErrBlocked})
	case termstream.EventNotificationsUnavailable:
		n.emit(desktopnotify.Event{Kind: desktopnotify.Ready, Err: desktopnotify.ErrUnsupported})
	}
}

// emit never blocks: events are rare, and a full buffer drops the newest.
func (n *Notifier) emit(event desktopnotify.Event) {
	select {
	case n.events <- event:
	default:
	}
}

// Clip shortens s to at most limit bytes on a rune boundary.
func Clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
