package sessiondb

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDamageFollowsFamilyNotOtherProfiles(t *testing.T) {
	root, other, moved := t.TempDir(), t.TempDir(), t.TempDir()
	parent := func(dir string) string { return filepath.Join(dir, "sessions", "a.db") }
	child := func(dir, name string) string { return filepath.Join(dir, "sessions", "a", "subagents", name+".db") }
	var damage Damage
	damage.Add(child(root, "broken"))
	if !damage.Contains(parent(root)) || !damage.Contains(child(root, "sibling")) || damage.Contains(parent(other)) {
		t.Fatal("wrong family")
	}
	stop := damage.Protect()
	t.Cleanup(stop)
	if err := CheckAccess(parent(other)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{parent(root), child(root, "broken"), child(root, "sibling")} {
		if db, err := OpenAndMigrate(path); !errors.Is(err, ErrDamaged) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("writer admitted %s: %v", path, err)
		}
		if db, err := OpenReader(path, 1); !errors.Is(err, ErrDamaged) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("reader admitted %s: %v", path, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("open recreated unavailable session")
		}
	}
	if err := DeleteSession(filepath.Dir(parent(root)), "a"); !errors.Is(err, ErrDamaged) {
		t.Fatal("delete accepted")
	}
	MoveProtection(root, moved)
	if CheckAccess(parent(root)) != nil || !errors.Is(CheckAccess(child(moved, "broken")), ErrDamaged) {
		t.Fatal("workspace move lost protection")
	}
	stop()
	if CheckAccess(parent(moved)) != nil {
		t.Fatal("next core inherited old decision")
	}
}
