//go:build !windows
// +build !windows

package uv

import (
	"io"

	"github.com/muesli/cancelreader"
)

// NewCancelReader creates a new [cancelreader.CancelReader] that provides a
// cancelable reader interface that can be used to cancel reads.
// A reader that makes its own cancelable views (CancelReaderSource) gives a
// new view: wrapping it in a fallback reader would drop the bytes of a read
// that a cancel ends.
func NewCancelReader(r io.Reader) (cancelreader.CancelReader, error) {
	if source, ok := r.(CancelReaderSource); ok {
		return source.CancelReader()
	}
	return cancelreader.NewReader(r) //nolint:wrapcheck
}
