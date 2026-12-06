package fsnotify

import (
	"errors"
	"testing"
)

// A Windows watch error cannot consume the close request before the reader
// sees it. A blocked error delivery used to take Close's reply channel.
func TestSendErrorRetainsCloseRequest(t *testing.T) {
	watcher := &readDirChangesW{Errors: make(chan error), done: make(chan chan<- error, 1)}
	reply := make(chan error)
	watcher.done <- reply
	if watcher.sendError(errors.New("injected watch error")) {
		t.Fatal("sendError reported delivery while closing")
	}
	select {
	case got := <-watcher.done:
		if got != reply {
			t.Fatal("sendError changed the pending close reply")
		}
	default:
		t.Fatal("sendError lost the close request and Close cannot return")
	}
}
