package uv

import (
	"io"

	"github.com/muesli/cancelreader"
)

// CancelReaderSource is an input that makes its own cancelable views. Each
// view reads until it is canceled and never takes a byte after that, so a
// program that stops and starts its input reader loses no input.
type CancelReaderSource interface {
	io.Reader
	CancelReader() (cancelreader.CancelReader, error)
}
