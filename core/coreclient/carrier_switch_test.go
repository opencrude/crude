package coreclient

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/buildinfo"
)

type observedCarrier struct {
	corewire.Conn
	retries atomic.Int32
	resume  chan struct{}
}

func (c *observedCarrier) OpenStream(ctx context.Context, class corewire.Class) (corewire.Stream, error) {
	select {
	case <-c.Done():
		// Cap the reproduction even if every retry finds the same dead link.
		if c.retries.Add(1) >= 64 {
			<-c.resume
		}
	default:
	}
	return c.Conn.OpenStream(ctx, class)
}

func TestCarrierLossDuringSwitchParksWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeCore{t: t, handle: func(_ coreprotocol.Open, _ []byte, s corewire.Stream) {
			reply(s, &coreprotocol.BoolResult{OK: true})
		}}
		old := &observedCarrier{resume: make(chan struct{})}
		c, err := Dial(t.Context(), func(ctx context.Context) (corewire.Conn, error) {
			old.Conn, _ = f.dialer()(ctx)
			return old, nil
		}, "switch")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		switched := make(chan error, 1)
		go func() {
			switched <- c.SwitchCarrier(t.Context(), func(ctx context.Context) (corewire.Conn, error) {
				<-old.resume
				return f.dialer()(ctx)
			}, f.dialer())
		}()
		synctest.Wait()
		f.dropCarriers()
		<-old.Done()
		var out coreprotocol.BoolResult
		result := make(chan error, 1)
		go func() {
			result <- c.Call(t.Context(), "workspace", "during-switch", &coreprotocol.Empty{}, &out)
		}()
		ctx, cancel := context.WithCancel(t.Context())
		cancelled := make(chan error, 1)
		go func() {
			cancelled <- c.Call(ctx, "workspace", "cancelled", &coreprotocol.Empty{}, nil)
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		attempts := old.retries.Load()
		if len(cancelled) == 0 {
			t.Error("cancellation waited for the replacement carrier")
		}
		close(old.resume)
		if err := <-cancelled; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled command survived carrier loss: %v", err)
		}
		if err := <-switched; err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil || !out.OK {
			t.Fatalf("command did not resume: %+v %v", out, err)
		}
		if attempts != 0 {
			t.Fatalf("%d stream opens on the lost carrier while the replacement was dialing", attempts)
		}
	})
}

func TestCarrierSwitchRetainsOwnerAndDoesNotReplayCommands(t *testing.T) {
	f := &fakeCore{t: t, handle: func(_ coreprotocol.Open, _ []byte, s corewire.Stream) {
		reply(s, &coreprotocol.BoolResult{OK: true})
	}}
	c := dial(t, f)
	owner := c.Owner()
	old, err := c.current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SwitchCarrier(t.Context(), f.dialer(), f.dialer()); err != nil {
		t.Fatal(err)
	}
	if c.Owner() != owner {
		t.Fatal("carrier upgrade replaced session owner")
	}
	select {
	case <-old.Done():
	default:
		t.Fatal("replaced carrier remains open")
	}
	f.mu.Lock()
	hellos := append([]coreprotocol.Hello(nil), f.hellos...)
	f.mu.Unlock()
	if len(hellos) != 2 || hellos[1].Resume == nil || hellos[1].Resume.SessionID != "session" || hellos[1].Build != buildinfo.ProtocolBuild {
		t.Fatalf("upgrade was not an exact-cohort session resume: %+v", hellos)
	}
	var out coreprotocol.BoolResult
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := c.Call(ctx, "workspace", "still-usable", &coreprotocol.Empty{}, &out); err != nil || !out.OK {
		t.Fatal(err, out)
	}
}

