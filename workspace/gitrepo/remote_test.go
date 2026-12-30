package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"

	"crude/workspace/localhistory"
)

// remoteFixture is a bare origin with two clones that each committed a
// conflicting edit; "theirs" is already pushed.
func remoteFixture(t *testing.T) (origin, ours, theirs string) {
	t.Helper()
	base := t.TempDir()
	origin, ours, theirs = filepath.Join(base, "origin.git"), filepath.Join(base, "ours"), filepath.Join(base, "theirs")
	testgit.Must(t, "", "init", "--bare", "-b", "main", origin)
	testgit.Must(t, "", "clone", origin, theirs)
	testgit.Must(t, theirs, "config", "user.name", "T")
	testgit.Must(t, theirs, "config", "user.email", "t@example.test")
	testgit.Write(t, filepath.Join(theirs, "app.txt"), "header\nvalue = 1\nfooter\n")
	testgit.Must(t, theirs, "add", ".")
	testgit.Must(t, theirs, "commit", "-m", "base")
	testgit.Must(t, theirs, "push", "-u", "origin", "main")
	testgit.Must(t, "", "clone", origin, ours)
	testgit.Must(t, ours, "config", "user.name", "T")
	testgit.Must(t, ours, "config", "user.email", "t@example.test")
	testgit.Write(t, filepath.Join(theirs, "app.txt"), "header\nvalue = 2\nfooter\n")
	testgit.Must(t, theirs, "commit", "-am", "theirs")
	testgit.Must(t, theirs, "push")
	testgit.Write(t, filepath.Join(ours, "app.txt"), "header\nvalue = 3\nfooter\n")
	testgit.Must(t, ours, "commit", "-am", "ours")
	return origin, ours, theirs
}

// The whole remote journey: pull stops on a conflict, the conflict is parsed,
// resolved through the guarded writer with a recovery snapshot, the merge is
// completed and pushed without force.
func TestGitPullConflictResolveCompleteAndPush(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	service := New(ours)

	if err := service.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.Snapshot(t.Context())
	if err != nil || snapshot.Ahead != 1 || snapshot.Behind != 1 || len(snapshot.Remotes) != 1 {
		t.Fatalf("after fetch: ahead=%d behind=%d remotes=%v err=%v", snapshot.Ahead, snapshot.Behind, snapshot.Remotes, err)
	}
	result, err := service.Pull(t.Context())
	if err != nil || len(result.Conflicts) != 1 || result.Conflicts[0] != "app.txt" {
		t.Fatalf("pull = %+v err=%v", result, err)
	}
	snapshot, _ = service.Snapshot(t.Context())
	if snapshot.Operation != OperationMerge || len(snapshot.ConflictedPaths()) != 1 {
		t.Fatalf("snapshot mid-merge: operation=%q conflicts=%v", snapshot.Operation, snapshot.ConflictedPaths())
	}
	if err := service.ContinueOperation(t.Context()); err == nil || !strings.Contains(err.Error(), "still have conflicts") {
		t.Fatalf("completing with conflicts = %v", err)
	}

	file, err := service.ConflictFile(t.Context(), "app.txt")
	if err != nil {
		t.Fatal(err)
	}
	regions := file.Conflicts()
	if len(regions) != 1 || strings.Join(regions[0].Current, "") != "value = 3\n" || strings.Join(regions[0].Incoming, "") != "value = 2\n" {
		t.Fatalf("parsed conflict = %+v", regions)
	}
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), ours)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := service.ResolveConflict(t.Context(), store, "app.txt", "stale", []ConflictChoice{ChooseBoth}); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("stale fingerprint = %v", err)
	}
	safety, err := service.ResolveConflict(t.Context(), store, "app.txt", file.Fingerprint, []ConflictChoice{ChooseBoth})
	if err != nil || safety == "" {
		t.Fatalf("resolve = %q %v", safety, err)
	}
	if data, _ := os.ReadFile(filepath.Join(ours, "app.txt")); string(data) != "header\nvalue = 3\nvalue = 2\nfooter\n" {
		t.Fatalf("resolved file = %q", data)
	}
	if err := service.ContinueOperation(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = service.Snapshot(t.Context())
	if snapshot.Operation != "" || len(snapshot.Changes) != 0 || snapshot.Ahead != 2 {
		t.Fatalf("after completing: operation=%q changes=%v ahead=%d", snapshot.Operation, snapshot.Changes, snapshot.Ahead)
	}
	if err := service.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = service.Snapshot(t.Context())
	if snapshot.Ahead != 0 || snapshot.Behind != 0 {
		t.Fatalf("after push: ahead=%d behind=%d", snapshot.Ahead, snapshot.Behind)
	}
	_ = origin
}

func TestGitMergeConflictAbortRestoresBranch(t *testing.T) {
	_, ours, _ := remoteFixture(t)
	service := New(ours)
	if err := service.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, _ := service.Snapshot(t.Context())
	result, err := service.Merge(t.Context(), "origin/main")
	if err != nil || len(result.Conflicts) != 1 {
		t.Fatalf("merge = %+v %v", result, err)
	}
	if err := service.AbortOperation(t.Context()); err != nil {
		t.Fatal(err)
	}
	after, _ := service.Snapshot(t.Context())
	if after.Operation != "" || after.Head != before.Head || len(after.Changes) != 0 {
		t.Fatalf("abort left operation=%q head changed=%v changes=%v", after.Operation, after.Head != before.Head, after.Changes)
	}
	if _, err := service.Merge(t.Context(), "--no-ff"); err == nil {
		t.Fatal("an option was accepted as a merge target")
	}
}

