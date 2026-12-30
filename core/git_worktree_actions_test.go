package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/gitrepo"
	"crude/workspace/livedoc"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/workspace"
	"crude/workspace/localhistory"
)

func TestGitWorktreeAndPatchService(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is required")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	coreGit(t, base, "init", "-b", "main", root)
	file := filepath.Join(root, "file.txt")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	assert := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v; want %q", path, b, err, want)
		}
	}
	write(file, "before\n")
	coreGit(t, root, "add", "file.txt")
	coreGit(t, root, "commit", "-m", "initial")
	store, err := localhistory.Open(filepath.Join(base, "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	documents := livedoc.New(root, nil, nil)
	t.Cleanup(documents.Close)
	ws := &workspace.Workspace{RootPath: root, Git: gitrepo.New(root), LiveDocuments: documents}
	a := &actor{ws: ws}
	call := func(method string, in, out any, wantError string) {
		t.Helper()
		b, err := testPayload(in)
		if err != nil {
			t.Fatal(err)
		}
		run, ok := a.prepareService(coreprotocol.Request{ID: method, Method: method, Payload: b})
		if !ok {
			t.Fatalf("%s is not routed", method)
		}
		res := run(t.Context())
		if wantError != "" {
			if res.Error == nil || !strings.Contains(res.Error.Message, wantError) {
				t.Fatalf("%s: expected %q, received %v", method, wantError, res.Error)
			}
			return
		}
		if res.Error != nil {
			t.Fatalf("%s: %v", method, res.Error)
		}
		if out != nil {
			if err := testDecode(res.Payload, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, method := range []string{coreprotocol.GitCreateWorktree, coreprotocol.GitExportPatch, coreprotocol.GitApplyPatch} {
		if !serviceMutation(method) {
			t.Fatalf("%s is not journaled as a mutation", method)
		}
	}
	write(file, "after\n")
	patch := "changes.patch"
	export := coreprotocol.GitExportPatchRequest{RepositoryRoot: root, Path: patch, Area: gitrepo.AreaWorking}
	call(coreprotocol.GitExportPatch, export, nil, "")
	patchPath := filepath.Join(root, patch)
	payload, err := os.ReadFile(patchPath)
	if err != nil || !strings.Contains(string(payload), "+after\n") {
		t.Fatalf("patch = %q, %v", payload, err)
	}
	call(coreprotocol.GitExportPatch, export, nil, "does not exist")
	assert(patchPath, string(payload))
	chosen := filepath.Join(root, "chosen.patch")
	call(coreprotocol.GitExportPatch, coreprotocol.GitExportPatchRequest{RepositoryRoot: root, Path: "chosen.patch", Changes: []gitrepo.Change{{Path: "file.txt", Area: gitrepo.AreaWorking}}}, nil, "")
	if data, err := os.ReadFile(chosen); err != nil || !strings.Contains(string(data), "+after\n") {
		t.Fatalf("patch of one file = %q, %v", data, err)
	}
	if err := os.Remove(chosen); err != nil {
		t.Fatal(err)
	}

	write(file, "before\n")
	var checked coreprotocol.GitCheckPatchResult
	call(coreprotocol.GitCheckPatch, coreprotocol.GitCheckPatchRequest{RepositoryRoot: root, Path: patch}, &checked, "")
	assert(file, "before\n")
	apply := coreprotocol.GitApplyPatchRequest{RepositoryRoot: root, Path: patch, Digest: checked.Digest}
	call(coreprotocol.GitApplyPatch, apply, nil, "Local History")
	assert(file, "before\n")
	ws.LocalHistory = store
	write(patchPath, strings.Replace(string(payload), "+after\n", "+other\n", 1))
	call(coreprotocol.GitApplyPatch, apply, nil, "patch changed")
	assert(file, "before\n")
	write(patchPath, string(payload))
	var result coreprotocol.GitApplyPatchResult
	call(coreprotocol.GitApplyPatch, apply, &result, "")
	assert(file, "after\n")
	coreGit(t, root, "diff", "--cached", "--quiet")
	if m, err := store.LoadManifest(result.SafetyID); err != nil || len(m.ScopePaths) != 1 || m.ScopePaths[0] != "file.txt" {
		t.Fatalf("safety snapshot = %+v, %v", m, err)
	}
	write(file, "before\n")
	clip := coreprotocol.GitCheckPatchRequest{RepositoryRoot: root, Text: string(payload)}
	call(coreprotocol.GitCheckPatch, clip, &checked, "")
	assert(file, "before\n")
	if len(checked.Paths) != 1 || checked.Paths[0] != "file.txt" {
		t.Fatal("clipboard check did not name the affected file")
	}
	apply.Path, apply.Text, apply.Digest = "", strings.Replace(clip.Text, "+after\n", "+other\n", 1), checked.Digest
	call(coreprotocol.GitApplyPatch, apply, nil, "patch changed")
	assert(file, "before\n")
	apply.Text = clip.Text
	call(coreprotocol.GitApplyPatch, apply, &result, "")
	assert(file, "after\n")
	coreGit(t, root, "diff", "--cached", "--quiet")

	var created coreprotocol.GitCreateWorktreeResult
	create := coreprotocol.GitCreateWorktreeRequest{RepositoryRoot: root, Branch: "another", Path: "../outside"}
	call(coreprotocol.GitCreateWorktree, create, nil, "relative to the workspace")
	create.Path = "linked"
	call(coreprotocol.GitCreateWorktree, create, &created, "")
	assert(filepath.Join(root, "linked", "file.txt"), "before\n")
	var listed coreprotocol.GitListWorktreesResult
	call(coreprotocol.GitListWorktrees, coreprotocol.GitListWorktreesRequest{RepositoryRoot: root}, &listed, "")
	if len(listed.Worktrees) != 2 || created.Worktree.Branch != "another" || listed.Worktrees[1].Path != created.Worktree.Path {
		t.Fatalf("registered worktrees: %+v; created %+v", listed.Worktrees, created.Worktree)
	}
}

func TestGitWorkspacePathRejectsUnsafeTargets(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", ".", "../outside", "sub/../inside", "sub//path", "C:/outside", "dir\\inside", "dir/\ninside", ".GiT/config", buildinfo.DataDir() + "/key", "missing/parent.patch"} {
		if got, err := gitWorkspacePath(root, name, true); err == nil {
			t.Errorf("unexpected writable path %q for %q", got, name)
		}
	}
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if path, err := gitWorkspacePath(root, "link/changes.patch", true); err == nil {
		t.Fatalf("accepted symlink path %q", path)
	}
}
