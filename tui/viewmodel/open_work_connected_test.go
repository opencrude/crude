package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core"
	"crude/core/shellport"
	"crude/internal/clientstate"
)

// openWorkProject is one project on a real core, used from many windows.
type openWorkProject struct {
	t       *testing.T
	store   *clientstate.Store
	runtime *core.Runtime
	root    string
	windows []remoteJourneyShell
}

func newOpenWorkProject(t *testing.T) *openWorkProject {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &openWorkProject{t: t, store: store, runtime: remoteJourneyRuntime(t, "http://127.0.0.1:1"), root: t.TempDir()}
}

func (p *openWorkProject) file(name string) string {
	return writePaneFile(p.t, p.root, name, name+"\n")
}

// window starts a shell as a terminal does, and waits for its files.
func (p *openWorkProject) window(terminal string) *App {
	p.t.Helper()
	shell := newRemoteJourneyShell(p.t, p.runtime, p.root)
	attachViewMemoryProfile(p.t, p.store, shell, terminal)
	p.windows = append(p.windows, shell)
	runAppCommand(p.t, shell.app, shell.app.drainLiveEditorCommands())
	p.until(func() bool { return shell.app.panes.restoring == 0 })
	return shell.app
}

func (p *openWorkProject) until(condition func() bool) {
	p.t.Helper()
	remoteJourneyUntil(p.t, p.windows, condition)
}

// quit ends a window without closing its files.
func (p *openWorkProject) quit(m *App) {
	p.t.Helper()
	client := m.composer.draftClient
	m.StopAsyncIO()
	if err := m.ws.(shellport.Connection).Close(); err != nil {
		p.t.Fatal(err)
	}
	if err := p.store.Release(p.t.Context(), client.attachment.ClientID, client.attachment.Epoch); err != nil {
		p.t.Fatal(err)
	}
	m.composer.draftClient, m.savedViews.store = nil, nil
	p.windows = slices.DeleteFunc(p.windows, func(shell remoteJourneyShell) bool { return shell.app == m })
}

func (p *openWorkProject) open(m *App, path string) {
	p.t.Helper()
	runAppCommand(p.t, m, m.openPaneFiles([]string{path}, m.Win.ActiveGroup()))
	if !editorTabPresent(m, path) {
		p.t.Fatalf("%s did not open", filepath.Base(path))
	}
	m.flushViewMemory()
}

func (p *openWorkProject) close(m *App, path string) {
	p.t.Helper()
	runAppCommand(p.t, m, m.closeMainTab(m.Win.IndexOf(m.Win.TabByTitle(m.editorTabTitle(path)).ID), false))
	if editorTabPresent(m, path) {
		p.t.Fatalf("%s did not close", filepath.Base(path))
	}
	m.flushViewMemory()
}

func (p *openWorkProject) wantFiles(m *App, when string, want ...string) {
	p.t.Helper()
	var got []string
	for _, path := range m.openFiles() {
		got = append(got, filepath.Base(path))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		p.t.Fatalf("%s: open files are %v, want %v", when, got, want)
	}
}

// Two people and a phone use one project. Windows Terminal also gives every new
// tab a new identity, so the core cannot know who comes back: a new window
// opens what the latest actions left open, wherever they happened.
func TestANewWindowOpensWhatTheLatestActionsLeftOpen(t *testing.T) {
	p := newOpenWorkProject(t)
	a, b, c := p.file("a.txt"), p.file("b.txt"), p.file("c.txt")
	left := p.window("left")
	p.open(left, a)
	p.open(left, b)

	right := p.window("right")
	p.wantFiles(right, "a terminal that the project never saw", "a.txt", "b.txt")
	p.close(right, a)
	p.open(right, c)
	p.wantFiles(left, "a running window is not disturbed", "a.txt", "b.txt")

	// The left user only hides the sidebar. That says nothing about files.
	left.Tree.Visible = !left.Tree.Visible
	left.flushViewMemory()
	fresh := p.window("tab-1")
	p.wantFiles(fresh, "after a close in another window", "b.txt", "c.txt")
	p.quit(fresh)

	// An old window that goes away last does not bring its files back.
	p.quit(left)
	left = p.window("left")
	p.wantFiles(left, "the left terminal returns", "b.txt", "c.txt")

	// Both close something and quit at the same moment.
	p.close(left, b)
	p.open(right, a)
	var together sync.WaitGroup
	for _, m := range []*App{left, right} {
		together.Go(m.StopAsyncIO)
	}
	together.Wait()
	p.wantFiles(p.window("tab-2"), "after two windows quit together", "a.txt", "c.txt")
}

