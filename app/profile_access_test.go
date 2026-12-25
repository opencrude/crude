package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"crude/types/usertext"
)

func TestReadOnlyProfileStartupGuidance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions required")
	}
	for _, name := range []string{"new", "existing"} {
		t.Run(name, func(t *testing.T) {
			home := startupOwnerHome(t)
			locked := home
			if name == "existing" {
				writeStartupConfig(t, "{}")
				locked = DataDir(home)
			}
			if err := os.Chmod(locked, 0555); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Chmod(locked, 0o700) }()
			if err := os.WriteFile(filepath.Join(locked, "probe"), nil, 0600); err == nil {
				t.Skip("host can write through read-only directory permissions")
			} else if !os.IsPermission(err) {
				t.Fatal(err)
			}
			a := &App{home: home, projectDir: t.TempDir(), clientProfile: "review"}
			err := a.Run()
			want := "Crude cannot write to " + DataDir(home) + ". Check the folder permissions."
			if got := usertext.Reason(err); got != want {
				t.Errorf("startup reason = %q, want %q", got, want)
			}
			if !strings.Contains(usertext.Detail(err), DataDir(home)) {
				t.Errorf("missing diagnostic path: %v", err)
			}
		})
	}
}

func TestProfileWriteReasonPreservesCause(t *testing.T) {
	home := t.TempDir()
	cause := &os.PathError{Op: "mkdir", Path: DataDir(home), Err: syscall.EROFS}
	err := profileWriteError(home, cause)
	if !errors.Is(err, syscall.EROFS) || err.Error() != cause.Error() || !strings.Contains(usertext.Reason(err), "Check the folder permissions.") {
		t.Fatalf("read-only volume: %v", err)
	}
	if profileWriteError(home, ErrClientProfileBusy) != ErrClientProfileBusy {
		t.Fatal("wrong guidance for a busy profile")
	}
}
