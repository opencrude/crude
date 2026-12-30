package gitrepo

import (
	"strings"
	"testing"
)

func TestRevisionFileWorkingTreeFollowsRename(t *testing.T) {
	repo, _, service, root := reviewRepository(t, true)
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "mv", "file.txt", "new.txt")
	gitLogRun(t, root, "commit", "-m", "Rename file")
	reviewWrite(t, root, "new.txt", "edited on disk\n")
	in := RevisionFile{Base: head.Hash().String(), WorkingTree: true, Change: BranchChange{Path: "new.txt"}}
	c, err := service.CompareRevisionFile(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Historical || c.OriginalPath != "file.txt" || c.Path != "new.txt" || strings.TrimSpace(string(c.Before)) != "HEAD" || string(c.After) != "edited on disk\n" {
		t.Fatalf("wrong sides: %+v", c)
	}
	reviewWrite(t, root, "new.txt", "newer draft\n")
	next, err := service.CompareRevisionFile(t.Context(), in)
	if err != nil || c.Fingerprint == next.Fingerprint || string(next.After) != "newer draft\n" {
		t.Fatalf("stale working version: %+v %v", next, err)
	}
	invalid := in
	invalid.Target = in.Base
	if _, err := service.CompareRevisionFile(t.Context(), invalid); err == nil {
		t.Fatal("ambiguous comparison accepted")
	}
	invalid = in
	invalid.Change.Path = "../new.txt"
	if _, err := service.CompareRevisionFile(t.Context(), invalid); err == nil {
		t.Fatal("outside path accepted")
	}
	invalid = in
	invalid.WorkingTree = false
	if _, err := service.CompareRevisionFile(t.Context(), invalid); err == nil {
		t.Fatal("empty revision read the working tree")
	}
}

func TestWorkingRevisionHistoryAcrossRenamePages(t *testing.T) {
	root := gitLogFixture(t)
	reviewWrite(t, root, "part[1].txt", "first\n")
	gitLogRun(t, root, "add", ".")
	gitLogRun(t, root, "commit", "-m", "Created path")
	original := gitLogRun(t, root, "rev-parse", "HEAD")
	gitLogRun(t, root, "mv", "part[1].txt", "part[2].txt")
	gitLogRun(t, root, "commit", "-m", "Renamed path")
	gitLogRun(t, root, "mv", "part[2].txt", "new.txt")
	service := New(root)
	q := LogQuery{Path: "new.txt", Limit: 1, FollowFile: true}
	first, err := service.Log(t.Context(), q)
	if err != nil || len(first.Entries) != 1 || !first.HasMore || first.Entries[0].Subject != "Renamed path" {
		t.Fatalf("history: %+v %v", first, err)
	}
	q.Offset = first.NextOffset
	last, err := service.Log(t.Context(), q)
	if err != nil || len(last.Entries) != 1 || last.HasMore || last.Entries[0].Hash != original {
		t.Fatalf("older page: %+v %v", last, err)
	}
	reviewWrite(t, root, "new.txt", "disk, not the index\n")
	c, err := service.CompareRevisionFile(t.Context(), RevisionFile{Base: original, WorkingTree: true, Change: BranchChange{Path: q.Path}})
	if err != nil || c.OriginalPath != "part[1].txt" || string(c.After) != "disk, not the index\n" {
		t.Fatalf("staged and committed rename: %+v %v", c, err)
	}
}

func TestWorkingRevisionUsesCheckoutAndNeverStages(t *testing.T) {
	root := gitLogFixture(t)
	reviewWrite(t, root, ".gitattributes", "a.txt text eol=crlf\n")
	reviewWrite(t, root, "a.txt", "one\r\n")
	gitLogRun(t, root, "add", ".")
	gitLogRun(t, root, "commit", "-m", "first")
	rev := gitLogRun(t, root, "rev-parse", "HEAD")
	reviewWrite(t, root, "a.txt", "index\r\n")
	gitLogRun(t, root, "add", "a.txt")
	reviewWrite(t, root, "a.txt", "disk\r\n")
	service := New(root)
	c, err := service.CompareRevisionFile(t.Context(), RevisionFile{Base: rev, WorkingTree: true, Change: BranchChange{Path: "a.txt"}})
	if err != nil || !c.Historical || string(c.Before) != "one\r\n" || string(c.After) != "disk\r\n" {
		t.Fatalf("checkout comparison: %+v, %v", c, err)
	}
	if err := service.StageReviewed(t.Context(), c); err == nil {
		t.Fatal("historical comparison could change the index")
	}
	if got := gitLogRun(t, root, "show", ":a.txt"); got != "index" {
		t.Fatalf("index changed to %q", got)
	}
}

func TestWorkingRevisionUsesIntermediateRename(t *testing.T) {
	root := gitLogFixture(t)
	reviewWrite(t, root, "old name.txt", "original content\n")
	gitLogRun(t, root, "add", ".")
	gitLogRun(t, root, "commit", "-m", "Created path")
	original := gitLogRun(t, root, "rev-parse", "HEAD")
	gitLogRun(t, root, "mv", "old name.txt", "new.txt")
	gitLogRun(t, root, "commit", "-m", "Renamed path")
	reviewWrite(t, root, "new.txt", "completely different\n")
	gitLogRun(t, root, "commit", "-am", "Replace all lines")
	c, err := New(root).CompareRevisionFile(t.Context(), RevisionFile{Base: original, WorkingTree: true, Change: BranchChange{Path: "new.txt"}})
	if err != nil || c.OriginalPath != "old name.txt" || strings.TrimSpace(string(c.Before)) != "original content" || strings.TrimSpace(string(c.After)) != "completely different" {
		t.Fatalf("intermediate rename lost: %+v %v", c, err)
	}
}
