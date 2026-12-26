// Package shellaccess connects one human-authorized OS helper to one owner.
// There is no address to reconnect to and no reusable token on disk.
package shellaccess

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"crude/core/corewire"
	"crude/internal/elevation"
	"crude/types/usertext"
)

const helperFlag = "--authorized-shell"

// ValidateAccount rejects switches, control characters and empty names. The
// operating system resolves the name, and owns any password prompt.
func ValidateAccount(name string) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\"/\x00") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return usertext.InputError("Enter an account name without quotes or control characters.")
	}
	return nil
}

// Authorize asks the local OS. The listening endpoint exists only during
// consent. Loss of either end terminates the helper and all its processes.
func Authorize(ctx context.Context, account string) (elevation.Grant, error) {
	if account != "" {
		if err := ValidateAccount(account); err != nil {
			return nil, err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	l, cleanup, err := listen(account)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	nonce := rand.Text()
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(wait, func() { _ = l.Close() })
	defer stop()
	launchErr := make(chan error, 1)
	go func() {
		if err := launch(exe, l.Addr().String(), nonce, account); err != nil {
			launchErr <- err
			_ = l.Close()
		}
	}()
	c, err := l.Accept()
	if err != nil {
		select {
		case err := <-launchErr:
			return nil, err
		default:
			return nil, usertext.InputError("Access was cancelled or timed out. Check the prompt on the host computer.")
		}
	}
	_ = l.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(nonce))
	_, err = io.ReadFull(c, got)
	if err != nil || wait.Err() != nil || subtle.ConstantTimeCompare(got, []byte(nonce)) != 1 {
		_ = c.Close()
		return nil, usertext.InputError("Crude could not verify the approved shell. Try again.")
	}
	_ = c.SetDeadline(time.Time{})
	return &grant{corewire.NewMux(c, corewire.CarrierLocal, true), account != ""}, nil
}

// All OS launchers pass the PID of the listening core, not that of an
// intermediary such as runas or pkexec. The helper may start much later.
func helperArgs(addr, nonce, account string) []string {
	return []string{helperFlag, addr, nonce, account, strconv.Itoa(os.Getpid())}
}

// The original listener may already have closed while OS approval was
// pending. Check the connected handle itself before releasing even the nonce.
func identifyCore(c net.Conn, expected uint32, nonce string) error {
	if expected == 0 || !matchesCorePID(c, expected) {
		return os.ErrPermission
	}
	_, err := io.WriteString(c, nonce)
	return err
}

// RunHelper handles only the isolated, OS-launched child before a profile opens.
func RunHelper(args []string) (int, bool) {
	if len(args) == 0 || args[0] != helperFlag {
		return 0, false
	}
	if len(args) != 5 || len(args[2]) != len(rand.Text()) || args[3] != "" && ValidateAccount(args[3]) != nil || !authorizedIdentity(args[3]) {
		return 1, true
	}
	pid, err := strconv.ParseUint(args[4], 10, 32)
	if err != nil || pid == 0 {
		return 1, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	c, err := dial(ctx, args[1])
	cancel()
	if err != nil {
		return 1, true
	}
	defer func() { _ = c.Close() }()
	if err = identifyCore(c, uint32(pid), args[2]); err != nil {
		return 1, true
	}
	serve(corewire.NewMux(c, corewire.CarrierLocal, false), args[3])
	return 0, true
}