// A new branch without an upstream is published and tracked on push.
func TestGitPushPublishesNewBranch(t *testing.T) {
	_, ours, _ := remoteFixture(t)
	testgit.Must(t, ours, "switch", "-c", "feature")
	service := New(ours)
	if err := service.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := service.Snapshot(t.Context())
	if snapshot.Upstream != "origin/feature" {
		t.Fatalf("upstream = %q", snapshot.Upstream)
	}
}

func TestGitConflictParsingStylesAndErrors(t *testing.T) {
	text := "a\r\n<<<<<<< HEAD\r\nmine\r\n||||||| base\r\norig\r\n=======\r\ntheirs\r\n>>>>>>> feature\r\nz"
	segments, err := ParseConflicts(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 3 || segments[1].Conflict.CurrentLabel != "HEAD" || segments[1].Conflict.IncomingLabel != "feature" || strings.Join(segments[1].Conflict.Base, "") != "orig\r\n" {
		t.Fatalf("diff3 segments = %+v", segments)
	}
	for choice, want := range map[ConflictChoice]string{
		ChooseCurrent:  "a\r\nmine\r\nz",
		ChooseIncoming: "a\r\ntheirs\r\nz",
		ChooseBoth:     "a\r\nmine\r\ntheirs\r\nz",
	} {
		got, err := ResolveConflicts(segments, []ConflictChoice{choice})
		if err != nil || got != want {
			t.Errorf("%s = %q %v, want %q", choice, got, err, want)
		}
	}
	if _, err := ResolveConflicts(segments, []ConflictChoice{ChooseNone}); err == nil {
		t.Fatal("an undecided conflict was written")
	}
	if _, err := ParseConflicts("<<<<<<< HEAD\nmine\n=======\n"); err == nil {
		t.Fatal("an unclosed conflict parsed")
	}
	noNewline, _ := ParseConflicts("<<<<<<< HEAD\nmine\n=======\ntheirs\n>>>>>>> b\n")
	noNewline[0].Conflict.Current[0] = "mine"
	if got, _ := ResolveConflicts(noNewline, []ConflictChoice{ChooseBoth}); got != "mine\ntheirs\n" {
		t.Fatalf("both without a trailing newline = %q", got)
	}
}

// The user forgot to pull: the branch is ahead and the remote has commits that
// were never fetched. Push must say why it failed and what to do, and fetch
// so the branch shows how far behind it is. Git's text stays as detail.
func TestGitPushBehindRemoteExplainsAndFetches(t *testing.T) {
	_, ours, _ := remoteFixture(t)
	service := New(ours)
	before, err := service.Snapshot(t.Context())
	if err != nil || before.Ahead != 1 || before.Behind != 0 {
		t.Fatalf("fixture: ahead=%d behind=%d err=%v", before.Ahead, before.Behind, err)
	}
	err = service.Push(t.Context())
	if !errors.Is(err, ErrPushBehind) {
		t.Fatalf("rejected push was not classified: %v", err)
	}
	summary, detail, _ := strings.Cut(err.Error(), "\n\n")
	if summary != "Push failed. The remote branch has commits that your branch does not have. Pull, then push again." {
		t.Fatalf("summary = %q", summary)
	}
	if !strings.Contains(detail, "[rejected]") {
		t.Fatalf("Git's output is not kept as detail: %q", detail)
	}
	after, err := service.Snapshot(t.Context())
	if err != nil || after.Ahead != 1 || after.Behind != 1 {
		t.Fatalf("push did not fetch the missing commit: ahead=%d behind=%d err=%v", after.Ahead, after.Behind, err)
	}
}

func TestGitRemoteFailureSentences(t *testing.T) {
	for _, tc := range []struct{ operation, output, want string }{
		{"push", " ! [remote rejected] main -> main (protected branch hook declined)\nerror: failed to push some refs",
			"Push failed. The remote refused it: protected branch hook declined."},
		{"fetch", "fatal: 'nowhere' does not appear to be a git repository\nfatal: Could not read from remote repository.",
			"Fetch failed. Git reported: 'nowhere' does not appear to be a git repository."},
		{"commit", "Author identity unknown\n\n*** Please tell me who you are.\n\nfatal: unable to auto-detect email address (got 'x@y.(none)')",
			"Commit failed. Git does not know your name. Set user.name and user.email in Git, then try again."},
		{"pull", "", "Pull failed."},
	} {
		err := gitRemoteFailure(tc.operation, tc.output)
		if summary, _, _ := strings.Cut(err.Error(), "\n\n"); summary != tc.want {
			t.Errorf("%s: summary = %q, want %q", tc.operation, summary, tc.want)
		}
		if errors.Is(err, ErrPushBehind) {
			t.Errorf("%s: classified as behind", tc.operation)
		}
	}
}

func TestGitCredentialFailuresAreRecognised(t *testing.T) {
	for _, output := range []string{
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled",
		"git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.",
	} {
		if !gitNeedsCredentials(output) {
			t.Errorf("not recognised: %q", output)
		}
	}
	if gitNeedsCredentials("fatal: couldn't find remote ref main") {
		t.Error("an ordinary failure was reported as a credential problem")
	}
}
