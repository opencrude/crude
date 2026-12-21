package wasmcompile

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tetratelabs/wazero"
)

func TestConcurrentLoadAndCancelledWaiter(t *testing.T) {
	var s Slot
	entered, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	build := func(context.Context, wazero.CompilationCache) error {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-finish
		return nil
	}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			if err := s.Load(t.Context(), "", build); err != nil {
				t.Error(err)
			}
		})
	}
	<-entered
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Load(ctx, "", build) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("waiter returned %v", err)
	}
	close(finish)
	group.Wait()
	if calls.Load() != 1 {
		t.Fatalf("compiled %d times", calls.Load())
	}
}

// A renderer requested during background preparation should be ready as
// soon as compilation finishes, without decoding and validating it again.
func TestLoadDuringPrime(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var s Slot
		var builds int
		var retained wazero.CompilationCache
		entered, finish := make(chan struct{}), make(chan struct{})
		build := func(ctx context.Context, cache wazero.CompilationCache) error {
			builds++
			retained = cache
			if builds == 1 {
				close(entered)
				<-finish
			}
			return nil
		}
		primed, loaded := make(chan error, 1), make(chan error, 1)
		go func() {
			primed <- s.Prime(t.Context(), dir, build, func() error {
				return errors.New("discarded a requested renderer")
			})
		}()
		<-entered
		go func() { loaded <- s.Load(t.Context(), dir, build) }()
		synctest.Wait()
		close(finish)
		if err := <-primed; err != nil {
			t.Fatal(err)
		}
		if err := <-loaded; err != nil {
			t.Fatal(err)
		}
		if retained != nil {
			defer retained.Close(context.Background())
		}
		if builds != 1 {
			t.Fatalf("loaded the same renderer %d times", builds)
		}
	})
}

func TestCancelledLoadDoesNotRetainPrime(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var s Slot
		entered, finish := make(chan struct{}), make(chan struct{})
		discarded := false
		primed, loaded := make(chan error, 1), make(chan error, 1)
		go func() {
			primed <- s.Prime(t.Context(), dir, func(context.Context, wazero.CompilationCache) error {
				close(entered)
				<-finish
				return nil
			}, func() error { discarded = true; return nil })
		}()
		<-entered
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			loaded <- s.Load(ctx, dir, func(context.Context, wazero.CompilationCache) error {
				return errors.New("started a competing build")
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-loaded; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		close(finish)
		if err := <-primed; err != nil || !discarded {
			t.Fatalf("prime: discarded=%v err=%v", discarded, err)
		}
	})
}

func TestCancelledLeaderAndFailedBuildCanRetry(t *testing.T) {
	var s Slot
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := s.Load(ctx, "", func(ctx context.Context, _ wazero.CompilationCache) error {
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	failed := errors.New("compilation failed")
	if err := s.Load(t.Context(), "", func(context.Context, wazero.CompilationCache) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	built := false
	err = s.Load(t.Context(), "", func(context.Context, wazero.CompilationCache) error { built = true; return nil })
	if !built || err != nil {
		t.Fatalf("retry built=%v: %v", built, err)
	}
}

// Compile a real module with one exported memory. Reopen from the private
// cache and instantiate twice: guest writes must never enter shared code.
func TestPrimeSharesCodeNotGuestMemory(t *testing.T) {
	code := []byte{0, 'a', 's', 'm', 1, 0, 0, 0, 5, 3, 1, 0, 1, 7, 5, 1, 1, 'm', 2, 0}
	dir := t.TempDir()
	var s Slot
	newRuntime := func(ctx context.Context, cache wazero.CompilationCache) wazero.Runtime {
		return wazero.NewRuntimeWithConfig(ctx, Config(1, cache))
	}
	var rt wazero.Runtime
	if err := s.Prime(t.Context(), dir, func(ctx context.Context, cache wazero.CompilationCache) error {
		rt = newRuntime(ctx, cache)
		_, err := rt.CompileModule(ctx, code)
		return err
	}, func() error { return rt.Close(t.Context()) }); err != nil {
		t.Fatal(err)
	}
	rt = nil
	var module wazero.CompiledModule
	if err := s.Load(t.Context(), dir, func(ctx context.Context, cache wazero.CompilationCache) error {
		if cache == nil {
			return errors.New("cache unavailable")
		}
		t.Cleanup(func() { _ = cache.Close(context.Background()) })
		rt = newRuntime(ctx, cache)
		var err error
		module, err = rt.CompileModule(ctx, code)
		return err
	}); err != nil || rt == nil {
		t.Fatalf("load after priming: %v", err)
	}
	defer rt.Close(t.Context())
	for range 2 {
		guest, err := rt.InstantiateModule(t.Context(), module, wazero.NewModuleConfig().WithName(""))
		if err != nil {
			t.Fatal(err)
		}
		mem := guest.ExportedMemory("m")
		if v, ok := mem.ReadByte(0); !ok || v != 0 || !mem.WriteByte(0, 42) {
			t.Fatal("guest memory missing or not isolated")
		}
		if _, ok := mem.Grow(1); ok {
			t.Fatal("guest exceeded memory ceiling")
		}
	}
}

// Exercise the real compiled back-edge, not a host function that happens
// to check its context. Cancelling one instance must not kill its peer.
func TestInterruptCompiledGuest(t *testing.T) {
	// (module (func (export "spin") (loop br 0)))
	code := []byte{0, 'a', 's', 'm', 1, 0, 0, 0, 1, 4, 1, 0x60, 0, 0,
		3, 2, 1, 0, 7, 8, 1, 4, 's', 'p', 'i', 'n', 0, 0,
		10, 9, 1, 7, 0, 3, 0x40, 12, 0, 11, 11}
	rt := wazero.NewRuntimeWithConfig(t.Context(), Config(1, nil))
	defer rt.Close(t.Context())
	module, err := rt.CompileModule(t.Context(), code)
	if err != nil {
		t.Fatal(err)
	}
	first, err := rt.InstantiateModule(t.Context(), module, wazero.NewModuleConfig().WithName("first"))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := rt.InstantiateModule(t.Context(), module, wazero.NewModuleConfig().WithName("peer"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := first.ExportedFunction("spin").Call(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || ctx.Err() != context.DeadlineExceeded || !first.IsClosed() || peer.IsClosed() {
			t.Fatalf("termination: err=%v first=%v peer=%v", err, first.IsClosed(), peer.IsClosed())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("guest ignored its deadline")
	}
}
