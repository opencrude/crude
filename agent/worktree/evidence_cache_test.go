package worktree

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A warm evidence cache saves decoding only. File data that a caller gets
// and changes never reaches the next caller, and evidence that changed or
// went missing on disk fails as it does on a cold service.
func TestWarmEvidenceIsPrivateAndNeverReplacesDiskEvidence(t *testing.T) {
	_, _, s := fixture(t)
	ctx := t.Context()
	c, err := s.Create(ctx, Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(c.Baseline["a.txt"].Data)
	// The context that Create returned shares nothing with the cache.
	copy(c.Baseline["a.txt"].Data, "XXXX")
	first, err := s.Inspect(c.ID)
	if err != nil || !bytes.Equal(first.Baseline["a.txt"].Data, want) {
		t.Fatalf("Create's context changed the saved baseline: %q %v", first.Baseline["a.txt"].Data, err)
	}
	// Neither does a loaded one.
	copy(first.Baseline["a.txt"].Data, "YYYY")
	second, err := s.Inspect(c.ID)
	if err != nil || !bytes.Equal(second.Baseline["a.txt"].Data, want) {
		t.Fatalf("a loaded context changed the cached baseline: %q %v", second.Baseline["a.txt"].Data, err)
	}

	evidence := s.filesPath(c.ID)
	saved, err := os.ReadFile(evidence)
	if err != nil {
		t.Fatal(err)
	}
	// Same size, other bytes: only the digest can tell.
	tampered := bytes.Clone(saved)
	tampered[len(tampered)/2] ^= 1
	if err := os.WriteFile(evidence, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(ctx, c.ID); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("a review used cached evidence that changed on disk: %v", err)
	}
	if err := os.WriteFile(evidence, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(ctx, c.ID); err != nil {
		t.Fatalf("intact evidence: %v", err)
	}
	if err := os.Remove(evidence); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Review(ctx, c.ID); err == nil {
		t.Fatal("a review used cached evidence that is missing on disk")
	}
	if err := s.Unpin(c.ID, testOwner); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(ctx, c.ID, testOwner); err == nil {
		t.Fatal("cleanup went on without the saved baseline")
	}
	if _, err := os.Stat(c.Root); err != nil {
		t.Fatalf("the checkout was removed without its evidence: %v", err)
	}
}

// An entry that is used while its idle timer fires stays.
func TestEvidenceCacheKeepsAnEntryUsedAsItsTimerFires(t *testing.T) {
	c := newEvidenceCache(1 << 20)
	c.put("d", map[string]File{"a": {Data: []byte("x")}}, nil, 10)
	e := c.entries["d"]
	// The timer fired a moment ago and its callback waits for the lock while
	// a get uses the entry.
	e.used = time.Now()
	c.expire("d", e)
	if _, _, ok := c.get("d"); !ok {
		t.Fatal("a used entry was dropped")
	}
	e.used = time.Now().Add(-2 * idleEvidence)
	c.expire("d", e)
	if _, _, ok := c.get("d"); ok {
		t.Fatal("an idle entry stayed")
	}
	if c.bytes != 0 {
		t.Fatalf("bytes after drop: %d", c.bytes)
	}
}

// A capture stops once the files it read exceed the byte budget; it does not
// read the whole project first. A file that an accepted document replaces
// does not count.
func TestCaptureStopsAtTheByteBudget(t *testing.T) {
	root, store, _ := fixture(t)
	for i := range 40 {
		put(t, root, filepath.Join("big", string(rune('a'+i%26))+strings.Repeat("x", i/26)+".bin"), bytes.Repeat([]byte{byte(i)}, 64<<10))
	}
	s, err := Open(root, store+"-small", Options{MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := range 40 {
		paths = append(paths, "big/"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".bin")
	}
	// The reads themselves stop: they never hold the whole project.
	if _, err := s.readAll(t.Context(), root, "", paths, nil); !errors.Is(err, errBaselineBudget) {
		t.Fatalf("reads of 2.5 MiB under a 1 MiB budget: %v", err)
	}
	if _, err := s.capture(t.Context(), root, "", nil, nil, true); !errors.Is(err, errBaselineBudget) {
		t.Fatalf("2.5 MiB under a 1 MiB budget: %v", err)
	}
	// One large file that a small accepted document replaces fits.
	s2, err := Open(root, store+"-docs", Options{MaxBytes: 128 << 10})
	if err != nil {
		t.Fatal(err)
	}
	only := filepath.Join(t.TempDir(), "only")
	if err := os.MkdirAll(only, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, only, "large.bin", bytes.Repeat([]byte{1}, 512<<10))
	files, err := s2.capture(t.Context(), only, "", map[string]Document{"large.bin": {Revision: 1, Exists: true, Data: []byte("small")}}, nil, false)
	if err != nil || string(files["large.bin"].Data) != "small" {
		t.Fatalf("a replaced file counted against the budget: %v", err)
	}
}

// A folder that becomes a link while the files are read makes the capture
// fail: files behind it may be outside the checkout.
func TestCaptureScanNoticesAFolderThatBecameALink(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "sub")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	scan := &captureScan{folder: map[string]bool{}}
	if scan.linked(folder) {
		t.Fatal("a folder is not a link")
	}
	if err := scan.recheck(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), folder); err != nil {
		t.Skip("symbolic links are not available:", err)
	}
	if err := scan.recheck(); err == nil {
		t.Fatal("a folder that became a link was not noticed")
	}
}

// A file or a folder that is a link only while the file is opened leads the
// read outside the checkout. The capture must not keep those bytes, also when
// the link is gone again before the file is checked.
func TestReadRefusesALinkThatLedTheOpenOutside(t *testing.T) {
	for _, swap := range []string{"file", "folder"} {
		for _, restore := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s restored=%v", swap, restore), func(t *testing.T) {
				outside, dir := t.TempDir(), t.TempDir()
				put(t, outside, "file.txt", []byte("outside"))
				folder := filepath.Join(dir, "sub")
				if err := os.Mkdir(folder, 0o755); err != nil {
					t.Fatal(err)
				}
				put(t, folder, "file.txt", []byte("inside"))
				target, from := filepath.Join(outside, "file.txt"), filepath.Join(folder, "file.txt")
				if swap == "folder" {
					target, from = outside, folder
				}
				scan := newCaptureScan(dir)
				scan.beforeOpen = func(string) {
					if err := os.Rename(from, from+".moved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, from); err != nil {
						t.Skip("symbolic links are not available:", err)
					}
				}
				if restore {
					scan.afterOpen = func(string) {
						if err := os.Remove(from); err != nil {
							t.Fatal(err)
						}
						if err := os.Rename(from+".moved", from); err != nil {
							t.Fatal(err)
						}
					}
				}
				f, err := (&Service{options: Options{MaxFileBytes: 1 << 20}}).readIn(dir, "", "sub/file.txt", scan)
				if !errors.Is(err, errChangedWhileRead) {
					t.Fatalf("the read followed a link outside: %+v, %v", f, err)
				}
			})
		}
	}
}

// A file behind a folder that is a link is not part of the checkout, and a
// root that is reached through a link still reads its own files.
func TestReadKeepsItsOwnFilesAndSkipsLinkedOnes(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	put(t, outside, "file.txt", []byte("outside"))
	put(t, dir, "own.txt", []byte("own"))
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("symbolic links are not available:", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	s := &Service{options: Options{MaxFileBytes: 1 << 20}}
	if f, err := s.read(link, "", "sub/file.txt"); f != nil || err != nil {
		t.Fatalf("a file behind a linked folder was read: %+v, %v", f, err)
	}
	if f, err := s.read(link, "", "own.txt"); err != nil || f == nil || string(f.Data) != "own" {
		t.Fatalf("an own file was not read: %+v, %v", f, err)
	}
}
