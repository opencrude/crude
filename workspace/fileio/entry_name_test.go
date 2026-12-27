package fileio

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A write never succeeds under another name than the one that was asked for.
func TestWritesKeepTheNameOrRefuseIt(t *testing.T) {
	for _, name := range []string{"plain.txt", "two words", "日本語", "dot.", "space ", "a:b", "NUL", "bad\xff", ".hidden", "lone\xed\xa0\x80"} {
		dir := t.TempDir()
		err := WriteAtomicNewChecked(dir+string(filepath.Separator)+name, []byte("text"), 0o600, nil)
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		switch {
		case err == nil && (len(entries) != 1 || entries[0].Name() != name):
			t.Errorf("%q was written as %v", name, entries)
		case err != nil && len(entries) != 0:
			t.Errorf("%q was refused (%v) and left %v", name, err, entries)
		case err != nil && runtime.GOOS != "windows" && runtime.GOOS != "darwin":
			t.Errorf("%q: %v", name, err)
		}
	}
}
