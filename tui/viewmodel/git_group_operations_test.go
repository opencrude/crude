package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func gitGroupFixtureRepo(t *testing.T, parent, name string) string {
	t.Helper()
	root := filepath.Join(parent, name)
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "init", "-b", "main")
	syncGit(t, root, "commit", "--allow-empty", "-m", "initial")
	return root
}

func gitGroupFixtureSnapshot(t *testing.T, root string) gitrepo.Snapshot {
	t.Helper()
	snapshot, err := gitrepo.New(root).Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func gitGroupJourney(t *testing.T, app *App) (func(string), func() gitGroupPlanMsg, func() gitGroupResultMsg) {
	t.Helper()
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("%q is not selectable", label)
		}
		if !item.KeepOpen {
			app.closeContextMenu()
		}
		item.Action()
	}
	load := func() gitGroupPlanMsg {
		t.Helper()
		select {
		case msg := <-results:
			plan, ok := msg.(gitGroupPlanMsg)
			if !ok {
				t.Fatalf("Expected repository evidence, got %T", msg)
			}
			app.Update(plan)
			return plan
		case <-time.After(5 * time.Second):
			t.Fatal("No repository evidence arrived")
			return gitGroupPlanMsg{}
		}
	}
	confirm := func() gitGroupResultMsg {
		t.Helper()
		app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("Keyboard confirmation did not start a Git command")
		}
		return gitGroupFixtureResult(t, app, cmd)
	}
	return choose, load, confirm
}

func gitGroupFixtureResult(t *testing.T, app *App, cmd tea.Cmd) gitGroupResultMsg {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case gitGroupResultMsg:
			_, follow := app.Update(msg)
			pumpGit(t, app, follow)
			if app.git.panel.RemoteBusy() != "" {
				t.Fatal("Repository group did not settle the shared Git busy state")
			}
			return msg
		}
	}
	t.Fatal("No Git result arrived")
	return gitGroupResultMsg{}
}

func TestGitGroupUpdateSelectionDoesNotTouchUnselectedWorktree(t *testing.T) {
	root := t.TempDir()
	upstream := gitGroupFixtureRepo(t, t.TempDir(), "upstream")
	a, b := filepath.Join(root, "alpha"), filepath.Join(root, "beta")
	for _, repo := range []string{a, b} {
		syncGit(t, root, "clone", upstream, repo)
	}
	before := gitGroupFixtureSnapshot(t, b).Head
	syncGit(t, upstream, "commit", "--allow-empty", "-m", "advance")
	want := gitGroupFixtureSnapshot(t, upstream).Head
	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	openRepoActionsForTest(t, app)

	choose("Update repositories…")
	if empty := findGitRefMenuItem(t, app, "Select at least one repository"); !empty.Disabled {
		t.Fatal("No repository should be selected initially")
	}
	choose("[ ] alpha")
	choose("[ ] beta")
	choose("[x] beta")
	choose("Continue with 1 repository…")
	if msg := load(); len(msg.rows) != 1 || msg.rows[0].root != a || msg.rows[0].err != nil {
		t.Fatalf("Review did not bind only alpha: %+v", msg.rows)
	}
	choose("Update selected repositories…")
	msg := confirm()
	if len(msg.outcomes) != 1 || msg.outcomes[0].label != "alpha" || msg.outcomes[0].state != "Updated" {
		t.Fatalf("Unexpected update results: %+v", msg.outcomes)
	}
	if got := gitGroupFixtureSnapshot(t, a).Head; got != want {
		t.Fatalf("Selected repository HEAD = %q, want %q", got, want)
	}
	if got := gitGroupFixtureSnapshot(t, b).Head; got != before {
		t.Fatalf("Unselected repository HEAD moved to %q", got)
	}
}

