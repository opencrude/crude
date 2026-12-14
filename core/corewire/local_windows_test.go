package corewire

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"crude/internal/elevation"
)

const standardDialerEnv = "CRUDE_TEST_STANDARD_DIALER_DATA"

// A core with administrator rights must not accept this user's standard
// processes: they could otherwise make it run commands with its rights. The
// standard process gets ErrAdministratorCore, not a plain access error.
func TestAdministratorCoreRefusesStandardProcesses(t *testing.T) {
	if !elevation.Elevated() {
		t.Skip("needs an elevated test process")
	}
	token, err := elevation.StandardToken()
	if errors.Is(err, elevation.ErrNoStandardToken) {
		t.Skip("this account has no standard user token")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listener, err := ListenLocal(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	// The same user with administrator rights still connects.
	conn, err := DialLocal(ctx, dir)
	if err != nil {
		t.Fatalf("administrator dial: %v", err)
	}
	_ = conn.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStandardDialer$", "-test.count=1")
	cmd.Env = append(os.Environ(), standardDialerEnv+"="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standard dialer: %v\n%s", err, out)
	}
}

// TestStandardDialer runs with standard rights for the test above.
func TestStandardDialer(t *testing.T) {
	dir := os.Getenv(standardDialerEnv)
	if dir == "" {
		t.Skip("started only by TestAdministratorCoreRefusesStandardProcesses")
	}
	if elevation.Elevated() {
		t.Fatal("the dialer has administrator rights")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := DialLocal(ctx, dir)
	if err == nil {
		_ = conn.Close()
		t.Fatal("a standard process connected to a core with administrator rights")
	}
	if !errors.Is(err, ErrAdministratorCore) {
		t.Fatalf("dial error = %v, want ErrAdministratorCore", err)
	}
}
