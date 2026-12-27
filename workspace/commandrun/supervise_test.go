package commandrun

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"crude/internal/elevation"
)

// stuckGrant starts processes that never end and never answer a stop, like a
// process the system cannot end, or an authorized helper that is gone.
type stuckGrant struct{ done chan struct{} }

func (g stuckGrant) Start(context.Context, elevation.Launch) (elevation.Process, error) {
	return stuckProcess(g), nil
}
func (g stuckGrant) Close() error          { return nil }
func (g stuckGrant) Done() <-chan struct{} { return g.done }

type stuckProcess struct{ done chan struct{} }

func (p stuckProcess) Read([]byte) (int, error)    { <-p.done; return 0, io.EOF }
func (p stuckProcess) Write(b []byte) (int, error) { return len(b), nil }
func (p stuckProcess) Close() error                { return nil }
func (p stuckProcess) Wait() (int, error)          { <-p.done; return 0, nil }
func (p stuckProcess) Pid() int                    { return 4242 }
func (p stuckProcess) SetSize(int, int) error      { return nil }

func stuckManager(t *testing.T) *Manager {
	t.Helper()
	g := stuckGrant{make(chan struct{})}
	t.Cleanup(func() { close(g.done) })
	m := New()
	m.stopWait = 100 * time.Millisecond
	if err := m.ChangeAccess(m.Rights().Generation, g); err != nil {
		t.Fatal(err)
	}
	return m
}

func within(t *testing.T, what string, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not end", what)
	}
}

// A person presses Stop on a command that the system does not end. The job
// says that it is stopping, then ends with what is not known.
func TestStopOfAStuckCommandShowsItsProgressAndEnds(t *testing.T) {
	m := stuckManager(t)
	m.stopWait = 500 * time.Millisecond
	settled := make(chan Info, 1)
	m.SetSettleObserver(func(info Info) { settled <- info })
	started, err := m.Start("stuck", "exit 0", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // a second press changes nothing
		if err := m.KillRef(started.Ref()); err != nil {
			t.Fatal(err)
		}
	}
	if info, _ := m.Check("stuck"); info.Status != AsyncRunning || !info.Stopping {
		t.Fatalf("the job does not show the stop: %+v", info)
	}
	within(t, "the stop", func() {
		info := <-settled
		if info.Status != AsyncFailed || !info.Uncertain || info.Stopping || !strings.Contains(info.Error, "did not confirm the stop") {
			t.Errorf("a stop without a confirmation settled as %+v", info)
		}
	})
	if m.Running() {
		t.Fatal("the job still counts as running")
	}
}

// Crude must close when a command does not.
func TestCloseDoesNotWaitForAStuckCommand(t *testing.T) {
	m := stuckManager(t)
	if _, err := m.Start("job", "exit 0", t.TempDir(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.StartUntracked("exit 0", t.TempDir(), 0); err != nil {
		t.Fatal(err)
	}
	within(t, "closing", m.CloseAndWait)
}

func TestTimeoutEndsAStuckCommand(t *testing.T) {
	m := stuckManager(t)
	uc, err := m.StartUntracked("exit 0", t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	within(t, "the command", func() { <-uc.Done() })
}

func TestKillAndWaitReportsTheEnd(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	if _, err := m.Start("live", asyncHelperCommand(), t.TempDir(), 0); err != nil {
		t.Fatal(err)
	}
	info, err := m.KillAndWait(t.Context(), "live")
	if err != nil || info.Status != AsyncKilled || info.Stopping {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := m.KillAndWait(t.Context(), "none"); !errors.Is(err, ErrAsyncCommandNotFound) {
		t.Fatal(err)
	}
}
