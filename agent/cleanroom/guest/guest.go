// Package guest is the clean room launcher that runs inside the virtual
// machine. The host starts it with cleanroom.GuestHelperFlag. It prepares
// the workspace copy, connects the model relay and runs Crude as an ACP
// agent, or reports the changes that the clean room made. Everything it
// writes to the host is untrusted there: the host checks it.
package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"crude/agent/cleanroom"
	"crude/internal/buildinfo"
)

// RunHelper runs the launcher when args start with cleanroom.GuestHelperFlag.
func RunHelper(args []string) (int, bool) {
	if len(args) == 0 || args[0] != cleanroom.GuestHelperFlag {
		return 0, false
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "crude: the clean room launcher needs one operation")
		return 2, true
	}
	layout := DefaultLayout()
	var err error
	switch args[1] {
	case cleanroom.GuestServe:
		err = Serve(context.Background(), layout, os.Stdin, os.Stdout, os.Stderr)
	case cleanroom.GuestChanges:
		err = WriteChanges(layout, os.Stdout)
	default:
		err = fmt.Errorf("unknown clean room operation %q", args[1])
	}
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), true
		}
		fmt.Fprintln(os.Stderr, "crude: clean room:", err)
		return 1, true
	}
	return 0, true
}

// Layout holds the launcher's folders. Tests use temporary ones; the virtual
// machine uses DefaultLayout.
type Layout struct {
	Program   string
	Config    string
	Source    string
	Workspace string
	State     string
	// Dial connects to the host's model relay. Nil dials the host over vsock.
	Dial func(ctx context.Context, port uint32) (io.ReadWriteCloser, error)
}

// DefaultLayout is the layout inside the clean room's virtual machine.
func DefaultLayout() Layout {
	return Layout{
		Program:   cleanroom.GuestProgram,
		Config:    cleanroom.GuestConfig,
		Source:    cleanroom.GuestSource,
		Workspace: cleanroom.GuestWorkspace,
		State:     cleanroom.GuestState,
	}
}

func (l Layout) home() string         { return filepath.Join(l.State, "home") }
func (l Layout) baselinePath() string { return filepath.Join(l.State, "baseline.json") }

func (l Layout) readRoom() (cleanroom.RoomFile, error) {
	var room cleanroom.RoomFile
	data, err := os.ReadFile(filepath.Join(l.Config, cleanroom.RoomFileName))
	if err != nil {
		return room, fmt.Errorf("read the room description: %w", err)
	}
	if err := json.Unmarshal(data, &room); err != nil {
		return room, fmt.Errorf("read the room description: %w", err)
	}
	if room.Version != cleanroom.RoomVersion {
		return room, fmt.Errorf("the room description has version %d; this Crude reads version %d", room.Version, cleanroom.RoomVersion)
	}
	return room, nil
}

// Serve runs Crude as an ACP agent on the given streams, inside the clean
// room. On the first start it copies the project into the workspace.
func Serve(ctx context.Context, layout Layout, stdin io.Reader, stdout, stderr io.Writer) error {
	room, err := layout.readRoom()
	if err != nil {
		return err
	}
	if err := prepareWorkspace(layout); err != nil {
		return err
	}
	if err := installConfig(layout); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	forwarder, err := startForwarder(ctx, room, layout.Dial)
	if err != nil {
		return err
	}
	defer func() { _ = forwarder.Close() }()

	cmd := exec.CommandContext(ctx, layout.Program, "--acp")
	cmd.Dir = layout.Workspace
	cmd.Env = guestEnv(layout)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Crude in the clean room: %w", err)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(signals)
	go func() {
		select {
		case <-signals:
			cancel()
		case <-ctx.Done():
		}
	}()
	return cmd.Wait()
}

// guestEnv is the environment of Crude in the clean room. It starts from
// the virtual machine's own environment, which holds nothing of the host.
func guestEnv(layout Layout) []string {
	env := []string{
		buildinfo.HomeEnv + "=" + layout.home(),
		"HOME=" + os.Getenv("HOME"),
		"PATH=" + os.Getenv("PATH"),
		"LANG=C.UTF-8",
	}
	if os.Getenv("HOME") == "" {
		env[1] = "HOME=/root"
	}
	if os.Getenv("PATH") == "" {
		env[2] = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	return env
}

// installConfig gives Crude in the clean room the configuration that the
// host prepared. Crude writes to its configuration, so the guest keeps its
// own copy; the host's copy is read-only. A later start replaces the copy:
// the host decides which accounts the clean room has.
func installConfig(layout Layout) error {
	data, err := os.ReadFile(filepath.Join(layout.Config, cleanroom.GuestConfigFile))
	if err != nil {
		return fmt.Errorf("read the clean room configuration: %w", err)
	}
	dir := filepath.Join(layout.home(), buildinfo.DataDir())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	target := filepath.Join(dir, "config.json")
	temporary := target + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, target)
}
