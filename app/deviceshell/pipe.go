package deviceshell

import (
	"context"
	"errors"
	"io"
	"sync"
)

// Start runs a shell in this process and returns the page's end of its
// terminal stream. Close stops the shell and waits until it saved its drafts.
func Start(ctx context.Context, config Config) io.ReadWriteCloser {
	ctx, cancel := context.WithCancel(ctx)
	input, page := io.Pipe()
	output, shell := io.Pipe()
	c := &conn{Reader: output, Writer: page, cancel: cancel, done: make(chan struct{})}
	c.close = sync.OnceFunc(func() {
		// The shell quits when its input ends. Its last output has no
		// reader then, and must not hold it.
		_ = page.Close()
		_ = output.Close()
		<-c.done
		cancel()
	})
	go func() {
		defer close(c.done)
		err := Run(ctx, config, input, shell)
		_ = input.Close()
		if err == nil || errors.Is(err, context.Canceled) {
			err = io.EOF
		}
		_ = shell.CloseWithError(err)
	}()
	return c
}

type conn struct {
	io.Reader
	io.Writer
	cancel context.CancelFunc
	close  func()
	done   chan struct{}
}

func (c *conn) Close() error {
	c.close()
	return nil
}
