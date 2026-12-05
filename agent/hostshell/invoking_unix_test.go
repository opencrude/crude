//go:build linux || darwin

package hostshell

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestInvokingUnixShellProcess(t *testing.T) {
	if want := os.Getenv("CRUDE_TEST_INVOKING_SHELL"); want != "" {
		if host, got := Invocation(); host != os.Getenv("CRUDE_TEST_INVOKING_HOST") || got != want {
			t.Fatalf("launch = %s/%s, want %s/%s", host, got, os.Getenv("CRUDE_TEST_INVOKING_HOST"), want)
		}
		return
	}
	host := runtime.GOOS
	if release, _ := os.ReadFile("/proc/sys/kernel/osrelease"); strings.Contains(strings.ToLower(string(release)), "microsoft") {
		host = "wsl"
	}
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bash", "zsh", "dash"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			t.Setenv("CRUDE_TEST_INVOKING_HOST", host)
			t.Setenv("CRUDE_TEST_INVOKING_SHELL", name)
			t.Setenv("CRUDE_TEST_INVOKING_IMAGE", image)
			t.Setenv("SHELL", "/not/the/actual/shell")
			cmd := exec.CommandContext(t.Context(), shell, "-c", `"$CRUDE_TEST_INVOKING_IMAGE" '-test.run=^TestInvokingUnixShellProcess$'; exit $?`)
			if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "PASS") {
				t.Fatalf("native shell evidence test (%s/%s): %v\n%s", host, name, err, out)
			}
		})
	}
}
