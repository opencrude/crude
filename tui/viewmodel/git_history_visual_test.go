package viewmodel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
)

// TestGitHistoryVisualAcceptance uses the real connected App, Git and native
// input. The fixture selects only its starting data; no menu action is mocked.
func TestGitHistoryVisualAcceptance(t *testing.T) {
	scenario := os.Getenv("CRUDE_GIT_HISTORY_ACTION")
	if scenario == "" {
		t.Skip("drive with the dedicated tuishot terminal")
	}
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "config", "user.name", "Crude Test")
	runGitFixture(t, root, "config", "user.email", "crude@example.test")
	base := visualGitRead(t, root, "rev-parse", "HEAD")
	runGitFixture(t, root, "commit", "-am", "Reconnect workspace")
	head := visualGitRead(t, root, "rev-parse", "HEAD")
	if scenario == "pick" {
		runGitFixture(t, root, "switch", "-c", "topic", base)
		if err := os.WriteFile(filepath.Join(root, "topic.txt"), []byte("topic change\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGitFixture(t, root, "add", "topic.txt")
		runGitFixture(t, root, "commit", "-m", "Add topic file")
		runGitFixture(t, root, "switch", "work")
	}
	if scenario == "browse" {
		// One Git process populates a real history longer than the first page.
		var script strings.Builder
		script.WriteString("reset refs/heads/work\nfrom ")
		script.WriteString(head)
		script.WriteString("\n\n")
		for i := 1; i <= 56; i++ {
			message := fmt.Sprintf("Routine history %02d\n", i)
			fmt.Fprintf(&script, "commit refs/heads/work\ncommitter Crude Test <crude@example.test> %d +0000\ndata %d\n%s\n", 1770000000+i, len(message), message)
		}
		cmd := exec.CommandContext(t.Context(), "git", "-C", root, "fast-import", "--quiet")
		cmd.Stdin = strings.NewReader(script.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed history: %v: %s", err, out)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.git.panel.Snapshot().Head != ""
	})
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(app.git.log.entries) > 0 && app.git.log.cancel == nil
	})
	if scenario == "pick" {
		app.git.log.query.Ref = "refs/heads/topic"
		runAppCommand(t, app, app.refreshGitLog())
	}
	model := &gitHistoryVisual{captureShell: captureShell{App: app}, evidence: os.Getenv("CRUDE_CAPTURE_EVIDENCE")}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.SetProgram(nil)
	app.StopAsyncIO()
	if model.err != nil {
		t.Fatal(model.err)
	}
	ref := func(name string) string { return visualGitRead(t, root, "rev-parse", name) }
	subject := func() string { return visualGitRead(t, root, "log", "-1", "--format=%s") }
	switch scenario {
	case "browse":
		if !model.paged || !model.searched || !model.combined || !model.cleared {
			t.Fatalf("history checks: paging=%t search=%t combined filters=%t clear=%t", model.paged, model.searched, model.combined, model.cleared)
		}
	case "open":
		if view := app.activeGitReview(); view == nil || view.commit != base || len(view.screen.Document().Files()) != 1 {
			t.Fatal("the clicked older commit did not open")
		}
	case "compare":
		if app.LastContextMenu == nil || !strings.HasPrefix(app.LastContextMenu.Title, "Compare revisions") {
			t.Fatal("the revision comparison did not open")
		}
		findGitRefMenuItem(t, app, "tracked.txt")
	case "checkout":
		if snap := app.git.panel.Snapshot(); !snap.Detached || snap.Head != base || ref("work") != head {
			t.Fatal("the selected older commit was not checked out with its branch unchanged")
		}
	case "branch":
		if ref("refs/heads/from-history") != base || ref("HEAD") != head {
			t.Fatal("branch did not point to the selected older commit")
		}
	case "tag":
		if ref("refs/tags/from-history") != base || ref("HEAD") != head {
			t.Fatal("tag did not point to the selected older commit")
		}
	case "annotate":
		if ref("refs/tags/from-history^{}") != base || visualGitRead(t, root, "cat-file", "-t", "refs/tags/from-history") != "tag" ||
			!strings.Contains(visualGitRead(t, root, "cat-file", "-p", "refs/tags/from-history"), "Tag from History") {
			t.Fatal("annotated tag did not retain the selected commit and annotation")
		}
	case "amend":
		if ref("HEAD") == head || ref("HEAD^") != base || subject() != "Amend from History" {
			t.Fatal("amend did not replace the exact commit and its message")
		}
	case "undo":
		if ref("HEAD") != base || ref("refs/heads/recovery/undo-"+head[:12]) != head || visualGitRead(t, root, "show", ":tracked.txt") != "two" {
			t.Fatal("undo did not retain the original commit and index")
		}
	case "pick":
		if ref("HEAD^") != head || subject() != "Add topic file" || visualGitRead(t, root, "show", "HEAD:topic.txt") != "topic change" {
			t.Fatal("cherry-pick did not apply the clicked commit to the current branch")
		}
	case "revert":
		if ref("HEAD^") != head || visualGitRead(t, root, "show", "HEAD:tracked.txt") != "one" {
			t.Fatal("revert did not create an inverse commit")
		}
	case "rebase":
		if ref("HEAD") != base || visualGitRead(t, root, "show", "HEAD:tracked.txt") != "one" {
			t.Fatal("interactive rebase did not drop the intended commit")
		}
	default:
		t.Fatalf("unknown History scenario: %q", scenario)
	}
}

func visualGitRead(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type gitHistoryVisual struct {
	captureShell
	evidence                           string
	paged, searched, combined, cleared bool
	err                                error
}

func (*gitHistoryVisual) Init() tea.Cmd { return nil }

func (m *gitHistoryVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(message)
	if _, ok := message.(tea.WindowSizeMsg); ok && m.evidence != "" {
		m.App.paintShellFrame()
		r, _ := m.App.screenRectOf(gitpanel.HistoryID)
		search, _ := m.App.screenRectOf(gitpanel.HistorySearchID)
		btn, _ := m.App.screenRectOf(gitpanel.HistoryFiltersID)
		text := fmt.Sprintf("history-ready\nrow %d,%d %dx%d\nsearch %d,%d\nfilters %d,%d\n", r.X+3, r.Y, r.W, r.H, search.X+2, search.Y, btn.X+2, btn.Y)
		m.err = os.WriteFile(m.evidence, []byte(text), 0o600)
	}
	if len(m.App.git.log.entries) > gitLogPageSize {
		m.paged = true
	}
	if len(m.App.git.log.entries) == 1 && m.App.git.log.entries[0].Subject == "Reconnect workspace" {
		if query := m.App.git.log.query; query.Search == "reconnct" {
			m.searched = true
			m.combined = m.combined || (query.Author == "Crude Test" && query.Path == "tracked.txt")
			m.cleared = m.cleared || (m.combined && query.Author == "" && query.Path == "")
		}
	}
	return m, cmd
}
