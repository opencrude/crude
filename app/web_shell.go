package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"crude/internal/termstream"
	"crude/tui/desktopnotify"
	"crude/tui/hostterm"
)

// A web shell is the shell that the core hosts for one paired browser
// device. The core starts it as its own process: its standard input and
// output carry a terminal stream (internal/termstream) instead of a console,
// and it connects to the core as a local session narrowed to that device.
// So the browser gets the whole Crude shell, while it runs only a small link
// client and a terminal.

// webShellHost is the browser terminal and notifier of a web shell.
type webShellHost struct {
	device   string
	terminal *hostterm.Terminal
	notifier *webNotifier
}

// webShellTerm is the terminal type of the browser terminal: Ghostty's
// terminal core, built for the web.
const webShellTerm = "xterm-ghostty"

// validWebShellDevice accepts a device ID as remotelink makes it: base64url.
func validWebShellDevice(device string) bool {
	if device == "" || len(device) > 64 {
		return false
	}
	for _, r := range device {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// webShellProfile is the private composer profile of a device's shell. One
// shell per device runs at a time, so the profile lock never conflicts.
func webShellProfile(device string) string { return "web-" + device }

// RunWebShell runs the web shell for one device on standard input and
// output. The first frame is the viewer's size. The shell quits when its
// input ends: the core closes it when the device is gone for good.
func RunWebShell(home, device string) error {
	if !validWebShellDevice(device) {
		return errors.New("a web shell needs a valid device ID")
	}
	frames := termstream.NewReader(os.Stdin)
	out := termstream.NewWriter(os.Stdout)
	first, err := frames.Read()
	if err != nil {
		return fmt.Errorf("read the first frame of the web shell: %w", err)
	}
	size, err := termstream.DecodeSize(first.Data)
	if first.Kind != termstream.KindAttach || err != nil || !size.Valid() {
		return errors.New("the web shell must start with a valid size")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input := hostterm.NewInput()
	// The page draws with the font it ships, which has the Nerd Font icons.
	terminal := &hostterm.Terminal{Input: input, Output: out.OutputWriter(), Env: os.Environ(), Cols: size.Cols, Rows: size.Rows, Context: ctx, NerdFont: true}
	// The shell asks for the on-screen keyboard when the person taps into
	// text and puts it away when the focus leaves text.
	terminal.Keyboard = func(mode byte) { _ = out.Write(termstream.KindKeyboard, []byte{mode}) }
	// The composer's Attach opens the device's own file chooser.
	terminal.PickFiles = func(x, y int) {
		_ = out.Write(termstream.KindPickFiles, termstream.EncodeCell(termstream.Cell{X: x, Y: y}))
	}
	// The page follows fingers itself, so it must know what they can move.
	terminal.TouchState = func(state termstream.Touch) { _ = out.Write(termstream.KindTouch, termstream.EncodeTouch(state)) }
	notifier := newWebNotifier(out)
	// The pixel size reaches the shell as a terminal would report it, so
	// images know the cell size from the first frame.
	_, _ = input.Write(hostterm.ResizeReport(size.Cols, size.Rows, size.Width, size.Height))
	go func() {
		err := pumpWebShellInput(frames, terminal, notifier)
		input.CloseWithError(err)
		cancel()
	}()
	root, err := os.UserHomeDir()
	if err != nil {
		root = home
	}
	flags := CLIFlags{webShell: &webShellHost{device: device, terminal: terminal, notifier: notifier}}
	var next coreRestartExit
	err = runConnectedShellAttachment(home, root, "", webShellProfile(device), flags, &next)
	if err != nil {
		_ = out.Write(termstream.KindClose, termstream.EncodeClose(termstream.Close{Reason: termstream.CloseFailed, Message: shellFailureMessage(err)}))
		return err
	}
	return out.Write(termstream.KindClose, termstream.EncodeClose(termstream.Close{Reason: termstream.CloseExited, Message: "You closed Crude."}))
}

// shellFailureMessage is one short line for the browser. It never carries
// more than the first line of the error.
func shellFailureMessage(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	if len(line) > 300 {
		line = line[:300]
		for !utf8.ValidString(line) {
			line = line[:len(line)-1]
		}
	}
	return "Crude stopped: " + line
}

// pumpWebShellInput moves the stream's frames into the hosted terminal until
// the stream ends. It returns the reason the stream ended.
func pumpWebShellInput(frames *termstream.Reader, terminal *hostterm.Terminal, notifier *webNotifier) error {
	for {
		frame, err := frames.Read()
		if err != nil {
			return err
		}
		switch frame.Kind {
		case termstream.KindInput:
			_, _ = terminal.Input.Write(frame.Data)
		case termstream.KindResize, termstream.KindAttach:
			size, err := termstream.DecodeSize(frame.Data)
			if err != nil || !size.Valid() {
				return errors.New("web shell: invalid size")
			}
			if frame.Kind == termstream.KindAttach {
				terminal.Redraw()
			}
			terminal.Resize(size.Cols, size.Rows, size.Width, size.Height)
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

// webNotifier shows the shell's desktop notifications on the browser that
// views it. The browser reports whether it can show them and which one the
// person clicked.
type webNotifier struct {
	out    *termstream.Writer
	events chan desktopnotify.Event
}

// Notification text bounds match the desktop notifier's.
const (
	webNoticeTitle = 120
	webNoticeBody  = 400
	webNoticeKey   = 200
)

func newWebNotifier(out *termstream.Writer) *webNotifier {
	return &webNotifier{out: out, events: make(chan desktopnotify.Event, 64)}
}

func (n *webNotifier) Show(note desktopnotify.Notification) {
	frame := termstream.Notification{Key: clip(note.Key, webNoticeKey), Title: clip(note.Title, webNoticeTitle), Body: clip(note.Body, webNoticeBody), Quiet: note.Quiet, Silent: note.Silent}
	if err := n.out.Write(termstream.KindNotify, termstream.EncodeNotification(frame)); err != nil {
		n.emit(desktopnotify.Event{Kind: desktopnotify.Failed, Key: note.Key, Err: err})
		return
	}
	n.emit(desktopnotify.Event{Kind: desktopnotify.Shown, Key: note.Key})
}

func (n *webNotifier) Withdraw(key string) {
	_ = n.out.Write(termstream.KindWithdraw, []byte(clip(key, webNoticeKey)))
}

func (n *webNotifier) Events() <-chan desktopnotify.Event { return n.events }

func (n *webNotifier) viewerEvent(event termstream.Event) {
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
func (n *webNotifier) emit(event desktopnotify.Event) {
	select {
	case n.events <- event:
	default:
	}
}

// clip shortens s to at most limit bytes on a rune boundary.
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
