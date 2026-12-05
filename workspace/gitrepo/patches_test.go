package gitrepo

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"crude/internal/testgit"

	"crude/workspace/localhistory"
)

func TestGitNativePatchExportsAreasAndRestoresExactPreimages(t *testing.T) {
	root, service := nativeGitFixture(t)
	name := "file with space.txt"
	path := filepath.Join(root, name)
	testgit.Write(t, path, "first\nstaged\nlast\n")
	testgit.Must(t, root, "add", "--", name)
	testgit.Write(t, path, "first\nworking\nlast\n")
	testgit.Write(t, filepath.Join(root, "untracked.txt"), "do not include\n")
	staged, err := service.ExportPatch(t.Context(), AreaStaged)
	if err != nil || !bytes.Contains(staged, []byte("-old\n+staged\n")) || bytes.Contains(staged, []byte("working")) {
		t.Fatalf("staged patch = %q, %v", staged, err)
	}
	working, err := service.ExportPatch(t.Context(), AreaWorking)
	if err != nil || !bytes.Contains(working, []byte("-staged\n+working\n")) || bytes.Contains(working, []byte("untracked")) {
		t.Fatalf("working patch = %q, %v", working, err)
	}
	testgit.Write(t, path, "first\nstaged\nlast\n")
	if err := service.CheckPatch(t.Context(), working); err != nil {
		t.Fatal(err)
	}
	testgit.AssertFile(t, path, "first\nstaged\nlast\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	testgit.Write(t, path, "first\nchanged after check\nlast\n")
	if id, err := ApplyPatch(t.Context(), service, store, nil, working); err == nil || id != "" {
		t.Fatalf("stale patch = %q, %v", id, err)
	}
	testgit.AssertFile(t, path, "first\nchanged after check\nlast\n")
	testgit.Write(t, path, "first\nstaged\nlast\n")
	id, err := ApplyPatch(t.Context(), service, store, nil, working)
	if err != nil || id == "" {
		t.Fatalf("apply = %q, %v", id, err)
	}
	testgit.AssertFile(t, path, "first\nworking\nlast\n")
	nowStaged, err := service.ExportPatch(t.Context(), AreaStaged)
	if err != nil || !bytes.Equal(staged, nowStaged) {
		t.Fatalf("index changed: %q, %v", nowStaged, err)
	}
	manifest, err := store.LoadManifest(id)
	if err != nil || !slices.Equal(manifest.ScopePaths, []string{name}) || len(manifest.Entries) != 1 {
		t.Fatalf("safety scope = %+v, %v", manifest, err)
	}
	plan, err := store.PlanRestorePaths(t.Context(), id, localhistory.SnapshotOptions{}, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyRestore(t.Context(), plan.ID, []string{name}); err != nil {
		t.Fatal(err)
	}
	testgit.AssertFile(t, path, "first\nstaged\nlast\n")
	testgit.AssertFile(t, filepath.Join(root, "untracked.txt"), "do not include\n")
}

func TestGitNativePatchRejectsOutOfScopeAndDestructiveChanges(t *testing.T) {
	root, service := nativeGitFixture(t)
	outsideRoot := t.TempDir()
	outside := filepath.Join(outsideRoot, "sentinel")
	testgit.Write(t, outside, "old\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	checks := map[string]string{
		"outside": "--- a/../sentinel\n+++ b/../sentinel\n@@ -1 +1 @@\n-old\n+new\n",
		"admin":   "--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-[core]\n+[other]\n",
		"delete":  "--- a/file with space.txt\t\n+++ /dev/null\n@@ -1,3 +0,0 @@\n-first\n-old\n-last\n",
		"mode":    "diff --git a/file with space.txt b/file with space.txt\nold mode 100644\nnew mode 100755\n",
	}
	if err := os.Symlink(outsideRoot, filepath.Join(root, "link")); err == nil {
		checks["symlink parent"] = "--- a/link/sentinel\n+++ b/link/sentinel\n@@ -1 +1 @@\n-old\n+new\n"
	}
	for name, text := range checks {
		t.Run(name, func(t *testing.T) {
			patch := []byte(text)
			if err := service.CheckPatch(t.Context(), patch); err == nil {
				t.Fatal("unsafe patch checked successfully")
			}
			if _, err := ApplyPatch(t.Context(), service, store, nil, patch); err == nil {
				t.Fatal("unsafe patch applied")
			}
		})
	}
	testgit.AssertFile(t, outside, "old\n")
	testgit.AssertFile(t, filepath.Join(root, "file with space.txt"), "first\nold\nlast\n")
}

func TestGitNativePatchAppliesBinaryDiffNotExternalDiff(t *testing.T) {
	root, service := nativeGitFixture(t)
	path := filepath.Join(root, "blob.bin")
	testgit.Write(t, path, "binary\x00before\xff")
	testgit.Must(t, root, "add", "--", "blob.bin")
	testgit.Must(t, root, "commit", "-m", "binary")
	testgit.Must(t, root, "config", "diff.external", "must-never-run")
	testgit.Write(t, path, "binary\x00after\xff")
	patch, err := service.ExportPatch(t.Context(), AreaWorking)
	if err != nil || !bytes.Contains(patch, []byte("GIT binary patch")) {
		t.Fatalf("binary patch = %q, %v", patch, err)
	}
	testgit.Write(t, path, "binary\x00before\xff")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := ApplyPatch(t.Context(), service, store, nil, patch); err != nil {
		t.Fatal(err)
	}
	testgit.AssertFile(t, path, "binary\x00after\xff")
}
