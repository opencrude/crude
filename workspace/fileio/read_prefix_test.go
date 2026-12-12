package fileio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadPrefixSharedDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "短.txt")
	buf := make([]byte, 5)
	if _, err := ReadPrefixSharedDelete(path, buf); err == nil {
		t.Fatal("missing file read as empty")
	}
	for _, text := range []string{"abcdef", "ab", "", "12345"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		n, err := ReadPrefixSharedDelete(path, buf)
		if err != nil || string(buf[:n]) != text[:min(len(text), len(buf))] {
			t.Fatalf("read %q: %d bytes, %v", text, n, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
