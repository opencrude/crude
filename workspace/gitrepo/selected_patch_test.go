package gitrepo

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"crude/internal/testgit"
)

func TestSelectedPatchAppliesToHead(t *testing.T) {
	root := gitLogFixture(t)
	run := func(args ...string) string { return gitLogRun(t, root, args...) }
	run("config", "core.autocrlf", "false")
	write := func(name, value string) { testgit.Write(t, filepath.Join(root, name), value) }
	for _, name := range []string{"staged", "both", "deleted", "old name", "skip", "no-eol", "windows"} {
		write(name, "first\r\nlast\r\n")
	}
	// Distinct contents pin the rename source even when another file is deleted.
	write("old name", "renamed\r\n")
	run("add", ".")
	run("commit", "-m", "base")
	run("mv", "old name", "new name")
	write("staged", "index\n")
	write("both", "index\n")
	run("add", "staged", "both")
	write("staged", "not selected\n")
	write("both", "index\ndisk\n")
	run("rm", "deleted")
	write("skip", "unselected")
	write("windows", "first\r\nnew\r\n")
	write("no-eol", "missing newline")
	write("new [a]", "no newline")
	write("raw.bin", "\x00\x01\xff\x02")
	index := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	s := New(root)
	rows := []Change{{Path: "staged", Area: AreaStaged}, {Path: "both", Area: AreaWorking}, {Path: "both", Area: AreaStaged}, {Path: "deleted", Area: AreaStaged}, {Path: "new name", Area: AreaStaged}, {Path: "windows", Area: AreaWorking}, {Path: "no-eol", Area: AreaWorking}, {Path: "raw.bin", Area: AreaUntracked}, {Path: "new [a]", Area: AreaUntracked}}
	patch, err := s.SelectedPatch(t.Context(), rows)
	if err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(index); err != nil || !bytes.Equal(before, after) {
		t.Fatal("export changed the index")
	}
	target := filepath.Join(t.TempDir(), "target")
	testgit.Must(t, "", "clone", "-q", root, target)
	cmd := exec.CommandContext(t.Context(), "git", "-C", target, "apply", "-")
	cmd.Stdin = bytes.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v %s\n%s", err, out, patch)
	}
	for name, want := range map[string]string{"staged": "index\n", "both": "index\ndisk\n", "new name": "renamed\r\n", "windows": "first\r\nnew\r\n", "no-eol": "missing newline", "new [a]": "no newline", "raw.bin": "\x00\x01\xff\x02", "skip": "first\r\nlast\r\n"} {
		testgit.AssertFile(t, filepath.Join(target, name), want)
	}
	for _, name := range []string{"old name", "deleted"} {
		if _, err := os.Stat(filepath.Join(target, name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
}

func TestCompareWorkingTreeReportsAndOpensEveryPath(t *testing.T) {
	root := gitLogFixture(t)
	run := func(args ...string) string { return gitLogRun(t, root, args...) }
	ctx := t.Context()
	run("config", "core.autocrlf", "false")
	for _, name := range []string{"tracked", "gone", "old"} {
		testgit.Write(t, filepath.Join(root, name), name+"\n")
	}
	run("add", ".")
	run("commit", "-m", "base")
	base := run("rev-parse", "HEAD")
	run("mv", "old", "moved")
	run("rm", "gone")
	testgit.Write(t, filepath.Join(root, "tracked"), "changed\n")
	testgit.Write(t, filepath.Join(root, "new"), "new\n")
	s := New(root)
	index := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.CompareWorkingTree(ctx, base)
	if err != nil || result.BaseHash != base || result.TargetHash != "" || len(result.Changes) != 4 {
		t.Fatalf("comparison: %+v %v", result, err)
	}
	for _, ch := range result.Changes {
		file, err := s.CompareRevisionFile(ctx, RevisionFile{Base: base, WorkingTree: true, Change: ch})
		if err != nil || !file.Historical {
			t.Fatalf("%+v: %v", ch, err)
		}
	}
	if after, err := os.ReadFile(index); err != nil || !bytes.Equal(before, after) {
		t.Fatal("comparison changed the index")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.CompareWorkingTree(cancelled, base); err == nil {
		t.Fatal("cancelled comparison succeeded")
	}
}

func TestSelectedPatchWorkingOnlyOmitsStagedContent(t *testing.T) {
	root := gitLogFixture(t)
	run := func(args ...string) string { return gitLogRun(t, root, args...) }
	run("config", "core.autocrlf", "false")
	name := "two.txt"
	write := func(text string) { testgit.Write(t, filepath.Join(root, name), text) }
	write("first\nmiddle\nlast\n")
	run("add", ".")
	run("commit", "-m", "base")
	write("FIRST\nmiddle\nlast\n")
	run("add", name)
	write("FIRST\nmiddle\nLAST\n")
	service := New(root)
	only := []Change{{Path: name, Area: AreaWorking}}
	patch, err := service.SelectedPatch(t.Context(), only)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(patch, []byte("FIRST")) || !bytes.Contains(patch, []byte("+LAST")) {
		t.Fatalf("staged bytes in working selection: %s", patch)
	}
	write("DIFFERENT\nmiddle\nlast\n")
	if _, err := service.SelectedPatch(t.Context(), only); err == nil {
		t.Fatal("overlapping edits included staged work")
	}
	for _, rows := range [][]Change{nil, {{Path: "../two.txt", Area: AreaWorking}}, {{Path: "*", Area: AreaWorking}}, {{Path: name, Area: AreaUntracked}}} {
		if _, err := service.SelectedPatch(t.Context(), rows); err == nil {
			t.Fatal("accepted an ambiguous selection")
		}
	}
}

func TestSelectedPatchConvertedCRLFAndIndexLock(t *testing.T) {
	root := gitLogFixture(t)
	run := func(args ...string) string { return gitLogRun(t, root, args...) }
	testgit.Write(t, filepath.Join(root, ".gitattributes"), "*.txt text eol=crlf\n")
	testgit.Write(t, filepath.Join(root, "demo.txt"), "old\r\n")
	run("add", ".")
	run("commit", "-m", "base")
	base := run("rev-parse", "HEAD")
	testgit.Write(t, filepath.Join(root, "demo.txt"), "new\r\n")
	testgit.Write(t, filepath.Join(root, ".git", "index.lock"), "other owner")
	s := New(root)
	patch, err := s.SelectedPatch(t.Context(), []Change{{Path: "demo.txt", Area: AreaWorking}})
	if err != nil {
		t.Fatal(err)
	}
	if diff, err := s.CompareWorkingTree(t.Context(), base); err != nil || len(diff.Changes) != 1 {
		t.Fatalf("read with index lock: %+v %v", diff, err)
	}
	testgit.AssertFile(t, filepath.Join(root, ".git", "index.lock"), "other owner")
	target := filepath.Join(t.TempDir(), "target")
	testgit.Must(t, "", "clone", "-q", root, target)
	cmd := exec.CommandContext(t.Context(), "git", "-C", target, "apply", "-")
	cmd.Stdin = bytes.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v %s", err, out)
	}
	testgit.AssertFile(t, filepath.Join(target, "demo.txt"), "new\r\n")
}
