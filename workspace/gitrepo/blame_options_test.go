package gitrepo

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBlameOptionsHistory(t *testing.T) {
	root := gitLogFixture(t)
	const name = "zéro un.txt"
	ctx := t.Context()
	s := New(root)
	path := filepath.Join(root, name)
	base := writeGitLineHistoryFile(t, root, name, "words and numbers 1234\n", "original")
	const text = "words  and numbers 1234\n"
	tip := writeGitLineHistoryFile(t, root, name, text, "spaces")
	read := func(o BlameOptions) FileAnnotation {
		t.Helper()
		a, e := s.AnnotateFileWithOptions(ctx, path, text, o)
		gitActionOK(t, e)
		if len(a.Blame) != 1 {
			t.Fatal(a)
		}
		return a
	}
	a, e := s.AnnotateFile(ctx, path, text)
	gitActionOK(t, e)
	if !reflect.DeepEqual(a, read(BlameOptions{})) || a.Blame[0].Hash != tip {
		t.Fatal("default blame changed")
	}
	if read(BlameOptions{IgnoreWhitespace: true, DetectMoves: true, DetectCopies: true}).Blame[0].Hash != base {
		t.Fatal("spaces changed attribution")
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "skip revs"), []byte(tip+"\n"), 0644))
	gitLogRun(t, root, "config", "blame.ignoreRevsFile", "skip revs")
	if read(BlameOptions{}).Blame[0].Hash != base || read(BlameOptions{DisableIgnoreRevsFile: true}).Blame[0].Hash != tip {
		t.Fatal("ignoreRevsFile not respected")
	}
	gitLogRun(t, root, "config", "blame.ignoreRevsFile", "missing revs")
	if got := read(BlameOptions{}); !got.IgnoreRevsFileSkipped || got.Blame[0].Hash != tip {
		t.Fatal(got)
	}
}

func TestBlameOptionsFollowCopiedLines(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	const line = "thisUniqueCopiedLineContainsMoreThanFortyAlphanumericCharacters\n"
	source := writeGitLineHistoryFile(t, root, "source", line+"keep\n", "original")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "source"), []byte("keep\n"), 0644))
	gitLogRun(t, root, "add", "source")
	const dest = "other file"
	tip := writeGitLineHistoryFile(t, root, dest, "intro\n"+line, "moved")
	plain, e := s.AnnotateFile(ctx, filepath.Join(root, dest), "intro\n"+line)
	gitActionOK(t, e)
	copied, e := s.AnnotateFileWithOptions(ctx, filepath.Join(root, dest), "intro\n"+line, BlameOptions{DetectCopies: true})
	gitActionOK(t, e)
	if len(plain.Blame) != 2 || len(copied.Blame) != 2 || plain.Blame[1].Hash != tip || copied.Blame[1].Hash != source {
		t.Fatalf("plain: %+v copied: %+v", plain.Blame, copied.Blame)
	}
}
