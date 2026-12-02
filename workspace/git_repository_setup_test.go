package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestGitSetupRefusesExistingDestinationAndCleansFailedClone(t *testing.T) {
	root := t.TempDir()
	w := &Workspace{RootPath: root}
	source := gitLogFixture(t)
	gitLogCommit(t, source, "A", "2024-01-01", "initial", "file")
	if err := os.Mkdir(filepath.Join(root, "existing"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, in := range []GitRepositorySetup{
		{Clone: true, Directory: "existing", Source: source},
		{Clone: true, Directory: "../outside", Source: source},
		{Clone: true, Directory: "missing-source", Source: filepath.Join(root, "not-here")},
		{Clone: true, Directory: "invalid"},
		{Directory: ".git/data"},
	} {
		if _, err := w.CreateGitRepository(t.Context(), in); err == nil {
			t.Fatalf("accepted unsafe or unavailable destination: %+v", in)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.CreateGitRepository(ctx, GitRepositorySetup{Clone: true, Source: source, Directory: "cancelled"}); err == nil {
		t.Fatal("cancelled clone succeeded")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "existing" {
		t.Fatalf("failed requests left files: %+v, %v", entries, err)
	}
	if _, err := w.CreateGitRepository(t.Context(), GitRepositorySetup{Directory: "existing"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.CreateGitRepository(t.Context(), GitRepositorySetup{Directory: "existing"}); err == nil {
		t.Fatal("reinitialized an existing checkout")
	}
}

func TestGitClonePublishesWorkingRecursiveSubmodules(t *testing.T) {
	parent := gitLogFixture(t)
	child := gitLogFixture(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "fixture.gitconfig"))
	// Only this fixture opts in to fetching another fixture from disk.
	gitLogRun(t, parent, "config", "--global", "protocol.file.allow", "always")
	want := gitLogCommit(t, child, "A", "2024-01-01", "child data", "contents")
	gitLogRun(t, parent, "submodule", "add", "--", child, "nested")
	gitLogRun(t, parent, "commit", "-m", "Add submodule")
	w := &Workspace{RootPath: t.TempDir()}
	copy, err := w.CreateGitRepository(t.Context(), GitRepositorySetup{Clone: true, Directory: "copy", Source: parent, Depth: 1, Submodules: true})
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(copy, "nested")
	if got := gitLogRun(t, nested, "rev-parse", "HEAD"); got != want {
		t.Fatalf("nested HEAD %s, want %s", got, want)
	}
	if got := gitLogRun(t, nested, "status", "--short"); got != "" {
		t.Fatalf("relocated nested checkout not clean: %s", got)
	}
	if data, err := os.ReadFile(filepath.Join(nested, "contents")); err != nil || string(data) != "child data\n" {
		t.Fatalf("nested file %q: %v", data, err)
	}
}
