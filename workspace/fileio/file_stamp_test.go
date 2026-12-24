package fileio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSameChangeVersionIgnoresAMissingDigest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 first"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := FileChangeVersion(path, info)
	if err != nil {
		t.Fatal(err)
	}
	meta, _, hashed := strings.Cut(fresh, digestSeparator)
	if !hashed {
		t.Fatalf("a file written just now has no digest: %q", fresh)
	}
	// The same file read later has no digest. It is still the same revision.
	if !SameChangeVersion(fresh, meta) || !SameChangeVersion(meta, fresh) {
		t.Fatal("a digest alone made the same revision differ")
	}
	if ChangeVersionIdentity(fresh) != meta || ChangeVersionIdentity(meta) != meta {
		t.Fatal("the identity of one revision depends on its digest")
	}
	if SameChangeVersion(fresh, meta+digestSeparator+"00") {
		t.Fatal("two different digests matched")
	}
	if SameChangeVersion("", "") || SameChangeVersion(meta, "") {
		t.Fatal("an empty version matched")
	}
	later := info.ModTime().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	moved, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := FileChangeVersion(path, moved)
	if err != nil {
		t.Fatal(err)
	}
	if SameChangeVersion(fresh, changed) {
		t.Fatal("a changed file matched its old version")
	}
}
