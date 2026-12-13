package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func revisionOf(t *testing.T, service *Service, path string, area ChangeArea) string {
	t.Helper()
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range snapshot.Changes {
		if change.Path == path && change.Area == area {
			if change.Revision == "" {
				t.Fatalf("%s has no revision", path)
			}
			return change.Revision
		}
	}
	t.Fatalf("%s (%d) is not listed: %+v", path, area, snapshot.Changes)
	return ""
}

// settle moves a file's modification time out of the racy window, as time
// passing would.
func settle(t *testing.T, root, name string, age time.Duration) {
	t.Helper()
	when := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(name)), when, when); err != nil {
		t.Fatal(err)
	}
}

// A revision changes exactly when the compared bytes can change: never for an
// unrelated stage, always for the file's own edit, and on every read while the
// file is still inside the racy window.
func TestGitChangeRevisionFollowsComparedBytes(t *testing.T) {
	_, wt, service, root := reviewRepository(t, true)
	reviewWrite(t, root, "file.txt", "One\n")
	reviewWrite(t, root, "new.txt", "Untracked\n")
	settle(t, root, "file.txt", time.Minute)
	settle(t, root, "new.txt", time.Minute)
	working := revisionOf(t, service, "file.txt", AreaWorking)
	untracked := revisionOf(t, service, "new.txt", AreaUntracked)
	if again := revisionOf(t, service, "file.txt", AreaWorking); again != working {
		t.Fatal("an unchanged file changed revision between reads")
	}

	reviewWrite(t, root, "other.txt", "staged elsewhere")
	if _, err := wt.Add("other.txt"); err != nil {
		t.Fatal(err)
	}
	if revisionOf(t, service, "file.txt", AreaWorking) != working || revisionOf(t, service, "new.txt", AreaUntracked) != untracked {
		t.Fatal("staging another file changed this file's revision")
	}

	reviewWrite(t, root, "file.txt", "Two\n")
	settle(t, root, "file.txt", 30*time.Second)
	edited := revisionOf(t, service, "file.txt", AreaWorking)
	if edited == working {
		t.Fatal("a same-size edit kept the old revision")
	}

	// Inside the racy window a second same-size write may keep its time, so
	// the revision never repeats until the file settles.
	reviewWrite(t, root, "file.txt", "Six\n")
	first := revisionOf(t, service, "file.txt", AreaWorking)
	if second := revisionOf(t, service, "file.txt", AreaWorking); first == second {
		t.Fatal("a file still being written repeated its revision")
	}

	if _, err := wt.Add("file.txt"); err != nil {
		t.Fatal(err)
	}
	staged := revisionOf(t, service, "file.txt", AreaStaged)
	if revisionOf(t, service, "file.txt", AreaStaged) != staged {
		t.Fatal("a staged revision depends on the read")
	}
}

// The batched checkout converts index blobs exactly as the single-file
// command does, including end-of-line conversion.
func TestGitCheckoutBatchMatchesSingleFileConversion(t *testing.T) {
	_, _, service, root := reviewRepository(t, false)
	if err := os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt text eol=crlf\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := []string{"a.txt", "b c.txt", "dir/d.txt", "e.bin"}
	for i, name := range names {
		reviewWrite(t, root, name, strings.Repeat("line\n", i+1))
	}
	add := exec.Command("git", "-C", root, "add", "--all")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	state, err := service.readReviewState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer state.close()
	for _, name := range names {
		entry, err := state.indexEntry(name)
		if err != nil || entry == nil {
			t.Fatalf("index entry %s: %v", name, err)
		}
		batched, err := state.checkoutText(context.Background(), name, entry.Hash.String())
		if err != nil {
			t.Fatal(err)
		}
		single, err := gitCheckoutText(context.Background(), root, name, entry.Hash.String())
		if err != nil {
			t.Fatal(err)
		}
		if batched != single {
			t.Fatalf("%s: batch %q, single %q", name, batched, single)
		}
		if strings.HasSuffix(name, ".txt") && !strings.Contains(batched, "\r\n") {
			t.Fatalf("%s was not converted: %q", name, batched)
		}
	}
	if state.checkout == nil || state.checkout.failed != nil || state.checkout.cmd == nil {
		t.Fatalf("the batch process did not serve the reads: %+v", state.checkout)
	}
	if _, err := state.checkoutText(context.Background(), "a.txt", strings.Repeat("0", 40)); err == nil {
		t.Fatal("a missing object read succeeded")
	}
	// A missing object keeps the stream in step for the next file.
	entry, _ := state.indexEntry("a.txt")
	if text, err := state.checkoutText(context.Background(), "a.txt", entry.Hash.String()); err != nil || !strings.Contains(text, "\r\n") {
		t.Fatalf("read after a missing object: %q %v", text, err)
	}
}
