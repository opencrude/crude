package gitrepo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPagedRevisionDirectory(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	const folder = "資料 xyz"
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitLogRun(t, root, "config", "core.autocrlf", "false")
	gitActionOK(t, os.Mkdir(filepath.Join(root, folder), 0755))
	for i := range 517 {
		gitActionOK(t, os.WriteFile(filepath.Join(root, folder, fmt.Sprintf("%04d.txt", i)), []byte("abc\n"), 0644))
	}
	gitLogRun(t, root, "add", folder)
	gitLogRun(t, root, "update-index", "--add", "--cacheinfo", "160000,"+base+",nested repo")
	gitLogRun(t, root, "commit", "-m", "tree")
	id := gitLogRun(t, root, "rev-parse", "HEAD")
	s := New(root)
	req := RevisionDirectory{Commit: id, Limit: 3}
	p, e := s.ListRevisionDirectory(ctx, req)
	gitActionOK(t, e)
	if len(p.Entries) != 3 || !p.Entries[1].Submodule || p.Entries[1].Object != base || !p.Entries[2].Directory {
		t.Fatalf("root: %+v", p)
	}
	req.Path = folder
	req.Limit = 100
	count := 0
	for {
		p, e = s.ListRevisionDirectory(ctx, req)
		gitActionOK(t, e)
		for _, entry := range p.Entries {
			if entry.Size != 4 || entry.Name != fmt.Sprintf("%04d.txt", count) || entry.Mode != 0100644 {
				t.Fatal(entry)
			}
			count++
		}
		if p.Next == 0 {
			break
		}
		if p.Next != count {
			t.Fatal(p.Next)
		}
		req.Offset = p.Next
	}
	if count != 517 {
		t.Fatal(count)
	}
	file, e := s.CompareRevisionFile(ctx, RevisionFile{Base: base, Target: id, Change: BranchChange{Path: folder + "/0000.txt", Code: "A"}})
	gitActionOK(t, e)
	if string(file.After) != "abc\n" {
		t.Fatal(file)
	}
	req.Path = "../"
	if _, e = s.ListRevisionDirectory(ctx, req); !errors.Is(e, ErrRevisionDirectory) {
		t.Fatal(e)
	}
}