func TestCarrierSwitchFailureAndCancelledOwnershipPreserveUsableCarrier(t *testing.T) {
	f := &fakeCore{t: t, handle: func(_ coreprotocol.Open, _ []byte, s corewire.Stream) { reply(s, &coreprotocol.BoolResult{OK: true}) }}
	c := dial(t, f)
	old, err := c.current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dialFailure := errors.New("reviewed endpoint unavailable")
	if err := c.SwitchCarrier(t.Context(), func(context.Context) (corewire.Conn, error) { return nil, dialFailure }, f.dialer()); !errors.Is(err, dialFailure) {
		t.Fatal(err)
	}
	if err := c.acquireCarrierChange(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	err = c.SwitchCarrier(ctx, func(context.Context) (corewire.Conn, error) { called = true; return nil, dialFailure }, f.dialer())
	c.releaseCarrierChange()
	if !errors.Is(err, context.Canceled) || called {
		t.Fatal("cancelled ownership wait dialed a new endpoint", err)
	}
	current, err := c.current(t.Context())
	if err != nil || current != old {
		t.Fatal("failed upgrade displaced current carrier", err)
	}
	var out coreprotocol.BoolResult
	if err := c.Call(t.Context(), "workspace", "still-usable", &coreprotocol.Empty{}, &out); err != nil || !out.OK {
		t.Fatal(err, out)
	}
}

// The upgrade attempt and the later reconnect policy are separate: an SSH
// session must not re-dial SSH just to try a direct carrier, and only a
// successful switch installs the policy that later carrier loss uses.
func TestCarrierSwitchInstallsReconnectPolicyOnlyOnSuccess(t *testing.T) {
	f := &fakeCore{t: t, handle: func(_ coreprotocol.Open, _ []byte, s corewire.Stream) { reply(s, &coreprotocol.BoolResult{OK: true}) }}
	c := dial(t, f)
	var reconnects atomic.Int32
	reconnect := func(ctx context.Context) (corewire.Conn, error) { reconnects.Add(1); return f.dialer()(ctx) }
	failed := func(context.Context) (corewire.Conn, error) { return nil, errors.New("direct carrier unreachable") }
	if err := c.SwitchCarrier(t.Context(), failed, reconnect); err == nil {
		t.Fatal("unreachable upgrade reported success")
	}
	if reconnects.Load() != 0 {
		t.Fatal("a failed upgrade dialed the reconnect policy")
	}
	call := func() {
		t.Helper()
		var out coreprotocol.BoolResult
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := c.Call(ctx, "workspace", "still-usable", &coreprotocol.Empty{}, &out); err != nil || !out.OK {
			t.Fatal(err, out)
		}
	}
	f.dropCarriers()
	call()
	if reconnects.Load() != 0 {
		t.Fatal("a failed upgrade replaced the session's reconnect policy")
	}
	if err := c.SwitchCarrier(t.Context(), f.dialer(), reconnect); err != nil {
		t.Fatal(err)
	}
	if reconnects.Load() != 0 {
		t.Fatal("the upgrade attempt dialed the reconnect policy")
	}
	f.dropCarriers()
	call()
	if reconnects.Load() == 0 {
		t.Fatal("carrier loss after an upgrade did not use the installed reconnect policy")
	}
}

func TestCloseCancelsInFlightCarrierHandshake(t *testing.T) {
	f := &fakeCore{t: t, handle: func(coreprotocol.Open, []byte, corewire.Stream) {}}
	c := dial(t, f)
	started := make(chan struct{})
	var server *corewire.Mux
	result := make(chan error, 1)
	go func() {
		result <- c.SwitchCarrier(context.Background(), func(context.Context) (corewire.Conn, error) {
			a, b := net.Pipe()
			server = corewire.NewMux(b, corewire.CarrierLocal, false)
			go func() { _, _ = server.AcceptStream(t.Context()); close(started) }()
			return corewire.NewMux(a, corewire.CarrierLocal, true), nil
		}, f.dialer())
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upgrade did not begin handshake")
	}
	defer server.Close()
	closed := make(chan struct{})
	go func() { _ = c.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close waited for upgrade handshake timeout")
	}
	if err := <-result; err == nil {
		t.Fatal("closed session committed a carrier upgrade")
	}
}
