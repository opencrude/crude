package shellaccess

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/core/corewire"
	"crude/internal/elevation"
	"crude/workspace/commandrun"
)

// sharedFixture answers each system prompt with a real helper connection.
func sharedFixture(t *testing.T) (*Shared, *atomic.Int32) {
	t.Helper()
	prompts := &atomic.Int32{}
	s := NewShared()
	s.authorize = func(context.Context, string) (elevation.Grant, error) {
		prompts.Add(1)
		a, b := net.Pipe()
		go serve(corewire.NewMux(b, corewire.CarrierLocal, false), "")
		return &grant{Mux: corewire.NewMux(a, corewire.CarrierLocal, true)}, nil
	}
	t.Cleanup(s.Close)
	return s, prompts
}

// longCommand prints a line and then runs for a minute, in the system shell.
func longCommand() string {
	if runtime.GOOS == "windows" {
		return "echo begun& ping -n 60 127.0.0.1 >nul"
	}
	return "echo begun; sleep 60"
}

func startSleep(t *testing.T, g elevation.Grant) elevation.Process {
	t.Helper()
	name, args := "sleep", []string{"60"}
	if runtime.GOOS == "windows" {
		name, args = "ping", []string{"-n", "60", "127.0.0.1"}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := g.Start(t.Context(), elevation.Launch{Path: path, Args: args, Dir: os.TempDir(), Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func processEnds(p elevation.Process, within time.Duration) bool {
	done := make(chan struct{})
	go func() { defer close(done); _, _ = p.Wait() }()
	select {
	case <-done:
		return true
	case <-time.After(within):
		return false
	}
}

// The system asked again for every terminal and agent. One approval must
// serve them all, and each must still stop only its own work.
func TestOneApprovalServesEveryUse(t *testing.T) {
	s, prompts := sharedFixture(t)
	var leases [4]elevation.Grant
	var wait sync.WaitGroup
	for i := range leases {
		wait.Go(func() {
			var err error
			if leases[i], err = s.Acquire(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	if t.Failed() {
		return
	}
	first, second := startSleep(t, leases[0]), startSleep(t, leases[1])
	if err := leases[0].Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-leases[0].Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the closed use still reports access")
	}
	// Nobody reads the output of this process. That must not delay its end.
	if !processEnds(first, stopWait) {
		t.Error("a process survived the use that started it")
	}
	if processEnds(second, 300*time.Millisecond) {
		t.Error("closing one use stopped the work of another")
	}
	if _, err := leases[0].Start(t.Context(), elevation.Launch{Path: commandrun.SystemShell().Path}); err == nil {
		t.Error("a closed use started another process")
	}
	s.End() // three uses remain
	if _, err := s.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := prompts.Load(); n != 1 {
		t.Fatalf("the system asked %d times, want once", n)
	}
}

func TestApprovalEndsWithRevocationLossAndShutdown(t *testing.T) {
	s, prompts := sharedFixture(t)
	use := func() elevation.Grant {
		t.Helper()
		g, err := s.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	_ = use().Close()
	_ = use().Close()
	if n := prompts.Load(); n != 1 {
		t.Fatalf("a second use soon after the first asked again (%d prompts)", n)
	}
	s.End()
	g := use()
	if n := prompts.Load(); n != 2 {
		t.Fatalf("access that a person took back was used again (%d prompts)", n)
	}
	_ = g.(*lease).grant.Close() // the helper stops by itself
	select {
	case <-g.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a lost helper still reports access")
	}
	again := use()
	if n := prompts.Load(); n != 3 {
		t.Fatalf("a lost helper was used again (%d prompts)", n)
	}
	_ = g.Close() // an old use must not count against the new approval
	if p := startSleep(t, again); processEnds(p, 300*time.Millisecond) {
		t.Fatal("an old use stopped new work")
	}
	s.Close()
	if _, err := s.Acquire(t.Context()); err == nil {
		t.Fatal("access after shutdown")
	}
}

// A person who takes access back knows why the command stopped. It must not
// show as a command with an unknown outcome.
func TestTakingAccessBackNamesTheReason(t *testing.T) {
	s, _ := sharedFixture(t)
	g, err := s.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m := commandrun.New()
	defer m.CloseAndWait()
	if err := m.ChangeAccess(0, g); err != nil {
		t.Fatal(err)
	}
	job, err := m.StartUntracked(longCommand(), t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); job.Info().OutputBytes == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the command did not start")
		}
	}
	if err := m.ChangeAccess(1, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-job.Done():
	case <-time.After(stopWait):
		t.Fatal("the command did not stop")
	}
	info := job.Info()
	if info.Status != commandrun.AsyncKilled || info.Uncertain || info.Error != elevation.ErrAccessEnded.Error() {
		t.Fatalf("stopped command: %+v", info)
	}
}

type idleGrant struct{ done chan struct{} }

func (g idleGrant) Start(context.Context, elevation.Launch) (elevation.Process, error) {
	return nil, errors.ErrUnsupported
}
func (g idleGrant) Close() error          { close(g.done); return nil }
func (g idleGrant) Done() <-chan struct{} { return g.done }

func TestApprovalLastsWhileUsedAndThenExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prompts := 0
		s := NewShared()
		s.authorize = func(context.Context, string) (elevation.Grant, error) {
			prompts++
			return idleGrant{make(chan struct{})}, nil
		}
		defer s.Close()
		use := func(held time.Duration) {
			g, err := s.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(held)
			_ = g.Close()
			synctest.Wait()
		}
		use(3 * Idle) // a terminal that stays open for a long time
		for range 5 {
			time.Sleep(Idle - time.Second)
			use(time.Second)
		}
		if prompts != 1 {
			t.Fatalf("%d prompts while the access was in use", prompts)
		}
		time.Sleep(Idle + time.Second)
		synctest.Wait()
		use(0)
		if prompts != 2 {
			t.Fatalf("%d prompts, want a new one after %v without use", prompts, Idle)
		}
	})
}
