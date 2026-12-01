package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"crude/workspace/document"
	"crude/workspace/localhistory"
)

func TestGitNativePatchExportsAreasAndRestoresExactPreimages(t *testing.T) {
	root, service := nativeGitFixture(t)
	name := "file with space.txt"
	path := filepath.Join(root, name)
	writeFile(t, path, "first\nstaged\nlast\n")
	gitMust(t, root, "add", "--", name)
	writeFile(t, path, "first\nworking\nlast\n")
	writeFile(t, filepath.Join(root, "untracked.txt"), "do not include\n")
	staged, err := service.ExportPatch(t.Context(), GitAreaStaged)
	if err != nil || !bytes.Contains(staged, []byte("-old\n+staged\n")) || bytes.Contains(staged, []byte("working")) {
		t.Fatalf("staged patch = %q, %v", staged, err)
	}
	working, err := service.ExportPatch(t.Context(), GitAreaWorking)
	if err != nil || !bytes.Contains(working, []byte("-staged\n+working\n")) || bytes.Contains(working, []byte("untracked")) {
		t.Fatalf("working patch = %q, %v", working, err)
	}
	writeFile(t, path, "first\nstaged\nlast\n")
	if err := service.CheckPatch(t.Context(), working); err != nil {
		t.Fatal(err)
	}
	assertNativeGitFile(t, path, "first\nstaged\nlast\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	writeFile(t, path, "first\nchanged after check\nlast\n")
	if id, err := ApplyGitPatchAt(t.Context(), service, store, nil, working); err == nil || id != "" {
		t.Fatalf("stale patch = %q, %v", id, err)
	}
	assertNativeGitFile(t, path, "first\nchanged after check\nlast\n")
	writeFile(t, path, "first\nstaged\nlast\n")
	id, err := ApplyGitPatchAt(t.Context(), service, store, nil, working)
	if err != nil || id == "" {
		t.Fatalf("apply = %q, %v", id, err)
	}
	assertNativeGitFile(t, path, "first\nworking\nlast\n")
	nowStaged, err := service.ExportPatch(t.Context(), GitAreaStaged)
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
	assertNativeGitFile(t, path, "first\nstaged\nlast\n")
	assertNativeGitFile(t, filepath.Join(root, "untracked.txt"), "do not include\n")
}

func TestGitNativePatchRejectsOutOfScopeAndDestructiveChanges(t *testing.T) {
	root, service := nativeGitFixture(t)
	outsideRoot := t.TempDir()
	outside := filepath.Join(outsideRoot, "sentinel")
	writeFile(t, outside, "old\n")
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
			if _, err := ApplyGitPatchAt(t.Context(), service, store, nil, patch); err == nil {
				t.Fatal("unsafe patch applied")
			}
		})
	}
	assertNativeGitFile(t, outside, "old\n")
	assertNativeGitFile(t, filepath.Join(root, "file with space.txt"), "first\nold\nlast\n")
}

func TestGitNativePatchPreservesAcceptedUnsavedText(t *testing.T) {
	root, service := nativeGitFixture(t)
	name := "file with space.txt"
	path := filepath.Join(root, name)
	writeFile(t, path, "first\nnew\nlast\n")
	patch, err := service.ExportPatch(t.Context(), GitAreaWorking)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "first\nold\nlast\n")
	saves, lsp := NewDocumentSaveService(), NewLSPManager(nil)
	documents := NewDocumentService(root, saves, lsp)
	t.Cleanup(func() { documents.Close(); lsp.Close(); saves.Close() })
	owner := document.Owner{ClientID: "reader", Epoch: 1}
	snap, err := documents.Open(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	edit := documentEdit(t, documents, owner, snap.ID, "unsaved", snap.Revision, 0, 0, "unsaved\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if id, err := ApplyGitPatchAt(t.Context(), service, store, documents, patch); err == nil || id != "" {
		t.Fatalf("apply with accepted unsaved text = %q, %v", id, err)
	}
	documentText(t, documents, snap.ID, "unsaved\nfirst\nold\nlast\n")
	assertNativeGitFile(t, path, "first\nold\nlast\n")
	if _, err := documents.Undo(owner, snap.ID, "undo", edit.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyGitPatchAt(t.Context(), service, store, documents, patch); err != nil {
		t.Fatal(err)
	}
	documentText(t, documents, snap.ID, "first\nnew\nlast\n")
}

func TestGitNativePatchAppliesBinaryDiffNotExternalDiff(t *testing.T) {
	root, service := nativeGitFixture(t)
	path := filepath.Join(root, "blob.bin")
	writeFile(t, path, "binary\x00before\xff")
	gitMust(t, root, "add", "--", "blob.bin")
	gitMust(t, root, "commit", "-m", "binary")
	gitMust(t, root, "config", "diff.external", "must-never-run")
	writeFile(t, path, "binary\x00after\xff")
	patch, err := service.ExportPatch(t.Context(), GitAreaWorking)
	if err != nil || !bytes.Contains(patch, []byte("GIT binary patch")) {
		t.Fatalf("binary patch = %q, %v", patch, err)
	}
	writeFile(t, path, "binary\x00before\xff")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := ApplyGitPatchAt(t.Context(), service, store, nil, patch); err != nil {
		t.Fatal(err)
	}
	assertNativeGitFile(t, path, "binary\x00after\xff")
}