func TestGitGroupCheckoutSharedAndSeparateBranches(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	for _, repo := range []string{a, b} {
		syncGit(t, repo, "branch", "shared")
	}
	syncGit(t, a, "branch", "only-alpha")
	syncGit(t, b, "branch", "only-beta")
	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	selectBoth := func() {
		openRepoActionsForTest(t, app)

		choose("Check out branches…")
		choose("[ ] alpha")
		choose("[ ] beta")
		choose("Continue with 2 repositories…")
		load()
	}
	selectBoth()
	choose("Choose the same branch for all…")
	for _, section := range app.LastContextMenu.Sections {
		if slices.ContainsFunc(section.Items, func(item ui.ContextMenuItem) bool { return strings.HasPrefix(item.Label, "only-") }) {
			t.Fatal("Shared branches included a repository-specific branch")
		}
	}
	choose("shared")
	choose("Check out selected repositories…")
	confirm()
	for _, repo := range []string{a, b} {
		if got := gitGroupFixtureSnapshot(t, repo).Branch; got != "shared" {
			t.Fatalf("%s is on %s, want shared", repo, got)
		}
	}
	selectBoth()
	choose("Choose a branch for each repository…")
	choose("only-alpha")
	choose("only-beta")
	// An edit after review must block both before the first checkout.
	if err := os.WriteFile(filepath.Join(b, "unsaved.txt"), []byte("protect me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	choose("Check out selected repositories…")
	if msg := confirm(); len(msg.outcomes) != 2 || msg.outcomes[0].state != "Not run" || msg.outcomes[1].state != "Not run" || msg.outcomes[1].err == nil {
		t.Fatalf("Dirty repository did not hold the group: %+v", msg.outcomes)
	}
	if got := gitGroupFixtureSnapshot(t, a).Branch; got != "shared" {
		t.Fatalf("Clean sibling moved despite a dirty repository: %s", got)
	}
}

func TestGitGroupCheckoutRestoresEarlierBranchOnFailure(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	for _, repo := range []string{a, b} {
		syncGit(t, repo, "branch", "topic")
	}
	// Both refs exist and both repositories are clean. Git refuses the
	// second switch because the target is already open in another worktree.
	other := filepath.Join(t.TempDir(), "in-use")
	syncGit(t, b, "worktree", "add", other, "topic")
	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	openRepoActionsForTest(t, app)
	choose("Check out branches…")
	choose("[ ] alpha")
	choose("[ ] beta")
	choose("Continue with 2 repositories…")
	load()
	choose("Choose the same branch for all…")
	choose("topic")
	choose("Check out selected repositories…")
	result := confirm()
	if len(result.outcomes) != 2 || result.outcomes[1].err == nil {
		t.Fatalf("Expected Git to refuse the second switch: %+v", result.outcomes)
	}
	if result.outcomes[0].state != "Returned to main" {
		t.Fatalf("First switch did not report rollback: %+v", result.outcomes)
	}
	if got := gitGroupFixtureSnapshot(t, a).Branch; got != "main" {
		t.Fatalf("First repository left on %s after the second switch failed", got)
	}
	if got := gitGroupFixtureSnapshot(t, other).Branch; got != "topic" {
		t.Fatalf("Unselected checkout moved to %s", got)
	}
}

func TestGitGroupSmartCheckoutPreservesIndexAndLocalEdits(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(a, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tracked", "base\n")
	syncGit(t, a, "add", "tracked")
	syncGit(t, a, "commit", "-m", "base")
	for _, repo := range []string{a, b} {
		syncGit(t, repo, "branch", "topic")
	}
	syncGit(t, a, "config", "user.name", "Test")
	syncGit(t, a, "config", "user.email", "test@example.invalid")
	write("tracked", "staged\n")
	syncGit(t, a, "add", "tracked")
	write("tracked", "working\n")
	write("untracked", "local\n")

	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	review := func() {
		openRepoActionsForTest(t, app)
		choose("Check out branches…")
		choose("[ ] alpha")
		choose("[ ] beta")
		choose("Continue with 2 repositories…")
		if p := load(); p.rows[0].err != nil || p.rows[0].switchToken == "" {
			t.Fatalf("No Smart Checkout review: %v", p.rows[0].err)
		}
		choose("Choose the same branch for all…")
		choose("topic")
		choose("Check out selected repositories…")
	}
	review()
	write("untracked", "later\n")
	if msg := confirm(); msg.outcomes[0].err == nil || gitGroupFixtureSnapshot(t, b).Branch != "main" {
		t.Fatalf("Late edit was not protected: %+v", msg.outcomes)
	}
	review()
	if msg := confirm(); msg.outcomes[0].err != nil || msg.outcomes[1].err != nil || !strings.Contains(msg.outcomes[0].state, "Restored local changes") {
		t.Fatalf("Smart Checkout did not restore local edits: %+v", msg.outcomes)
	}
	for _, repo := range []string{a, b} {
		if got := gitGroupFixtureSnapshot(t, repo).Branch; got != "topic" {
			t.Fatalf("Branch in %s = %s", repo, got)
		}
	}
	for name, want := range map[string]string{"tracked": "working\n", "untracked": "later\n"} {
		data, err := os.ReadFile(filepath.Join(a, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	if got, err := exec.Command("git", "-C", a, "show", ":tracked").Output(); err != nil || string(got) != "staged\n" {
		t.Fatalf("Staged content = %q, %v", got, err)
	}
}

func TestGitGroupCommitChecksEveryStagedPreimageAndPreservesUnselectedWork(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	c := gitGroupFixtureRepo(t, root, "other")
	write := func(repo, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, repo := range []string{a, b, c} {
		syncGit(t, repo, "config", "user.name", "Fixture")
		syncGit(t, repo, "config", "user.email", "fixture@example.test")
		write(repo, "same.txt", filepath.Base(repo)+"\n")
		write(repo, "keep.txt", "not part of the commit\n")
		syncGit(t, repo, "add", "--", "same.txt")
	}
	initial := make(map[string]string)
	for _, repo := range []string{a, b, c} {
		initial[repo] = gitGroupFixtureSnapshot(t, repo).Head
	}
	app := gitSyncApp(t, root)
	signOff := true
	settings := app.ws.LoadAppSettings()
	settings.Git.SignOff = &signOff
	if err := wsOf(app).SaveAppSettings(settings); err != nil {
		t.Fatal(err)
	}
	app.git.panel.SetMessage("Keep the single-repository draft")
	choose, load, confirm := gitGroupJourney(t, app)
	review := func() {
		t.Helper()
		openRepoActionsForTest(t, app)
		choose("Commit staged changes in repositories…")
		choose("[ ] alpha")
		choose("[ ] beta")
		choose("Continue with 2 repositories…")
		plan := load()
		if len(plan.rows) != 2 || plan.rows[0].err != nil || plan.rows[1].err != nil ||
			!slices.Equal(plan.rows[0].commitPaths, []string{"same.txt"}) || !slices.Equal(plan.rows[1].commitPaths, []string{"same.txt"}) {
			t.Fatalf("grouped commit review differs from the staged selection: %+v", plan.rows)
		}
		choose("Commit selected repositories…")
		app.Update(tea.PasteMsg{Content: "Reviewed group commit"})
		app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	review()
	write(b, "same.txt", "new bytes at the same staged path\n")
	syncGit(t, b, "add", "--", "same.txt")
	if result := confirm(); len(result.outcomes) != 2 || result.outcomes[0].state != "Not run" || result.outcomes[1].err == nil {
		t.Fatalf("a new staged preimage did not stop the group: %+v", result.outcomes)
	}
	if gitGroupFixtureSnapshot(t, a).Head != initial[a] || gitGroupFixtureSnapshot(t, b).Head != initial[b] {
		t.Fatal("the stale group touched a repository")
	}
	review()
	if result := confirm(); len(result.outcomes) != 2 || result.outcomes[0].state != "Committed" || result.outcomes[1].state != "Committed" {
		t.Fatalf("selected commits did not complete: %+v", result.outcomes)
	}
	for _, repo := range []string{a, b} {
		snapshot := gitGroupFixtureSnapshot(t, repo)
		if snapshot.Head == initial[repo] || len(snapshot.RecentCommits) == 0 || snapshot.RecentCommits[0].Subject != "Reviewed group commit" ||
			len(snapshot.Changes) != 1 || snapshot.Changes[0].Path != "keep.txt" || snapshot.Changes[0].Area != gitrepo.AreaUntracked {
			t.Fatalf("unexpected result in %s: %+v", repo, snapshot)
		}
		body, err := exec.Command("git", "-C", repo, "log", "-1", "--format=%B").Output()
		if err != nil || !strings.Contains(string(body), "Signed-off-by: Fixture") {
			t.Fatalf("Sign off in Settings did not reach the commit: %q, %v", body, err)
		}
	}
	if other := gitGroupFixtureSnapshot(t, c); other.Head != initial[c] || !slices.Equal(other.StagedPaths(), []string{"same.txt"}) {
		t.Fatalf("the unselected repository changed: %+v", other)
	}
	if got := app.git.panel.Message(); got != "Keep the single-repository draft" {
		t.Fatalf("the grouped commit consumed the single-repository draft: %q", got)
	}
}

func TestGitGroupPushSeparatePreviewsAndOutcomes(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	b := gitGroupFixtureRepo(t, root, "beta")
	remotes := t.TempDir()
	aRemote, bRemote := filepath.Join(remotes, "a.git"), filepath.Join(remotes, "b.git")
	for _, remote := range []string{aRemote, bRemote} {
		syncGit(t, remotes, "init", "--bare", remote)
	}
	syncGit(t, a, "remote", "add", "one", aRemote)
	syncGit(t, b, "remote", "add", "two", bRemote)
	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	openRepoActionsForTest(t, app)

	choose("Push repositories…")
	choose("[ ] alpha")
	choose("[ ] beta")
	choose("Continue with 2 repositories…")
	load()
	for i, remote := range []string{"one", "two"} {
		choose(remote)
		app.TextPrompt.Edit.SetValue([]string{"publish-a", "publish-b"}[i])
		app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if app.TextPrompt != nil {
			t.Fatal("Destination prompt did not close")
		}
	}
	plan := load()
	if len(plan.rows) != 2 || plan.rows[0].preview.PushURL != aRemote || plan.rows[1].preview.PushURL != bRemote || plan.rows[0].preview.Token == plan.rows[1].preview.Token {
		t.Fatalf("Push previews do not bind separate destinations: %+v", plan.rows)
	}
	// The preview is read-only. Move beta HEAD after reviewing it, so the
	// first push succeeds and the second must not publish new or old commits.
	gitGroupAssertMissingRef(t, aRemote, "publish-a")
	gitGroupAssertMissingRef(t, bRemote, "publish-b")
	syncGit(t, b, "commit", "--allow-empty", "-m", "do not publish")
	choose("Push selected repositories…")
	msg := confirm()
	if len(msg.outcomes) != 2 || msg.outcomes[0].state != "Pushed to one/publish-a" || msg.outcomes[1].state != "Not run" || msg.outcomes[1].err == nil {
		t.Fatalf("Push did not report separate outcomes: %+v", msg.outcomes)
	}
	syncGit(t, aRemote, "rev-parse", "--verify", "refs/heads/publish-a^{commit}")
	gitGroupAssertMissingRef(t, bRemote, "publish-b")
	if got := gitGroupFixtureSnapshot(t, a).Upstream; got != "" {
		t.Fatalf("Group push changed upstream to %q", got)
	}
}

func gitGroupAssertMissingRef(t *testing.T, remote, branch string) {
	t.Helper()
	ref := filepath.Join(remote, "refs", "heads", branch)
	if _, err := os.Stat(ref); !os.IsNotExist(err) {
		t.Fatalf("Did not expect a ref at %s: %v", ref, err)
	}
}