// The core restarts with an update, and all windows open again at once.
func TestWindowsThatRestartTogetherKeepTheirPlaces(t *testing.T) {
	p := newOpenWorkProject(t)
	a, b := p.file("a.txt"), p.file("b.txt")
	left, right := p.window("left"), p.window("right")
	chat := remoteJourneyCreate(t, p.windows[0])
	p.open(left, a)
	p.open(right, b)
	p.quit(left)
	p.quit(right)
	left, right = p.window("left"), p.window("right")
	p.until(func() bool { return agentTabPresent(left, chat) && agentTabPresent(right, chat) })
	p.wantFiles(left, "left", "a.txt", "b.txt")
	p.wantFiles(right, "right", "a.txt", "b.txt")
	if left.EditorState.ActiveView != a || right.EditorState.ActiveView != b {
		t.Fatalf("the windows show %s and %s", left.EditorState.ActiveView, right.EditorState.ActiveView)
	}
}

// A phone loads its page again and again, and a terminal restarts. Both come
// back to the chat that was on the screen, also when files are open.
func TestAWindowReturnsToItsChatWithFilesOpen(t *testing.T) {
	p := newOpenWorkProject(t)
	a, b := p.file("a.txt"), p.file("b.txt")
	phone := p.window("phone")
	p.open(phone, a)
	chat := remoteJourneyCreate(t, p.windows[0])
	phone.flushViewMemory()
	p.open(p.window("terminal"), b)
	p.quit(phone)

	back := p.window("phone")
	p.wantFiles(back, "the phone", "a.txt", "b.txt")
	p.until(func() bool { return back.AgentView.ActiveID() == chat })
	assertAgentIsPaintedView(t, back, chat)
}

func TestAFileInUseOpensAgainForEverybody(t *testing.T) {
	p := newOpenWorkProject(t)
	a, b := p.file("a.txt"), p.file("b.txt")
	left := p.window("left")
	p.open(left, a)
	p.open(left, b)
	right := p.window("right")
	p.close(right, a)
	p.close(right, b)
	empty := p.window("tab-1")
	p.wantFiles(empty, "everything is closed")
	p.quit(empty)

	// The left user goes back to a.txt.
	runAppCommand(t, left, left.openPaneFiles([]string{a}, left.Win.ActiveGroup()))
	left.flushViewMemory()
	selected := p.window("tab-2")
	p.wantFiles(selected, "after a selection", "a.txt")
	p.close(selected, a)

	// The left user types in the file that stayed selected there.
	ed := left.EditorState.Editor
	p.until(func() bool { return left.editor.live[ed].topicReady })
	_, cmd := left.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runAppCommand(t, left, cmd)
	p.until(func() bool { return ed.DocumentState().PendingEdits == 0 && !left.editor.live[ed].sync })
	p.wantFiles(p.window("tab-3"), "after typing", "a.txt")
}

func TestOpenFilesSurviveACoreRestartAndAnotherBranch(t *testing.T) {
	p := newOpenWorkProject(t)
	a, b := p.file("a.txt"), p.file("b.txt")
	first := p.window("left")
	p.open(first, a)
	p.open(first, b)
	p.quit(first)
	if err := p.runtime.Close(); err != nil {
		t.Fatal(err)
	}
	p.runtime = remoteJourneyRuntime(t, "http://127.0.0.1:1")
	back := p.window("phone")
	p.wantFiles(back, "after a core restart", "a.txt", "b.txt")
	p.quit(back)

	// Another Git branch does not have b.txt. The file is not closed by that.
	if err := os.Rename(b, b+".away"); err != nil {
		t.Fatal(err)
	}
	branch := p.window("left")
	p.wantFiles(branch, "on another branch", "a.txt")
	p.quit(branch)
	if err := os.Rename(b+".away", b); err != nil {
		t.Fatal(err)
	}
	p.wantFiles(p.window("left"), "back on the first branch", "a.txt", "b.txt")
}

func TestAgentsOpenWhereTheLatestActionsLeftThem(t *testing.T) {
	p := newOpenWorkProject(t)
	left := p.window("left")
	kept := remoteJourneyCreate(t, p.windows[0])
	away := remoteJourneyCreate(t, p.windows[0])
	left.flushViewMemory()

	right := p.window("right")
	p.until(func() bool { return agentTabPresent(right, kept) && agentTabPresent(right, away) })
	tab := right.Win.TabByTitle(right.agentTabTitle(away))
	runAppCommand(t, right, right.handleAgentTabClose(right.Win.IndexOf(tab.ID)))
	right.flushViewMemory()
	if !agentTabPresent(left, away) {
		t.Fatal("a close in one window changed another running window")
	}
	p.quit(left)

	next := p.window("tab-1")
	p.until(func() bool { return agentTabPresent(next, kept) })
	if agentTabPresent(next, away) || next.ws.AgentMgr().Node(away) == nil {
		t.Fatal("a closed agent tab came back, or its agent is gone")
	}
	next.restoreAgent(away)
	next.flushViewMemory()
	last := p.window("tab-2")
	p.until(func() bool { return agentTabPresent(last, away) && agentTabPresent(last, kept) })
}
