package fileio

import (
	"path/filepath"
	"testing"
)

// Every writer releases the lease, so every change is announced, after the lease
// is free again.
func TestEveryChangeIsAnnounced(t *testing.T) {
	heard := 0
	stop := OnMutation(func() {
		heard++
		if _, free := TryLockMutation(); !free {
			t.Error("the announcement came before the lease was free")
			return
		}
		mutationLease <- struct{}{} // give it back without another announcement
	})
	path := filepath.Join(t.TempDir(), "file")
	if err := WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	LockTreeMutation()()
	if heard != 2 {
		t.Fatalf("%d announcements", heard)
	}
	before := heard
	stop()
	if err := WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if heard != before {
		t.Error("a stopped listener still hears changes")
	}
}
