package fileops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A creator outside Crude does not hold our mutation lease. If its exclusive
// create succeeds, a competing move must leave both files exactly as they are.
func TestRenameRacesExternalCreator(t *testing.T) {
	root := t.TempDir()
	ops := New(root, nil)
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := range 240 {
		source := filepath.Join(root, fmt.Sprintf("source%d", i))
		target := filepath.Join(root, fmt.Sprintf("target%d", i))
		if err := os.WriteFile(source, []byte("ours"), 0600); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			<-start
			for range i % 5 {
				runtime.Gosched()
			}
			if i%3 == 0 {
				time.Sleep(time.Microsecond)
			}
			// An exclusive link creates a complete file in one syscall, with no
			// open handle that would accidentally prevent replacement on Windows.
			done <- os.Link(outside, target)
		}()
		close(start)
		r := ops.RenamePath(source, target)
		err := <-done
		read := func(path string) string {
			b, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			return string(b)
		}
		if err == nil {
			if r.Succeeded() || r.Detail != "target exists" || read(target) != "outside" || read(source) != "ours" {
				t.Fatalf("attempt %d replaced a concurrently created file: %+v", i, r)
			}
		} else if !errors.Is(err, os.ErrExist) || !r.Succeeded() || read(target) != "ours" {
			t.Fatalf("attempt %d: create=%v move=%+v", i, err, r)
		}
	}
}

func TestRenameOnlyChangesCaseAndKeepsExistingPeer(t *testing.T) {
	root := t.TempDir()
	ops := New(root, nil)
	source := filepath.Join(root, "readme.txt")
	target := filepath.Join(root, "README.txt")
	if err := os.WriteFile(source, []byte("same"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := ops.RenamePath(source, target); !result.Succeeded() {
		t.Fatal(result.Err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "README.txt" {
		t.Fatalf("case-only rename: %v %v", entries, err)
	}
	peer := filepath.Join(root, "other.txt")
	if err := os.WriteFile(peer, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, r := range []ResultMsg{ops.RenamePath(target, peer), ops.CopyPath(target, peer)} {
		if r.Err == nil || !strings.Contains(r.Err.Error(), "already exists") || r.Detail != "target exists" {
			t.Fatalf("lost conflict report: %+v", r)
		}
	}
}
