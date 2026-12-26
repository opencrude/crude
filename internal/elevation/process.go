package elevation

import (
	"context"
	"io"
)

// Launch describes an already reviewed process. Only terminals use a size.
type Launch struct {
	Path, Dir        string
	Args, Env        []string
	Cols, Rows       int
	Interactive, TTY bool
}

// Process owns one native process tree. Closing it ends the tree.
type Process interface {
	io.ReadWriteCloser
	Wait() (int, error)
	Pid() int
	SetSize(cols, rows int) error
}

// Grant is a single connected OS authorization. Never serialize or inherit it.
type Grant interface {
	Start(context.Context, Launch) (Process, error)
	Close() error
	Done() <-chan struct{}
}
