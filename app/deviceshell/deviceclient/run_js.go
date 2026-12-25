package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall/js"
	"time"

	"crude/app/deviceshell"
	"crude/app/internal/browsersession"
	"crude/app/internal/pagebridge"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/remotelink"
	"crude/internal/buildinfo"
	"crude/internal/termstream"
)

func run() {
	pagebridge.Serve(func(ctx context.Context, s *browsersession.Session, options pagebridge.Options) (termstream.Close, error) {
		if options.Seed == nil || options.CoreFingerprint == "" || options.Device == "" {
			return termstream.Close{}, errors.New("this browser is not paired")
		}
		identity, err := remotelink.IdentityFromSeed(options.Seed)
		if err != nil {
			return termstream.Close{}, err
		}
		home, err := buildinfo.Home()
		if err != nil {
			return termstream.Close{}, err
		}
		state := filepath.Join(home, buildinfo.DataDir())
		if err := os.MkdirAll(state, 0o700); err != nil {
			return termstream.Close{}, err
		}
		carrier := coreclient.LinkCarrier(options.URL, identity, options.CoreFingerprint)
		// The page tells a computer that it cannot reach from a shell that
		// failed: it tries the first one again by itself.
		var unreached atomic.Pointer[error]
		// A computer that runs another build of Crude never takes this shell
		// again. It ends, so that the page loads the new one.
		var outdated atomic.Bool
		var shell io.ReadWriteCloser
		started := make(chan struct{})
		shell = deviceshell.Start(ctx, deviceshell.Config{
			Device:   options.Device,
			Resume:   options.Resume,
			StateDir: state,
			MoveClock: func(ahead time.Duration) {
				js.Global().Call("crudeMoveClock", float64(ahead)/float64(time.Millisecond))
			},
			Env:    os.Environ(),
			Logger: consoleLog{},
			Dial: func(ctx context.Context, clientID string) (*coreclient.Client, error) {
				client, err := coreclient.Dial(ctx, carrier, clientID)
				if err != nil {
					unreached.Store(&err)
					if coreprotocol.OtherBuild(err) && outdated.CompareAndSwap(false, true) {
						go func() {
							<-started
							_ = shell.Close() // it saves its drafts first
						}()
					}
				} else {
					unreached.Store(nil)
				}
				return client, err
			},
		})
		close(started)
		end, err := s.RunShell(ctx, shell)
		if outdated.Load() {
			return termstream.Close{Reason: termstream.CloseVersion}, nil
		}
		if failed := unreached.Load(); err == nil && end.Reason == termstream.CloseFailed && failed != nil {
			return termstream.Close{}, *failed
		}
		return end, err
	})
}

// consoleLog writes the shell's log to the browser console.
type consoleLog struct{}

func (consoleLog) write(level, tag, message string, pairs []any) {
	var line strings.Builder
	fmt.Fprintf(&line, "%s %s %s %s", time.Now().Format("15:04:05.000"), level, tag, message)
	for i := 0; i+1 < len(pairs); i += 2 {
		fmt.Fprintf(&line, " %v=%v", pairs[i], pairs[i+1])
	}
	fmt.Fprintln(os.Stderr, line.String())
}

func (l consoleLog) Info(tag, message string, pairs ...any)  { l.write("INFO", tag, message, pairs) }
func (l consoleLog) Warn(tag, message string, pairs ...any)  { l.write("WARN", tag, message, pairs) }
func (l consoleLog) Error(tag, message string, pairs ...any) { l.write("ERROR", tag, message, pairs) }
func (l consoleLog) Debug(string, string, ...any)            {}
