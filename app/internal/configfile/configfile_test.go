package configfile

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

func TestRewriteSerializesPreimagesAndKeepsRejectedBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	const count = 16
	var wg sync.WaitGroup
	for range count {
		wg.Go(func() {
			if err := Rewrite(path, os.Rename, func(data []byte, err error) ([]byte, error) {
				if err != nil {
					return nil, err
				}
				n, e := strconv.Atoi(string(data))
				if e != nil {
					return nil, e
				}
				return []byte(strconv.Itoa(n + 1)), nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	reject := errors.New("precondition rejected")
	if err := Rewrite(path, os.Rename, func([]byte, error) ([]byte, error) { return []byte("not committed"), reject }); !errors.Is(err, reject) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != strconv.Itoa(count) {
		t.Fatalf("committed config = %q, %v", got, err)
	}
	if matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".config-*")); err != nil || len(matches) != 0 {
		t.Fatalf("staging residue = %v, %v", matches, err)
	}
}
