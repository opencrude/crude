// Package cleanroomtest is a clean room runtime for tests. It runs the real
// guest launcher on the host, in place of a virtual machine, so a test can
// drive the whole trampoline: relay, model relay, launcher, agent and
// change export. It gives no isolation; the virtual machine does that.
package cleanroomtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"crude/agent/cleanroom"
	"crude/agent/cleanroom/guest"
)

// Runtime implements cleanroom.Runtime with folders on the host.
type Runtime struct {
	// Dir holds one folder per machine.
	Dir string
	// Unavailable, when set, is the error of Ready and Check.
	Unavailable error

	mu       sync.Mutex
	machines map[string]*machine
	created  []cleanroom.MachineSpec
	removed  []string
}

type machine struct {
	spec    cleanroom.MachineSpec
	state   cleanroom.MachineState
	running map[*cleanroom.Process]context.CancelFunc
}

var _ cleanroom.Runtime = (*Runtime)(nil)

// Ready implements cleanroom.Runtime.
func (r *Runtime) Ready(context.Context, func(string)) error { return r.Unavailable }

// Check implements cleanroom.Runtime.
func (r *Runtime) Check() error { return r.Unavailable }

// Installed implements cleanroom.Runtime.
func (r *Runtime) Installed() bool { return true }

// State implements cleanroom.Runtime.
func (r *Runtime) State(_ context.Context, name string) (cleanroom.MachineState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.machines[name]; m != nil {
		return m.state, nil
	}
	return cleanroom.MachineMissing, nil
}

// Create implements cleanroom.Runtime.
func (r *Runtime) Create(_ context.Context, spec cleanroom.MachineSpec, _ func(string)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.machines == nil {
		r.machines = map[string]*machine{}
	}
	if r.machines[spec.Name] != nil {
		return fmt.Errorf("machine %s exists", spec.Name)
	}
	for _, dir := range []string{"workspace", "state"} {
		if err := os.MkdirAll(filepath.Join(r.Dir, spec.Name, dir), 0o700); err != nil {
			return err
		}
	}
	r.machines[spec.Name] = &machine{spec: spec, state: cleanroom.MachineRunning, running: map[*cleanroom.Process]context.CancelFunc{}}
	r.created = append(r.created, spec)
	return nil
}

// Start implements cleanroom.Runtime.
func (r *Runtime) Start(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.machines[name]
	if m == nil {
		return errors.New("no such machine")
	}
	m.state = cleanroom.MachineRunning
	return nil
}

// Stop implements cleanroom.Runtime.
func (r *Runtime) Stop(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.machines[name]; m != nil {
		for _, cancel := range m.running {
			cancel()
		}
		m.state = cleanroom.MachineStopped
	}
	return nil
}

// Remove implements cleanroom.Runtime.
func (r *Runtime) Remove(_ context.Context, name string) error {
	r.mu.Lock()
	m := r.machines[name]
	delete(r.machines, name)
	r.removed = append(r.removed, name)
	r.mu.Unlock()
	if m != nil {
		for _, cancel := range m.running {
			cancel()
		}
	}
	return os.RemoveAll(filepath.Join(r.Dir, name))
}

// Created returns the specifications of the machines that were made.
func (r *Runtime) Created() []cleanroom.MachineSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.created)
}

// Removed returns the names of the machines that were deleted.
func (r *Runtime) Removed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.removed)
}

// Layout returns the launcher layout of a machine: its mounts as host
// folders and its own workspace and state folders.
func (r *Runtime) Layout(name string) (guest.Layout, error) {
	r.mu.Lock()
	m := r.machines[name]
	r.mu.Unlock()
	if m == nil {
		return guest.Layout{}, errors.New("no such machine")
	}
	layout := guest.Layout{
		Workspace: filepath.Join(r.Dir, name, "workspace"),
		State:     filepath.Join(r.Dir, name, "state"),
	}
	for _, mount := range m.spec.Mounts {
		switch mount.Guest {
		case cleanroom.GuestBin:
			layout.Program = filepath.Join(mount.Host, "crude")
		case cleanroom.GuestConfig:
			layout.Config = mount.Host
		case cleanroom.GuestSource:
			layout.Source = mount.Host
		}
	}
	if len(m.spec.Vsock) > 0 {
		socket := m.spec.Vsock[0].Host
		layout.Dial = func(ctx context.Context, _ uint32) (io.ReadWriteCloser, error) { return dial(ctx, socket) }
	}
	return layout, nil
}

// Exec implements cleanroom.Runtime. It runs the guest launcher's
// operation in this process.
func (r *Runtime) Exec(ctx context.Context, name, _ string, args []string, stdin bool) (*cleanroom.Process, error) {
	if len(args) != 3 || args[0] != cleanroom.GuestProgram || args[1] != cleanroom.GuestHelperFlag {
		return nil, fmt.Errorf("the test runtime runs only the launcher, not %s", strings.Join(args, " "))
	}
	layout, err := r.Layout(name)
	if err != nil {
		return nil, err
	}
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	errRead, errWrite := io.Pipe()
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan error, 1)
	process := &cleanroom.Process{Stdin: inWrite, Stdout: outRead, Stderr: errRead}
	r.mu.Lock()
	m := r.machines[name]
	if m == nil || m.state != cleanroom.MachineRunning {
		r.mu.Unlock()
		cancel()
		return nil, errors.New("the machine is not running")
	}
	m.running[process] = cancel
	r.mu.Unlock()
	var input io.Reader = inRead
	if !stdin {
		_ = inWrite.Close()
		input = strings.NewReader("")
	}
	go func() {
		var err error
		switch args[2] {
		case cleanroom.GuestServe:
			err = guest.Serve(runCtx, layout, input, outWrite, errWrite)
		case cleanroom.GuestChanges:
			err = guest.WriteChanges(layout, outWrite)
		default:
			err = fmt.Errorf("unknown operation %s", args[2])
		}
		if err != nil {
			_, _ = fmt.Fprintln(errWrite, err)
		}
		_ = outWrite.Close()
		_ = errWrite.Close()
		_ = inRead.Close()
		done <- err
	}()
	var once sync.Once
	var waitErr error
	process.Stop = func() error {
		cancel()
		return nil
	}
	process.Wait = func() error {
		once.Do(func() {
			waitErr = <-done
			cancel()
			r.mu.Lock()
			if m := r.machines[name]; m != nil {
				delete(m.running, process)
			}
			r.mu.Unlock()
		})
		return waitErr
	}
	return process, nil
}
