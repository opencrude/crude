package filewatch

import (
	"github.com/fsnotify/fsnotify"

	"crude/workspace/fileio"
)

// notifications are the reports of a native watcher. A reader that ignores
// them still drains them, so the watcher never waits for it.
func notifications(events chan fsnotify.Event, failures chan error) (<-chan fsnotify.Event, <-chan error) {
	if !fileio.IgnoreNotifications() {
		return events, failures
	}
	go func() {
		for range events { //nolint:revive // the watcher closes the channel
		}
	}()
	go func() {
		for range failures { //nolint:revive // the watcher closes the channel
		}
	}()
	return nil, nil
}
