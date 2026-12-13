package winaccess

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestReviewOnlyLocalDeniedItemAndExplicitRetry(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "drafts")
	err := fmt.Errorf("start: %w", &os.PathError{Op: "create", Path: path, Err: windows.ERROR_ACCESS_DENIED})
	var seen string
	open := func(p string) bool { seen = p; return true }
	for _, tt := range []struct {
		first, second       int32
		wantOpen, wantRetry bool
	}{{7, 4, false, false}, {6, 2, true, false}, {6, 4, true, true}} {
		seen = ""
		got := review(root, err, func(_ string, flags uint32) int32 {
			if flags == windows.MB_YESNO {
				return tt.first
			}
			return tt.second
		}, open)
		if got != tt.wantRetry || (seen == root) != tt.wantOpen {
			t.Fatalf("%+v: opened %q, retry %v", tt, seen, got)
		}
	}
	for _, e := range []error{errors.New("access denied"), os.ErrNotExist, &os.PathError{Path: filepath.Join(root, "..", "other"), Err: os.ErrPermission}} {
		if review(root, e, func(string, uint32) int32 { t.Fatal("unexpected prompt"); return 0 }, open) {
			t.Fatal("unexpected retry")
		}
	}
}
