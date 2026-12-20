package cleanroom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/workspace/commandrun"
)

// Microsandbox runs clean rooms in microsandbox microVMs
// (https://github.com/superradcompany/microsandbox): hardware-isolated
// virtual machines with their own kernel, started from an OCI image. Crude
// drives its command line program, msb, at the pinned version. It uses an msb
// on PATH when its version is at least the pin; otherwise it installs the
// pinned release under Dir, after checking the archive's SHA-256.
type Microsandbox struct {
	Pins Pins
	// Dir is Crude's own microsandbox home: the installed runtime and the
	// state of the machines that it runs.
	Dir string
	// Client downloads the runtime. Nil uses Crude's network settings.
	Client *http.Client
	// LookPath finds a program on PATH. Nil uses exec.LookPath.
	LookPath func(string) (string, error)

	mu      sync.Mutex
	program string
	env     []string
	ready   bool
}

var _ Runtime = (*Microsandbox)(nil)

// msbOutputLimit bounds what Crude keeps of an msb command's output, except
// for an exec whose output the caller reads.
const msbOutputLimit = 1 << 20

func (m *Microsandbox) lookPath(name string) (string, error) {
	if m.LookPath != nil {
		return m.LookPath(name)
	}
	return exec.LookPath(name)
}

// Ready checks this computer, then finds or installs msb and asks it to
// check the computer's virtualization.
func (m *Microsandbox) Ready(ctx context.Context, progress func(string)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready {
		return nil
	}
	if err := hostSupport(runtime.GOOS, runtime.GOARCH); err != nil {
		return err
	}
	if err := virtualizationAvailable(); err != nil {
		return err
	}
	program, env, err := m.findProgram(ctx, progress)
	if err != nil {
		return err
	}
	m.program, m.env = program, env
	if _, err := m.runLocked(ctx, nil, "doctor"); err != nil {
		return fmt.Errorf("this computer cannot start the clean room's virtual machine yet. microsandbox reports: %w", err)
	}
	m.ready = true
	return nil
}

// Check implements Runtime.
func (m *Microsandbox) Check() error {
	if err := hostSupport(runtime.GOOS, runtime.GOARCH); err != nil {
		return err
	}
	return virtualizationAvailable()
}

// Installed implements Runtime: Crude's own install, or an msb on PATH.
func (m *Microsandbox) Installed() bool {
	m.mu.Lock()
	ready := m.ready
	m.mu.Unlock()
	if ready || installedVersion(m.Dir) == m.Pins.Microsandbox.Version {
		return true
	}
	_, err := m.lookPath(msbName())
	return err == nil
}

