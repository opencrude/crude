package viewmodel

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/types/insight"
)

func TestGitCommitChecksMenuKeepsStagedFileIdentity(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "project")
	const name = "staged notes.md"
	if err := os.WriteFile(filepath.Join(root, name), []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "add", name)
	app := gitSyncApp(t, root)
	repo := app.git.panel.Snapshot().RepositoryRoot
	target := gitRefTarget{owner: app.workspaces.switchGen.Load(), repositoryGen: app.git.repositoryGen, root: repo}
	app.gitCommitChecksMenuItems(target)[0].Action()
	t.Cleanup(app.closeContextMenu)
	if row := findGitRefMenuItem(t, app, name); row.FilePath != filepath.Join(repo, name) || !row.Disabled {
		t.Fatalf("staged file must keep its path and remain read-only: %+v", row)
	}
}

func TestGitCommitTestArgs(t *testing.T) {
	args, err := gitCommitTestArgs(`runner "path with spaces" '$(literal)' '$HOME' 'one; two'`)
	if err != nil || !slices.Equal(args, []string{"runner", "path with spaces", "$(literal)", "$HOME", "one; two"}) {
		t.Fatalf("got args %q, err %v", args, err)
	}
	for _, command := range []string{"", `""`, `runner; next`, `runner && next`, `runner > out`, `runner | next`, `runner "`, "runner\nnext"} {
		if _, err := gitCommitTestArgs(command); err == nil {
			t.Errorf("accepted %q", command)
		}
	}
}

func TestGitCommitDiagnosticsRequireCurrentSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	facts := insight.Diagnostics{ID: "provider batch", State: insight.Current, Freshness: insight.FreshCurrent, Boundary: insight.Boundary{
		Source: insight.Source{Kind: insight.SourceDisk, Path: path},
	}}
	if got := gitCommitDiagnosticDetail(path, facts, true); got != "No errors or warnings reported" {
		t.Fatal(got)
	}
	facts.Diagnostics = []insight.LSPDiagnostic{{Severity: insight.DiagError}}
	if got := gitCommitDiagnosticDetail(path, facts, true); got != "1 reported error" {
		t.Fatal(got)
	}
	for _, state := range []insight.State{insight.Stale, insight.Blocked, insight.Provisional} {
		stale := facts
		stale.State = state
		if got := gitCommitDiagnosticDetail(path, stale, true); got != "No current result" {
			t.Errorf("state %s showed %q", state, got)
		}
	}
	// An old, unverified or setup result never reads as a clean file.
	for _, freshness := range []insight.Freshness{insight.FreshOutOfDate, insight.FreshRechecking, insight.FreshUnverified, ""} {
		old := facts
		old.Diagnostics, old.Freshness = nil, freshness
		if got := gitCommitDiagnosticDetail(path, old, true); got != "No current result" {
			t.Errorf("freshness %q showed %q", freshness, got)
		}
	}
	setup := facts
	setup.Setup = true
	if got := gitCommitDiagnosticDetail(path, setup, true); got != "No current result" {
		t.Errorf("a setup result showed %q", got)
	}
	arrival := facts
	arrival.Diagnostics, arrival.Binding = nil, "arrival"
	if got := gitCommitDiagnosticDetail(path, arrival, true); got != "No current result" {
		t.Errorf("an unconfirmed arrival showed %q", got)
	}
	for _, got := range []string{
		gitCommitDiagnosticDetail(path, facts, false),
		gitCommitDiagnosticDetail(path+"-other", facts, true),
		gitCommitDiagnosticDetail(path, insight.Diagnostics{}, true),
	} {
		if got != "No current result" {
			t.Error(got)
		}
	}
}

func TestGitCommitTestOptInRetainsFastExitWithoutGitMutation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix test programs")
	}
	root := t.TempDir()
	syncGit(t, root, "init", "-b", "main")
	app := gitSyncApp(t, root)
	port, ok := app.ws.(shellport.GitRepositories)
	if !ok {
		t.Fatal("Git repository service unavailable")
	}
	snapshot := app.git.panel.Snapshot()
	target := gitRefTarget{owner: app.workspaces.switchGen.Load(), repositoryGen: app.git.repositoryGen, root: snapshot.RepositoryRoot, port: port}
	items := app.gitCommitChecksMenuItems(target)
	initialTerminals := len(app.terminalInfos())
	items[1].Action()
	if app.TextPrompt == nil || app.git.testRun != nil || len(app.terminalInfos()) != initialTerminals {
		t.Fatal("opening the test prompt started a test")
	}
	app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.TextPrompt != nil || app.git.testRun != nil {
		t.Fatal("Escape did not cancel before launch")
	}
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	items[1].Action()
	app.TextPrompt.Edit.SetValue("/bin/false")
	app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	var created gitCommitTestCreatedMsg
	select {
	case raw := <-results:
		created, ok = raw.(gitCommitTestCreatedMsg)
		if !ok || created.err != nil {
			t.Fatalf("test terminal did not start: %+v", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("test terminal creation did not finish")
	}
	id := created.info.ID
	t.Cleanup(func() { created.service.Close(id) })
	deadline := time.Now().Add(4 * time.Second)
	for {
		info, present := app.terminalInfo(id)
		if present && !info.Alive {
			if info.CWD != target.root || info.ExitCode != 1 {
				t.Fatalf("wrong terminal result: %+v", info)
			}
			// The actual exit can reach Update before the Create message.
			app.Update(terminalruntime.ExitedMsg{ID: id, ExitCode: info.ExitCode, Err: info.ExitErr})
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("test process did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	_, cmd := app.Update(created)
	runTerminalCommand(t, app, cmd)
	if screen := app.terminals.screens[id]; screen == nil || !screen.Exited() || !app.git.testRun.settled {
		t.Fatal("the failed test terminal or its settled status was lost")
	}
	after, err := port.ResolveGitRepository(target.root)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := after.Snapshot(t.Context())
	if err != nil || observed.Head != snapshot.Head || !slices.Equal(observed.StagedPaths(), snapshot.StagedPaths()) {
		t.Fatalf("running a test changed Git state: %+v, %v", observed, err)
	}
}
