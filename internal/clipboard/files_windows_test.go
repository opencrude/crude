//go:build windows

package clipboard

import (
	"runtime"
	"slices"
	"testing"
)

func TestWindowsFileListRoundTrip(t *testing.T) {
	// The real Windows shell decodes the handle, without replacing the
	// desktop clipboard of the developer or the CI worker.
	paths := []string{`C:\folder\one file.txt`, `D:\資料\résumé.go`, `D:\資料\subfolder`}
	h, err := fileListHandle(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _, _ = gFree.Call(h) }()
	got, err := fileListPaths(h)
	if err != nil || !slices.Equal(paths, got) {
		t.Fatalf("shell read %q: %v", got, err)
	}
	for _, bad := range [][]string{nil, {`relative.txt`}, {"C:\\bad\x00file"}, make([]string, 129)} {
		if _, err := fileListHandle(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestWindowsClipboardWriterOwnsWindow(t *testing.T) {
	// Open and release without replacing or reading the desktop selection.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeWriter, err := openClipboardWriter()
	if err != nil {
		t.Fatal(err)
	}
	defer closeWriter()
	if w, _, _ := user32.MustFindProc("GetOpenClipboardWindow").Call(); w == 0 {
		t.Fatal("missing clipboard window")
	}
}
