package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	"crude/agent/cleanroom"
)

// forwarder accepts the model requests of Crude in the clean room on a
// loopback port and carries each connection to the host's model relay. It
// adds nothing: the relay on the host decides what each request may reach.
//
// Each agent process of the clean room has its own launcher, and the port is
// the same for all of them. When the port is in use, another launcher in
// this machine forwards; this one waits and takes the port when it is free,
// so the model relay works as long as one launcher runs.
type forwarder struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	listener net.Listener
}

// retakeInterval is how often a waiting launcher tries to take the port.
const retakeInterval = 200 * time.Millisecond

func startForwarder(ctx context.Context, room cleanroom.RoomFile, dial func(context.Context, uint32) (io.ReadWriteCloser, error)) (*forwarder, error) {
	if room.RelayPort <= 0 || room.RelayPort > 65535 {
		return nil, fmt.Errorf("the room description names no model relay port")
	}
	if dial == nil {
		dial = dialHost
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(room.RelayPort))
	listener, err := net.Listen("tcp", address)
	if err != nil && !errors.Is(err, syscall.EADDRINUSE) {
		return nil, fmt.Errorf("open the model relay port: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	f := &forwarder{cancel: cancel}
	f.wg.Go(func() {
		for {
			if listener == nil {
				timer := time.NewTimer(retakeInterval)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if listener, err = net.Listen("tcp", address); err != nil {
					listener = nil
					continue
				}
			}
			f.mu.Lock()
			if ctx.Err() != nil {
				f.mu.Unlock()
				_ = listener.Close()
				return
			}
			f.listener = listener
			f.mu.Unlock()
			f.accept(ctx, listener, room.VsockPort, dial)
			return
		}
	})
	return f, nil
}

func (f *forwarder) accept(ctx context.Context, listener net.Listener, port uint32, dial func(context.Context, uint32) (io.ReadWriteCloser, error)) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		f.wg.Go(func() { f.carry(ctx, conn, port, dial) })
	}
}

func (f *forwarder) carry(ctx context.Context, conn net.Conn, port uint32, dial func(context.Context, uint32) (io.ReadWriteCloser, error)) {
	defer func() { _ = conn.Close() }()
	upstream, err := dial(ctx, port)
	if err != nil {
		return
	}
	defer func() { _ = upstream.Close() }()
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		_ = upstream.Close()
	})
	defer stop()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, conn)
		if half, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		if half, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
}

func (f *forwarder) Close() error {
	f.mu.Lock()
	f.cancel()
	var err error
	if f.listener != nil {
		err = f.listener.Close()
	}
	f.mu.Unlock()
	f.wg.Wait()
	return err
}
