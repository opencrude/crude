package remote

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/internal/testgit"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// A real attached shell selects a nested repository. Every request must use
// that selection, including the guarded write and its workspace safety copy.
func TestGitChangeServicesOnConnectedShell(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	repo := filepath.Join(root, "selected")
	bare := filepath.Join(t.TempDir(), "target.git")
	testgit.Must(t, "", "init", "--bare", bare)
	testgit.Must(t, "", "init", "-b", "main", repo)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("config", "user.name", "Tester")
	run("config", "user.email", "test@example.test")
	run("config", "core.autocrlf", "false")
	write := func(name, value string) { testgit.Write(t, filepath.Join(repo, name), value) }
	write("line", "x=1 y=1\n")
	run("add", ".")
	run("commit", "-m", "base")
	base := run("rev-parse", "HEAD")
	run("branch", "other")
	run("remote", "add", "origin", bare)
	run("tag", "-a", "v1", "-m", "reviewed")
	run("push", "origin", "refs/tags/v1", "HEAD:refs/heads/v1")
	write("line", "x=2 y=1\n")
	write("untracked", "\x00bytes\x01")
	w, ctx := attachGitFixture(t, root)
	selected := w.GitRepository(repo)
	changes := selected.(shellport.GitChangeReview)
	compare, err := changes.CompareWorkingTree(ctx, base)
	if err != nil || len(compare.Changes) != 2 || compare.BaseHash != base || compare.TargetHash != "" {
		t.Fatalf("compare: %+v %v", compare, err)
	}
	for _, row := range compare.Changes {
		file, err := selected.(shellport.GitRevisionFiles).CompareRevisionFile(ctx, gitrepo.RevisionFile{Base: base, Change: row, WorkingTree: true})
		if err != nil || !file.Historical || !file.AfterPresent {
			t.Fatalf("row: %+v, %v", row, err)
		}
	}
	patch, err := changes.SelectedPatch(ctx, []gitrepo.Change{{Path: "untracked", Area: gitrepo.AreaUntracked}})
	if err != nil || !bytes.Contains(patch, []byte("GIT binary patch")) || bytes.Contains(patch, []byte("a/line")) {
		t.Fatalf("patch %q: %v", patch, err)
	}
	tags := selected.(shellport.GitRemoteTags)
	review, err := tags.PreviewRemoteTagDelete(ctx, "origin", "v1")
	if err != nil || review.Hash != run("rev-parse", "refs/tags/v1") {
		t.Fatalf("tag preview: %+v %v", review, err)
	}
	if err := tags.DeleteRemoteTag(ctx, review); err != nil {
		t.Fatal(err)
	}
	if got := run("ls-remote", "--refs", "origin", "refs/tags/v1", "refs/heads/v1"); got != base+"\trefs/heads/v1" {
		t.Fatal(got)
	}
	if err := tags.DeleteRemoteTag(ctx, review); err == nil || !strings.Contains(err.Error(), "review the remote tags again") {
		t.Fatalf("missing remote tag: %v", err)
	}
	run("commit", "-am", "main")
	run("switch", "other")
	write("line", "x=1 y=2\n")
	run("commit", "-am", "other")
	if testgit.Run(t, repo, "merge", "main") == nil {
		t.Fatal("expected conflict")
	}
	plan, err := w.PreviewSimpleConflictsAt(ctx, repo)
	if err != nil || len(plan.Files) != 1 || plan.Files[0].Status != "resolved" || plan.Files[0].SafetyID != "" || run("ls-files", "-u") == "" {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	result, err := w.ApplySimpleConflictsAt(ctx, repo, plan)
	if err != nil || len(result.Files) != 1 || result.Files[0].SafetyID == "" || result.Files[0].Status != "resolved" || run("ls-files", "-u") != "" || run("show", ":line") != "x=2 y=2" {
		t.Fatalf("apply: %+v %v", result, err)
	}
	testgit.AssertFile(t, filepath.Join(repo, "line"), "x=2 y=2\n")
}

func attachGitFixture(t *testing.T, root string) (*Workspace, context.Context) {
	t.Helper()
	runtime, err := core.New(func(path string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(path, "", "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{Memory: setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}})
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	var workers sync.WaitGroup
	t.Cleanup(workers.Wait)
	t.Cleanup(cancel)
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, client := net.Pipe()
		workers.Go(func() { _ = core.ServeConnection(ctx, runtime, server) })
		return coreclient.Dial(ctx, coreclient.SingleCarrier(client), id)
	}
	w, err := Attach(ctx, Options{Root: root, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w, ctx
}

func TestGitOrderedCommitsThroughShell(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	repo := filepath.Join(root, "nested")
	testgit.Must(t, "", "init", "-b", "main", repo)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.test")
	run("config", "core.autocrlf", "false")
	commit := func(value string) string {
		testgit.Write(t, filepath.Join(repo, "file"), value+"\n")
		run("add", "file")
		run("commit", "-m", value)
		return run("rev-parse", "HEAD")
	}
	head := commit("base")
	run("switch", "-c", "topic")
	first := commit("first")
	second := commit("second")
	third := commit("third")
	run("switch", "main")
	w, ctx := attachGitFixture(t, root)
	service := w.GitRepository(repo).(shellport.GitCommitActions)
	selection := gitrepo.CommitSelection{Head: head, Branch: "main", Action: gitrepo.CommitCherryPick, Commits: []string{third, first, second}}
	preview, err := service.PreviewCommitAction(ctx, selection)
	if err != nil || !slices.Equal(preview.Commits, []string{first, second, third}) || preview.Token == "" {
		t.Fatal(preview, err)
	}
	result, err := service.ApplyCommitAction(ctx, selection, preview.Token, "")
	if err != nil || len(result.Conflicts) != 0 || run("rev-parse", "HEAD~3") != head || run("show", "HEAD:file") != "third" {
		t.Fatal(result, err)
	}

	picked := strings.Fields(run("rev-list", "-3", "HEAD"))
	selection = gitrepo.CommitSelection{Head: picked[0], Branch: "main", Action: gitrepo.CommitRevert, Commits: []string{picked[1], picked[2], picked[0]}}
	preview, err = service.PreviewCommitAction(ctx, selection)
	if err != nil || !slices.Equal(preview.Commits, picked) {
		t.Fatal(preview, err)
	}
	result, err = service.ApplyCommitAction(ctx, selection, preview.Token, "")
	if err != nil || len(result.Conflicts) != 0 || run("show", "HEAD:file") != "base" || run("rev-parse", "HEAD~6") != head {
		t.Fatal(result, err)
	}
}
