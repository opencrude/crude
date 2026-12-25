package app

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"crude/internal/buildinfo"
)

func TestCoreMovesOnlyOutOfAUnitOfTheUserManager(t *testing.T) {
	const manager = "0::/user.slice/user-1000.slice/user@1000.service/app.slice/"
	for _, c := range []struct {
		cgroup string
		own    bool
		want   bool
	}{
		{manager + "app-ghostty-surface-transient-1.scope\n", false, true},
		{manager + "crude.service\n", true, false},
		{manager + "app-crude-core-7.scope\n", false, false}, // a core that a core started
		// This session outlives the last login only in its own unit.
		{"0::/user.slice/user-1000.slice/session-4.scope\n", false, false},
		{"0::/\n", false, false},
		{"12:memory:/user.slice\n", false, false},
		{"", false, false},
	} {
		if got := movable(c.cgroup, 1000, c.own); got != c.want {
			t.Errorf("%q: %v", c.cgroup, got)
		}
	}
}

// A process that ran out of memory ended the terminal unit with the core in it.
func TestCoreLeavesTheUnitOfItsTerminal(t *testing.T) {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil || !movable(string(raw), os.Getuid(), false) || exec.Command("systemctl", "--user", "show", "-p", "Version").Run() != nil {
		t.Skip("this test does not run under a user service manager")
	}
	cmd := exec.Command(os.Args[0], "--core", "--server")
	home := coreTestHome(t)
	cmd.Env = append(os.Environ(), buildinfo.HomeEnv+"="+home)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	name := fmt.Sprintf("app-crude-core-%d.scope", cmd.Process.Pid)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", cmd.Process.Pid))
		if err == nil && strings.Contains(string(raw), name) {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(CoreLogPath(home))
			t.Fatalf("the core stays in %s\n%s", raw, log)
		}
	}
	policy, err := exec.Command("systemctl", "--user", "show", name, "-p", "OOMPolicy", "--value").Output()
	if got := strings.TrimSpace(string(policy)); err != nil || got != "continue" && got != "" {
		t.Fatalf("the scope has OOMPolicy=%s, %v", got, err)
	}
}
