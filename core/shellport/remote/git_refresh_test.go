package remote

import (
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

	"crude/workspace/gitrepo"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/types/setting"
	"crude/workspace"
)

func TestGitSnapshotRefreshReadsRepositoryWithoutReplicaDelivery(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := append([]string{"-C", root, "-c", "user.name=Crude Test", "-c", "user.email=crude@example.test"}, args...)
		if out, err := exec.Command("git", command...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init")
	run("switch", "-c", "work")
	path := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "--", "tracked.txt")
	run("commit", "-m", "initial")
	if err := os.WriteFile(path, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}, Memory: setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}})
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	defer workers.Wait()
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, client := net.Pipe()
		workers.Add(1)
		go func() { defer workers.Done(); _ = core.ServeConnection(ctx, runtime, server) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(client), id)
	}
	w, err := Attach(ctx, Options{Root: root, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	messages := make(chan any, 256)
	bus := workspace.NewEventBus()
	bus.SetSink(pushSink{messages})
	w.SetEventBus(bus)
	w.StartReplica()
	pushUntil(t, w, messages, func() bool { return w.gitState != nil && len(w.gitState.Snapshot.Changes) == 1 })
	initial, err := w.Git().Snapshot(ctx)
	if err != nil || len(initial.Changes) != 1 {
		t.Fatalf("initial snapshot: %+v, %v", initial, err)
	}

	// An external commit advances Git while the UI is busy. Deliberately do
	// not apply any more topic batches: Refresh must request current core
	// evidence, not reread the shell's last delivered cache.
	run("add", "--", "tracked.txt")
	staged, err := w.Git().Snapshot(ctx)
	if err != nil || len(staged.StagedPaths()) != 1 {
		t.Fatalf("external staging did not reach a fresh core read: %+v, %v", staged, err)
	}
	if err := w.Git().Unstage(ctx, "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	unstaged, err := w.Git().Snapshot(ctx)
	if err != nil || len(unstaged.StagedPaths()) != 0 || len(unstaged.Changes) != 1 {
		t.Fatalf("external unstaging did not reach a fresh core read: %+v, %v", unstaged, err)
	}
	run("add", "--", "tracked.txt")
	run("commit", "-m", "external commit")
	run("switch", "-c", "other")
	fresh, err := w.Git().Snapshot(ctx)
	if err != nil || fresh.Branch != "other" || fresh.Head == initial.Head || len(fresh.Changes) != 0 {
		t.Fatalf("Refresh returned the pre-commit shell cache: %+v, %v", fresh, err)
	}
	if w.gitState.Snapshot.Head != initial.Head {
		t.Fatal("an RPC wrote the UI-owned replica behind Update")
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := w.Git().Snapshot(cancelled); err == nil {
		t.Fatal("cancelled Refresh returned cached success")
	}

	// A nested repository added after attachment must be discoverable without
	// reopening the workspace. Both indexes contain an identical relative name.
	child := filepath.Join(root, "nested")
	run("init", "--", "nested")
	if err := os.WriteFile(filepath.Join(child, "tracked.txt"), []byte("nested\n"), 0600); err != nil {
		t.Fatal(err)
	}
	roots, err := w.Repositories(ctx)
	canonical, canonicalErr := filepath.EvalSymlinks(child)
	if err != nil || canonicalErr != nil || !slices.Contains(roots, canonical) {
		t.Fatalf("nested repository discovery: %v, %v, %v", roots, err, canonicalErr)
	}
	selected, err := w.ResolveGitRepository(canonical)
	if err != nil {
		t.Fatal(err)
	}
	if err := selected.Stage(ctx, "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	nested, err := selected.Snapshot(ctx)
	if err != nil || nested.RepositoryRoot != canonical || !slices.Equal(nested.StagedPaths(), []string{"tracked.txt"}) {
		t.Fatalf("nested staged paths: %+v, %v", nested, err)
	}
	parent, err := w.Git().Snapshot(ctx)
	if err != nil || len(parent.StagedPaths()) != 0 {
		t.Fatalf("nested staging changed parent index: %+v, %v", parent, err)
	}
	if err := selected.Unstage(ctx, "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	refs, ok := selected.(shellport.GitRefActions)
	if !ok {
		t.Fatal("selected repository does not expose ref actions")
	}
	run("-C", "nested", "add", "--", "tracked.txt")
	run("-C", "nested", "commit", "-m", "nested initial")
	if err := refs.CreateTag(ctx, "nested-only", "HEAD", ""); err != nil {
		t.Fatal(err)
	}
	tags, err := refs.Tags(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "nested-only" {
		t.Fatalf("nested tags: %+v, %v", tags, err)
	}
	parentTags, err := w.Git().(shellport.GitRefActions).Tags(ctx)
	if err != nil || len(parentTags) != 0 {
		t.Fatalf("nested tag leaked to parent: %+v, %v", parentTags, err)
	}
	annotation, err := w.Git().AnnotateFile(ctx, filepath.Join(child, "tracked.txt"), "nested\n")
	if err != nil || len(annotation.Blame) == 0 {
		t.Fatalf("default editor request did not reach nested file: %+v, %v", annotation, err)
	}
	run("-C", "nested", "branch", "feature")
	run("-C", "nested", "config", "user.name", "Test")
	run("-C", "nested", "config", "user.email", "test@example.invalid")
	file := filepath.Join(child, "tracked.txt")
	if err := os.WriteFile(file, []byte("nested edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := selected.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	switcher := selected.(shellport.GitReviewedSwitch)
	token, err := switcher.ReviewSwitchChanges(ctx, before.Changes)
	if err != nil || token == "" {
		t.Fatalf("Nested checkout review: %q, %v", token, err)
	}
	plan := gitrepo.BranchSwitch{SourceID: before.SourceID, From: before.Branch, Head: before.Head, To: "feature", Tip: before.Head, ChangesToken: token}
	stash, err := switcher.SwitchReviewed(ctx, plan)
	if err != nil || stash == "" {
		t.Fatalf("Nested Smart Checkout returned stash %q: %v", stash, err)
	}
	if err := switcher.RestoreSwitchChanges(ctx, plan, stash); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "nested edit\n" {
		t.Fatalf("Nested working content = %q, %v", got, err)
	}
	if after, err := w.Git().Snapshot(ctx); err != nil || after.Branch != parent.Branch || after.Head != parent.Head {
		t.Fatalf("Nested checkout changed parent: %+v, %v", after, err)
	}
}
