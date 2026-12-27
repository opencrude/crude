package cleanroom

import (
	"context"
	"io"
)

// MachineState is the state of a clean room's virtual machine.
type MachineState string

// Machine states. Missing means the runtime holds no machine of that name.
const (
	MachineMissing MachineState = "missing"
	MachineRunning MachineState = "running"
	MachineStopped MachineState = "stopped"
)

// Mount shares one host folder with the guest. Every mount is read-only: a
// clean room never writes to the host's disk.
type Mount struct {
	Host  string
	Guest string
}

// VsockRoute connects a guest vsock port to a host socket (a Unix socket, or
// a named pipe on Windows).
type VsockRoute struct {
	Host string
	Port uint32
}

// MachineSpec describes a new virtual machine.
type MachineSpec struct {
	Name     string
	Image    string
	CPUs     int
	Memory   string
	RootDisk string
	Workdir  string
	Mounts   []Mount
	Vsock    []VsockRoute
	// Network is one of the provider.CleanRoomNetwork policies, and Allow
	// names hosts that the guest may reach on top of it.
	Network string
	Allow   []string
	Labels  map[string]string
}

// Process is a command that runs in a virtual machine, with its streams.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser
	// Stop ends the command at once; Wait waits for it and releases it.
	Stop func() error
	Wait func() error
}

// Runtime runs virtual machines. Microsandbox is the product runtime; tests
// use a runtime that runs the guest launcher on the host.
type Runtime interface {
	// Ready checks that this computer can run clean rooms and installs the
	// pinned runtime when needed. Its error says why not, and what to do.
	Ready(ctx context.Context, progress func(string)) error
	// Check reports, without any download or program run, whether this
	// computer can run clean rooms at all.
	Check() error
	// Installed reports whether the runtime is on this computer, so a status
	// question never starts a download.
	Installed() bool
	State(ctx context.Context, name string) (MachineState, error)
	Create(ctx context.Context, spec MachineSpec, progress func(string)) error
	Start(ctx context.Context, name string) error
	// Exec starts a command in a running machine. stdin false gives the
	// command an empty input.
	Exec(ctx context.Context, name, dir string, args []string, stdin bool) (*Process, error)
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
}
