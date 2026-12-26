package shellaccess

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestAccountRequiresAnExplicitLogin(t *testing.T) {
	for _, name := range []string{"", "-i", "account\nadmin", "user/option", "u\x00ser", "\"user\"", "user "} {
		if ValidateAccount(name) == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, name := range []string{`EXAMPLE\test user`, `someone@example.org`, "linux-user"} {
		if err := ValidateAccount(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := dial(t.Context(), "https://example.org"); err == nil {
		t.Fatal("nonlocal helper address accepted")
	}
}

// Use the native private named pipe or Unix socket with the current process
// on both ends. No privilege prompt or password is involved.
func TestPrivateHelperChannel(t *testing.T) {
	l, cleanup, err := listen("")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	addr := l.Addr().String()
	done := make(chan error, 1)
	go func() {
		c, e := dial(ctx, addr)
		if e == nil {
			_, e = io.WriteString(c, "ready")
			_ = c.Close()
		}
		done <- e
	}()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = l.Close()
	got := make([]byte, 5)
	if _, err = io.ReadFull(conn, got); err != nil || string(got) != "ready" {
		t.Fatal(err, string(got))
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

// Run the helper side in a separate ordinary process. The expected PID must
// match the server, not the client or the owner of the filesystem entry.
func TestHelperValidatesCoreBeforeNonce(t *testing.T) {
	if addr := os.Getenv("CRUDE_TEST_SHELL_PEER"); addr != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		c, err := dial(ctx, addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		pid, err := strconv.ParseUint(os.Getenv("CRUDE_TEST_CORE_PID"), 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		err = identifyCore(c, uint32(pid), "test-only")
		if os.Getenv("CRUDE_TEST_MATCH") == "true" {
			if err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("unexpected result %v", err)
		}
		return
	}
	for _, match := range []bool{false, true} {
		t.Run(strconv.FormatBool(match), func(t *testing.T) {
			l, cleanup, err := listen("")
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			args := helperArgs(l.Addr().String(), "test-only", "")
			if args[4] != strconv.Itoa(os.Getpid()) {
				t.Fatal("wrong launcher PID")
			}
			if !match {
				args[4] = strconv.Itoa(os.Getpid() + 1)
			}
			supported := runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin"
			accept := match && supported
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			stop := context.AfterFunc(ctx, func() { _ = l.Close() })
			defer stop()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestHelperValidatesCoreBeforeNonce$")
			cmd.Env = append(os.Environ(), "CRUDE_TEST_SHELL_PEER="+args[1], "CRUDE_TEST_CORE_PID="+args[4], "CRUDE_TEST_MATCH="+strconv.FormatBool(accept))
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			conn, err := l.Accept()
			if err != nil {
				cancel()
				_ = cmd.Wait()
				t.Fatal(err, output.String())
			}
			defer func() { _ = conn.Close() }()
			_ = l.Close()
			got, readErr := io.ReadAll(io.LimitReader(conn, 32))
			if err := cmd.Wait(); err != nil {
				t.Fatalf("helper: %v: %s", err, output.String())
			}
			want := ""
			if accept {
				want = args[2]
			}
			if readErr != nil || string(got) != want {
				t.Fatalf("server received %q, want %q; error %v", got, want, readErr)
			}
		})
	}
}
