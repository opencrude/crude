package elevation

import (
	"context"
	"io"

	"crude/types/usertext"
)

// Launch describes an already reviewed process. Only terminals use a size.
type Launch struct {
	Path, Dir        string
	Args, Env        []string
	Cols, Rows       int
	Interactive, TTY bool
}

// Process owns one native process tree. Closing it asks for the end of the
// tree and does not wait. Wait then returns the exit code when the helper
// confirmed the end, or an error when it could not.
type Process interface {
	io.ReadWriteCloser
	Wait() (int, error)
	Pid() int
	SetSize(cols, rows int) error
}

// ErrAccessEnded is the result of a process that Crude stopped because its
// access was taken back. The helper confirmed the stop.
var ErrAccessEnded = usertext.InputError("Stopped. Administrator access was taken back. Changes that the command already made remain.")

// Grant is a single connected OS authorization. Never serialize or inherit it.
type Grant interface {
	Start(context.Context, Launch) (Process, error)
	Close() error
	Done() <-chan struct{}
}
