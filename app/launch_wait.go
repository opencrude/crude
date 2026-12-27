package app

import (
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/term"

	"crude/internal/logger"
	"crude/tui/corestop"
)

// launchWaitAfter keeps an ordinary quick restart free of a waiting view.
const launchWaitAfter = 700 * time.Millisecond

// launchWait tells the person why a new window does not open yet. In a
// terminal it is a small live view; for a script it is one line for each
// reason.
type launchWait struct {
	log    *logger.ProcessLog
	cancel func() // cancels the launch

	mu     sync.Mutex
	since  time.Time
	said   string
	view   *corestop.Waiting
	closed bool
}

// waiting is called again and again while the old core still closes.
func (w *launchWait) waiting() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if w.since.IsZero() {
		w.since = time.Now()
		w.log.Info("CORE", "waiting_for_previous_owner")
	}
	if w.view == nil && time.Since(w.since) >= launchWaitAfter {
		w.showLocked("")
	}
}

// say gives a reason, which shows at once.
func (w *launchWait) say(text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.showLocked(text)
	}
}

func (w *launchWait) showLocked(text string) {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) || w.cancel == nil {
		if text == "" {
			text = "Waiting for Crude to close. This window opens after that. Press Ctrl+C to cancel."
		}
		if w.said != text {
			w.said = text
			fmt.Fprintln(shellMessageOutput(), text)
		}
		return
	}
	if w.view == nil {
		w.view = corestop.ShowWaiting(savedTheme(), w.cancel)
	}
	if text != "" {
		w.view.Say(text)
	}
}

// hide gives the terminal to another view. A later wait can show again.
func (w *launchWait) hide() {
	w.mu.Lock()
	view := w.view
	w.view, w.said = nil, ""
	w.mu.Unlock()
	if view != nil {
		view.Close()
	}
}

func (w *launchWait) close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.hide()
}
