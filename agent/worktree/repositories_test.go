package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func reviewed(t *testing.T, s *Service, id string, replace ...string) PlanDelta {
	t.Helper()
	plan, err := s.Resolve(t.Context(), id, nil, replace)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func changedPaths(plan PlanDelta) []string {
	var paths []string
	for _, change := range plan.Changes {
		paths = append(paths, change.Path)
	}
	return paths
}

// Symbolic links are ordinary in repositories and in build output. One of them
// used to refuse the worktree or its review.
func TestWorktreeOfARepositoryWithLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a special right on Windows")
	}
	root, _, s := fixture(t)
	put(t, root, "manuals/real.md", []byte("text\n"))
	for link, target := range map[string]string{"latest": "a.txt", "manual": "manuals", "broken": "not/here", "outside": "/etc"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	gitTest(t, root, "add", ".")
	gitTest(t, root, "commit", "-qm", "links")
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	for link, want := range map[string]string{"latest": "a.txt", "manual": "manuals", "broken": "not/here", "outside": "/etc"} {
		if target, err := os.Readlink(filepath.Join(c.Root, link)); err != nil || target != want {
			t.Fatalf("%s points to %q, %v", link, target, err)
		}
	}
	if status := gitTest(t, c.Root, "status", "--porcelain"); status != "" {
		t.Fatalf("a new worktree is not clean:\n%s", status)
	}

	// The build leaves links in an ignored folder; the agent changes a file
	// and one link.
	put(t, c.Root, ".git-info-is-elsewhere", nil)
	put(t, c.Root, "secret", []byte("x"))
	if err := os.Remove(filepath.Join(c.Root, "secret")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(c.Root, "secret")); err != nil {
		t.Fatal(err)
	}
	put(t, c.Root, "a.txt", []byte("changed\n"))
	if err := os.Remove(filepath.Join(c.Root, "latest")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("manuals/real.md", filepath.Join(c.Root, "latest")); err != nil {
		t.Fatal(err)
	}
	plan := reviewed(t, s, c.ID)
	if got := changedPaths(plan); !slices.Equal(got, []string{".git-info-is-elsewhere", "a.txt"}) || !slices.Equal(plan.Links, []string{"latest"}) {
		t.Fatalf("changes %q, links %q", got, plan.Links)
	}
	if err := s.ValidateDestination(t.Context(), plan, nil); err != nil {
		t.Fatal(err)
	}
	discard, err := s.ReviewDiscard(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Unpin(c.ID, testOwner); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(t.Context(), c.ID, testOwner, CleanupOptions{Discard: true, Digest: discard.DiscardDigest}); err != nil {
		t.Fatal(err)
	}
	if archived, err := s.Inspect(c.ID); err != nil || string(archived.ArchivedResult["latest"].Data) != "manuals/real.md" {
		t.Fatalf("the archive lost the changed link: %v", err)
	}
}

func TestWorktreeOfARepositoryWithASubmodule(t *testing.T) {
	root, _, s := fixture(t)
	other, _, _ := fixture(t)
	gitTest(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", other, "vendor/lib")
	gitTest(t, root, "commit", "-qm", "submodule")
	put(t, root, "vendor/lib/a.txt", []byte("changed in the submodule\n"))
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	put(t, c.Root, "a.txt", []byte("changed\n"))
	if got := changedPaths(reviewed(t, s, c.ID)); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("changes %q", got)
	}
	discard, err := s.ReviewDiscard(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Unpin(c.ID, testOwner); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(t.Context(), c.ID, testOwner, CleanupOptions{Discard: true, Digest: discard.DiscardDigest}); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(root, "vendor/lib/a.txt")); err != nil || string(text) != "changed in the submodule\n" {
		t.Fatalf("the project's submodule changed: %q %v", text, err)
	}
}

// Two sides changed the same lines. The review names every such file at once,
// and the agent that merged them can say so.
func TestConflictsAreListedAndCanBeResolved(t *testing.T) {
	root, _, s := fixture(t)
	put(t, root, "b.txt", []byte("one\n"))
	put(t, root, "same.txt", []byte("one\n"))
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	for name, texts := range map[string][2]string{"a.txt": {"mine\n", "theirs\n"}, "b.txt": {"mine\n", "theirs\n"}, "same.txt": {"equal\n", "equal\n"}, "binary": {"\x00mine", "\x00\x01\x02"}} {
		put(t, c.Root, name, []byte(texts[0]))
		put(t, root, name, []byte(texts[1]))
	}
	_, err = s.Resolve(t.Context(), c.ID, nil, nil)
	conflict, ok := errors.AsType[*Conflict](err)
	if !ok || !slices.Equal(conflict.Paths, []string{"a.txt", "b.txt"}) || !strings.Contains(err.Error(), "replace") {
		t.Fatalf("conflicts: %v", err)
	}
	put(t, c.Root, "a.txt", []byte("theirs\nmine\n"))
	put(t, c.Root, "b.txt", []byte("theirs\n")) // the project's version is right
	if _, err = s.Resolve(t.Context(), c.ID, nil, nil); err == nil || strings.Contains(err.Error(), "b.txt") {
		t.Fatalf("a file that is now equal is still a conflict: %v", err)
	}
	plan := reviewed(t, s, c.ID, "a.txt")
	if got := changedPaths(plan); !slices.Equal(got, []string{"a.txt", "binary"}) || string(plan.Changes[0].After.Data) != "theirs\nmine\n" || string(plan.Changes[0].Before.Data) != "theirs\n" {
		t.Fatalf("plan %+v", plan)
	}
	if err := s.ValidateDestination(t.Context(), plan, nil); err != nil {
		t.Fatal(err)
	}
	// The project changes again after the review: nothing is replaced blindly.
	put(t, root, "a.txt", []byte("newest\n"))
	if err := s.ValidateDestination(t.Context(), plan, nil); err == nil {
		t.Fatal("a newer change of the project would be lost")
	}
}

// No person can merge a generated file. The review keeps the project version and says
// that the generator must run again.
func TestGeneratedFilesAreNoConflict(t *testing.T) {
	root, _, s := fixture(t)
	const note = "// Code generated by tool; DO NOT EDIT.\n\n"
	put(t, root, "old_gen.go", []byte(note+"const Sum = 1\n"))
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old_gen.go", "new_gen.go"} {
		put(t, c.Root, name, []byte(note+"const Sum = 2\n"))
		put(t, root, name, []byte(note+"const Sum = 3\n"))
	}
	plan := reviewed(t, s, c.ID)
	if want := []string{"new_gen.go", "old_gen.go"}; len(plan.Changes) != 0 || !slices.Equal(plan.Regenerate, want) {
		t.Fatalf("plan %+v", plan)
	}
	// A file that a person wrote again is a conflict.
	put(t, root, "old_gen.go", []byte("const Sum = 4\n"))
	if _, err := s.Resolve(t.Context(), c.ID, nil, nil); err == nil || !strings.Contains(err.Error(), "old_gen.go") {
		t.Fatalf("a hand-written file is replaced: %v", err)
	}
}

func TestGeneratedReviewDoesNotSkipHandwrittenExamples(t *testing.T) {
	root, _, s := fixture(t)
	const literal = `const doc = "// Code generated by tool; DO NOT EDIT."`
	const header = "// Code generated by tool; DO NOT EDIT.\n"
	put(t, root, "example", []byte(literal+"\nA\nB\nC\n"))
	put(t, root, "generated", []byte(header+"A\nB\nC\n"))
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	for name, prefix := range map[string]string{"example": literal + "\n", "generated": header} {
		put(t, c.Root, name, []byte(prefix+"first\nB\nC\n"))
		put(t, root, name, []byte(prefix+"A\nB\nlast\n"))
	}
	plan := reviewed(t, s, c.ID)
	if !slices.Equal(plan.Regenerate, []string{"generated"}) || !slices.Equal(changedPaths(plan), []string{"example"}) || string(plan.Changes[0].After.Data) != literal+"\nfirst\nB\nlast\n" {
		t.Fatal("wrong generated write set", plan)
	}
}

// Build output does not keep a finished worktree on the disk.
func TestCleanupAfterABuild(t *testing.T) {
	root, _, s := fixture(t)
	put(t, root, ".gitignore", []byte("build/\n"))
	gitTest(t, root, "add", ".")
	gitTest(t, root, "commit", "-qm", "ignore")
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	put(t, c.Root, "a.txt", []byte("changed\n"))
	put(t, c.Root, "build/library.so", make([]byte, 40<<20)) // above the limit of a saved file
	put(t, c.Root, "build/notes.txt", []byte("small"))
	plan := reviewed(t, s, c.ID)
	put(t, root, "a.txt", []byte("changed\n"))
	if err := s.RecordIntegration(t.Context(), plan, Receipt{PlanDigest: plan.Digest, OperationID: "op", SafetySnapshotID: "safety"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Unpin(c.ID, testOwner); err != nil {
		t.Fatal(err)
	}
	if err := s.Cleanup(t.Context(), c.ID, testOwner); err != nil {
		t.Fatal("applied work with build output cannot be removed: ", err)
	}
	if _, err := os.Stat(c.Root); !os.IsNotExist(err) {
		t.Fatal("the worktree is still there")
	}
	archived, err := s.Inspect(c.ID)
	if _, large := archived.ArchivedResult["build/library.so"]; err != nil || large || string(archived.ArchivedResult["build/notes.txt"].Data) != "small" {
		t.Fatalf("archive has the library: %v, %v", large, err)
	}
}
