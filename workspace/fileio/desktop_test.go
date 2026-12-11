package fileio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopOpenRejectsMissingFile(t *testing.T) {
	if err := OpenDesktopPath(filepath.Join(t.TempDir(), "not-there"), false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file must fail before launching an application: %v", err)
	}
}

func TestDesktopOpenCancelledBeforePathInspection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := OpenDesktopPathContext(ctx, filepath.Join(t.TempDir(), "not-there"), true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled desktop open inspected/launched a path: %v", err)
	}
}
