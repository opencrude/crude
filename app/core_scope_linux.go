package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// ownScope moves the core out of the systemd unit of the terminal that started
// it. When the memory runs out, the kernel stops one process, but systemd then
// stops everything else in the unit of that process (OOMPolicy=stop, its
// default). One large build ended the terminal, the core and all sessions. In a
// scope of its own that continues, the core and its other commands go on. The
// commands belong to the same scope, so this comes before the core starts any.
//
// It returns the name of the scope, or "" where the core stays: without a user
// service manager, as a service of its own, or in a login session outside that
// manager, which ends with the last login while the core must not.
func ownScope(ctx context.Context) (string, error) {
	pid := os.Getpid()
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", nil
	}
	if !movable(string(raw), os.Getuid(), os.Getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(pid)) {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx))
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	if err := errors.Join(conn.Auth(nil), conn.Hello()); err != nil {
		return "", err
	}
	type property struct {
		Name  string
		Value dbus.Variant
	}
	type auxiliary struct {
		Name       string
		Properties []property
	}
	name := fmt.Sprintf("app-crude-core-%d.scope", pid)
	manager := conn.Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1")
	var job dbus.ObjectPath
	// Versions before 253 have no OOMPolicy for scopes and never stop one.
	for _, policy := range [][]property{{{"OOMPolicy", dbus.MakeVariant("continue")}}, nil} {
		err = manager.CallWithContext(ctx, "org.freedesktop.systemd1.Manager.StartTransientUnit", 0, name, "fail", append(policy,
			property{"Description", dbus.MakeVariant("Crude core")},
			property{"Slice", dbus.MakeVariant("app.slice")},
			property{"CollectMode", dbus.MakeVariant("inactive-or-failed")},
			property{"PIDs", dbus.MakeVariant([]uint32{uint32(pid)})},
		), []auxiliary{}).Store(&job)
		var refused dbus.Error
		if !errors.As(err, &refused) || refused.Name != "org.freedesktop.DBus.Error.PropertyReadOnly" && !strings.Contains(refused.Error(), "OOMPolicy") {
			break
		}
	}
	if err != nil {
		return "", err
	}
	// The move is a job of the manager. The commands of the core inherit its
	// unit, so wait until the core is there.
	for {
		if raw, err := os.ReadFile("/proc/self/cgroup"); err == nil && strings.Contains(string(raw), name) {
			return name, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("the core did not reach %s: %w", name, ctx.Err())
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// movable reports a cgroup file of a process that a user service manager can
// put into another unit. own says that systemd started this process as the
// service that it is in.
func movable(cgroup string, uid int, own bool) bool {
	for line := range strings.Lines(cgroup) {
		unit, ok := strings.CutPrefix(strings.TrimSpace(line), "0::")
		if !ok {
			continue
		}
		return !own && strings.Contains(unit, fmt.Sprintf("/user@%d.service/", uid)) && !strings.HasPrefix(path.Base(unit), "app-crude-core-")
	}
	return false
}
