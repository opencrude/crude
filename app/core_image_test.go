package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/app/internal/corefiles"
)

// `go run .` deletes its temporary executable when the shell exits, and a
// rebuild overwrites crude.exe, while the detached core keeps running. The core
// must therefore never run from (and pin) the image that started it.
func TestDetachedCoreDoesNotPinTheStartingExecutable(t *testing.T) {
	home := coreTestHome(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starter := filepath.Join(t.TempDir(), "crude"+filepath.Ext(self))
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(starter, os.O_CREATE|os.O_WRONLY, 0o700)
	if err == nil {
		_, err = io.Copy(out, in)
		err = errors.Join(err, out.Close())
	}
	_ = in.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A genuine SSH session starts the core and closes cleanly, exactly like a
	// shell process that started the core and quit. Empty input admits no session.
	_, closeRelay := startCoreStdioClient(t, ctx, starter)
	closeRelay()
	status, err := CoreStatus(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(status.Executable) != corefiles.ImageDir(home) {
		t.Fatalf("core runs from %s, not a staged image under %s", status.Executable, corefiles.ImageDir(home))
	}
	owner, err := readCoreOwner(home)
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.Stat(status.Executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := corefiles.VerifyImage(status.Executable, owner.Digest); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(starter); err != nil {
		t.Fatalf("the running core still pins the executable that started it: %v", err)
	}
	if _, err := CoreStatus(ctx, home); err != nil {
		t.Fatalf("core did not survive removal of the starting executable: %v", err)
	}
	current, err := os.Stat(status.Executable)
	if err != nil || !os.SameFile(image, current) {
		t.Fatalf("retained image identity changed: %v", err)
	}
	if err := corefiles.VerifyImage(status.Executable, owner.Digest); err != nil {
		t.Fatalf("retained image bytes changed: %v", err)
	}
}