// hostSupport names the computers that run clean rooms.
func hostSupport(goos, goarch string) error {
	switch PlatformKey(goos, goarch) {
	case "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64", "darwin-arm64":
		return nil
	case "darwin-amd64":
		return errors.New("clean rooms need a Mac with Apple silicon; an Intel Mac cannot run them")
	}
	return fmt.Errorf("clean rooms do not run on %s/%s. They run on Linux with KVM, Windows 11 with Windows Hypervisor Platform, and Macs with Apple silicon", goos, goarch)
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+`)

// findProgram returns msb and its environment. Crude's own install comes
// first: its version is the pin. An msb on PATH serves when it is new enough.
func (m *Microsandbox) findProgram(ctx context.Context, progress func(string)) (string, []string, error) {
	want := m.Pins.Microsandbox.Version
	own := filepath.Join(m.Dir, "bin", msbName())
	ownEnv := append(os.Environ(), "MSB_HOME="+m.Dir)
	if installedVersion(m.Dir) == want {
		if _, err := os.Stat(own); err == nil {
			return own, ownEnv, nil
		}
	}
	if found, err := m.lookPath(msbName()); err == nil {
		out, err := m.runProgram(ctx, found, os.Environ(), nil, "--version")
		if err == nil {
			if version := versionPattern.FindString(string(out)); version != "" && atLeastVersion(version, want) {
				return found, os.Environ(), nil
			}
		}
	}
	if progress != nil {
		progress("Installing the clean room runtime (microsandbox " + want + ")…")
	}
	if err := m.install(ctx); err != nil {
		return "", nil, fmt.Errorf("install the clean room runtime: %w", err)
	}
	return own, ownEnv, nil
}

func msbName() string {
	if runtime.GOOS == "windows" {
		return "msb.exe"
	}
	return "msb"
}

// run runs msb with arguments and returns its standard output.
func (m *Microsandbox) run(ctx context.Context, args ...string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ready {
		return nil, errors.New("the clean room runtime is not ready")
	}
	return m.runLocked(ctx, nil, args...)
}

func (m *Microsandbox) runLocked(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	return m.runProgram(ctx, m.program, m.env, stdin, args...)
}

// runProgram runs a program to its end and keeps its output, bounded. An
// error carries the last lines that the program wrote to its error stream.
func (m *Microsandbox) runProgram(ctx context.Context, program string, env []string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.Command(program, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	var stdout, stderr limitedBuffer
	stdout.limit, stderr.limit = msbOutputLimit, msbOutputLimit
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	stop, wait, err := commandrun.StartPipeCommand(cmd)
	if err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = stop()
		_ = <-done // the stopped command's error says only that it stopped
		return nil, ctx.Err()
	}
	if err != nil {
		detail := lastLines(stderr.String(), 6)
		if detail == "" {
			detail = lastLines(stdout.String(), 6)
		}
		if detail == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%s", detail)
	}
	return stdout.Bytes(), nil
}

// State reads the machine's state from msb's machine list.
func (m *Microsandbox) State(ctx context.Context, name string) (MachineState, error) {
	out, err := m.run(ctx, "ls", "--format", "json")
	if err != nil {
		return "", fmt.Errorf("list the clean room machines: %w", err)
	}
	return parseMachineState(out, name)
}

func parseMachineState(out []byte, name string) (MachineState, error) {
	var machines []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &machines); err != nil {
		return "", fmt.Errorf("read the clean room machine list: %w", err)
	}
	for _, machine := range machines {
		if machine.Name != name {
			continue
		}
		switch strings.ToLower(machine.Status) {
		case "running", "starting", "draining":
			return MachineRunning, nil
		}
		return MachineStopped, nil
	}
	return MachineMissing, nil
}

// Create makes and boots a machine.
func (m *Microsandbox) Create(ctx context.Context, spec MachineSpec, progress func(string)) error {
	if progress != nil {
		progress("Creating the clean room's virtual machine…")
	}
	if _, err := m.run(ctx, createArgs(spec, m.Pins)...); err != nil {
		return fmt.Errorf("create the clean room's virtual machine: %w", err)
	}
	return nil
}

// createArgs is the msb command line that creates a machine for spec.
func createArgs(spec MachineSpec, pins Pins) []string {
	args := []string{"create", spec.Image, "--name", spec.Name, "--quiet"}
	if spec.CPUs > 0 {
		args = append(args, "--cpus", strconv.Itoa(spec.CPUs))
	}
	if spec.Memory != "" {
		args = append(args, "--memory", spec.Memory)
	}
	if spec.RootDisk != "" {
		args = append(args, "--root-disk", spec.RootDisk)
	}
	if spec.Workdir != "" {
		args = append(args, "--workdir", spec.Workdir)
	}
	for _, mount := range spec.Mounts {
		args = append(args, "--volume", mount.Host+":"+mount.Guest+":ro")
	}
	for _, route := range spec.Vsock {
		args = append(args, "--vsock", route.Host+":"+strconv.FormatUint(uint64(route.Port), 10))
	}
	args = append(args, networkArgs(spec.Network, spec.Allow, pins.Registries)...)
	for _, key := range slices.Sorted(maps.Keys(spec.Labels)) {
		args = append(args, "--label", key+"="+spec.Labels[key])
	}
	return args
}

// networkArgs turns a network policy into msb's rules. Off denies every
// address. Registries and allowed hosts start from that and allow names: a
// name rule needs the request's real host name, so these policies inspect
// HTTPS with microsandbox's own certificate authority, which it adds to the
// guest's trust store. Open allows the public internet but no private,
// loopback or host address.
func networkArgs(policy string, allow, registries []string) []string {
	var hosts []string
	switch policy {
	case provider.CleanRoomNetworkOpen:
		if len(allow) == 0 {
			return []string{"--net", "public"}
		}
	case provider.CleanRoomNetworkRegistries:
		hosts = append(hosts, registries...)
	}
	for _, host := range allow {
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	if policy == provider.CleanRoomNetworkOpen {
		// Extra hosts on top of the public internet: those may be private.
		args := []string{"--net", "public"}
		for _, host := range hosts {
			args = append(args, "--net-rule", "allow@"+host)
		}
		return args
	}
	if len(hosts) == 0 {
		return []string{"--no-net"}
	}
	args := []string{"--no-net", "--net-rule", "allow@dns", "--tls-intercept"}
	for _, host := range hosts {
		args = append(args, "--net-rule", "allow@"+host)
	}
	return args
}

// Start boots a stopped machine.
func (m *Microsandbox) Start(ctx context.Context, name string) error {
	if _, err := m.run(ctx, "start", "--quiet", name); err != nil {
		return fmt.Errorf("start the clean room's virtual machine: %w", err)
	}
	return nil
}

// Exec runs a command in the machine. With stdin, the command's input and
// output stream as they come, so a protocol can run over them.
func (m *Microsandbox) Exec(ctx context.Context, name, dir string, args []string, stdin bool) (*Process, error) {
	m.mu.Lock()
	program, env, ready := m.program, m.env, m.ready
	m.mu.Unlock()
	if !ready {
		return nil, errors.New("the clean room runtime is not ready")
	}
	command := []string{"exec", "--quiet", "--stream"}
	if !stdin {
		command = append(command, "--no-stdin")
	}
	if dir != "" {
		command = append(command, "--workdir", dir)
	}
	command = append(command, name, "--")
	command = append(command, args...)
	cmd := exec.Command(program, command...)
	cmd.Env = env
	return startProcess(cmd, stdin)
}

// startProcess starts a configured command with piped streams on an owned
// process tree.
func startProcess(cmd *exec.Cmd, stdin bool) (*Process, error) {
	var in io.WriteCloser
	if stdin {
		var err error
		if in, err = cmd.StdinPipe(); err != nil {
			return nil, err
		}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = errWrite
	stop, wait, err := commandrun.StartPipeCommand(cmd)
	_ = errWrite.Close()
	if err != nil {
		_ = errRead.Close()
		return nil, err
	}
	if in == nil {
		in = nopWriteCloser{}
	}
	return &Process{Stdin: in, Stdout: out, Stderr: errRead, Stop: stop, Wait: wait}, nil
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return 0, io.ErrClosedPipe }
func (nopWriteCloser) Close() error                { return nil }

// Stop shuts a machine down and keeps its disk.
func (m *Microsandbox) Stop(ctx context.Context, name string) error {
	if _, err := m.run(ctx, "stop", "--quiet", name); err != nil {
		return fmt.Errorf("stop the clean room's virtual machine: %w", err)
	}
	return nil
}

// Remove stops a machine and deletes it with its disk.
func (m *Microsandbox) Remove(ctx context.Context, name string) error {
	if _, err := m.run(ctx, "rm", "--force", "--quiet", name); err != nil {
		return fmt.Errorf("remove the clean room's virtual machine: %w", err)
	}
	return nil
}

// limitedBuffer keeps at most limit bytes and drops the rest.
type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func (b *limitedBuffer) String() string { return string(b.Bytes()) }

// lastLines returns the last n nonempty lines of text.
func lastLines(text string, n int) string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// stopTimeout bounds a machine stop that runs while Crude closes.
const stopTimeout = 30 * time.Second
