package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/screens/activitylist"
	remotesscreen "crude/tui/screens/remotes"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace/pathbrowse"
)

const remoteTestPin = "abcdefghijklmnopqrstuvwxyz234567"

type fakeRemoteManager struct {
	snapshot    remoteconn.Snapshot
	snapshotErr error
	err         error
	pairErr     error
	attaches    int
	removes     []string
	attach      func(context.Context, string, string) (shellport.Workspace, error)
	pairing     *fakeRemotePairing
	pairs       []shellport.RemoteConnectionDraft
	folders     *fakeRemoteFolders
}

// fakeRemotePairing is a pairing that both screens show. Finish records the
// person's answer; a match saves the connection as the real manager does.
type fakeRemotePairing struct {
	manager  *fakeRemoteManager
	draft    shellport.RemoteConnectionDraft
	answers  []bool
	canceled int
}

func (p *fakeRemotePairing) Emoji() []string {
	return []string{"🐶", "🔑", "🌵", "🎸"}
}
func (p *fakeRemotePairing) EmojiNames() []string {
	return []string{"dog", "key", "cactus", "guitar"}
}
func (p *fakeRemotePairing) Finish(_ context.Context, match bool) (shellport.RemoteStatus, error) {
	p.answers = append(p.answers, match)
	if !match {
		return shellport.RemoteStatus{}, errors.New("pairing stopped because the emoji did not match")
	}
	c := p.draft.Connection
	c.Fingerprint = remoteTestPin
	p.manager.snapshot.Connections = append(p.manager.snapshot.Connections, c)
	return shellport.RemoteStatus{State: "connected", Carrier: "web"}, nil
}
func (p *fakeRemotePairing) Cancel() { p.canceled++ }

// fakeRemoteFolders browses a fixed tree on another computer. The folder
// picker browses on a background goroutine, so the counts take a lock.
type fakeRemoteFolders struct {
	mu      sync.Mutex
	browsed []string
	closed  int
}

func (f *fakeRemoteFolders) browsedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.browsed)
}

func (f *fakeRemoteFolders) closedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fakeRemoteFolders) Inspect(context.Context, string) (coreprotocol.StartupSnapshot, error) {
	return coreprotocol.StartupSnapshot{}, nil
}
func (f *fakeRemoteFolders) Browse(_ context.Context, in coreprotocol.StartupBrowseRequest) (coreprotocol.StartupBrowseResult, error) {
	f.mu.Lock()
	f.browsed = append(f.browsed, in.Path)
	f.mu.Unlock()
	path := in.Path
	if path == "." {
		path = "/home/sysadmin"
	}
	return coreprotocol.StartupBrowseResult{Path: path, Entries: []coreprotocol.ClientDirectoryEntry{{Name: "app", Path: path + "/app", IsDir: true}}}, nil
}
func (f *fakeRemoteFolders) Catalog(context.Context, string, bool) (pathbrowse.Catalog, error) {
	return pathbrowse.Catalog{}, nil
}
func (f *fakeRemoteFolders) CreateWorkspaceFolder(context.Context, string, string) (string, error) {
	return "", errors.New("not in this test")
}
func (f *fakeRemoteFolders) Save(context.Context, []setting.Edit) (setting.Onboarding, error) {
	return setting.Onboarding{}, nil
}
func (f *fakeRemoteFolders) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func (f *fakeRemoteManager) Snapshot(context.Context) (remoteconn.Snapshot, error) {
	return f.snapshot, f.snapshotErr
}
func (f *fakeRemoteManager) Test(context.Context, string) (shellport.RemoteStatus, error) {
	return shellport.RemoteStatus{State: "connected", Carrier: "web"}, f.err
}
func (f *fakeRemoteManager) Remove(_ context.Context, id string) error {
	if f.err == nil {
		f.removes = append(f.removes, id)
	}
	return f.err
}
func (f *fakeRemoteManager) Attach(ctx context.Context, id, root string) (shellport.Workspace, error) {
	f.attaches++
	if f.attach != nil {
		return f.attach(ctx, id, root)
	}
	return nil, f.err
}
func (f *fakeRemoteManager) RecordUse(context.Context, string, string) error { return nil }
func (f *fakeRemoteManager) Pair(_ context.Context, d shellport.RemoteConnectionDraft) (shellport.RemotePairing, error) {
	f.pairs = append(f.pairs, d)
	if f.pairErr != nil {
		return nil, f.pairErr
	}
	f.pairing = &fakeRemotePairing{manager: f, draft: d}
	return f.pairing, nil
}
func (f *fakeRemoteManager) Folders(context.Context, string) (shellport.RemoteFolders, error) {
	if f.folders == nil {
		f.folders = &fakeRemoteFolders{}
	}
	return f.folders, f.err
}

func remoteItems(app *App) []string {
	var ids []string
	for _, item := range app.remoteConnectionItems() {
		ids = append(ids, item.ID)
	}
	return ids
}

func remoteClickItem(t *testing.T, app *App, id string) {
	t.Helper()
	for _, item := range app.remoteConnectionItems() {
		if item.ID == id {
			runAppCommand(t, app, app.handleSidebarActivate(item))
			return
		}
	}
	t.Fatalf("missing item %s in %v", id, remoteItems(app))
}

func remoteAdd(t *testing.T, app *App, action string) {
	t.Helper()
	runAppCommand(t, app, func() tea.Msg { return remotesscreen.AddMsg{Target: app.remotes.add, Action: action} })
}

// remoteMenuRun chooses a command in the menu of a computer.
func remoteMenuRun(t *testing.T, app *App, id, label string) {
	t.Helper()
	for _, item := range app.remoteConnectionItems() {
		if item.ID == id {
			results := make(chan tea.Msg, 4)
			restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg })
			defer restore()
			menuItem(t, app.remoteItemMenu(item), label).Action()
			if len(app.remotes.jobs) == 0 {
				return // a question, without work
			}
			select {
			case msg := <-results:
				runAppCommand(t, app, func() tea.Msg { return msg })
			case <-time.After(5 * time.Second):
				t.Fatalf("%s did not settle", label)
			}
			return
		}
	}
	t.Fatalf("missing item %s in %v", id, remoteItems(app))
}

// remoteFormFocus is the control of the open form that has the keyboard, in its
// window or in the sidebar.
func remoteFormFocus(app *App) ui.ComponentID {
	if guide := app.remotes.guide; guide != nil {
		return guide.frame.Host().Focused()
	}
	return app.rootHost.Focused()
}

// remoteTypeLink pastes a link the way a person does: the form opens and its
// field takes the paste. A whole pairing link starts to pair by itself.
func remoteTypeLink(t *testing.T, app *App, link string) {
	t.Helper()
	app.paintShellFrame()
	app.openRemotePage(remotePageAdd)
	app.paintShellFrame()
	if focused := remoteFormFocus(app); !activitylist.InPage(focused) {
		t.Fatalf("Add a computer did not take the keyboard: %s", focused)
	}
	_, cmd := app.Update(tea.PasteMsg{Content: link})
	runAppCommand(t, app, cmd)
	if got := app.remotes.add.Link(); got != link && !strings.Contains(link, "#pair=") {
		t.Fatalf("the pasted link is %q", got)
	}
}

func TestRemoteStartsOpenExclusivePages(t *testing.T) {
	app := newTestApp(t)
	app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
	runAppCommand(t, app, app.OpenRemotes())
	starts := app.remoteStarts()
	if len(starts) != 2 || starts[0].Label != "Add a computer" || starts[1].Label != "Use my phone" || app.remotes.open != "" || app.remotePage() != nil || app.remotes.guide != nil || len(remoteItems(app)) == 0 {
		t.Fatalf("connection list and starts: %+v", starts)
	}
	for i, page := range []string{remotePageAdd, remotePagePair} {
		app.startFromSidebar(app.activity.list.StartID(i), false)
		if app.remotes.open != page || (app.remotePage() == nil) == (app.remotes.guide == nil) {
			t.Fatalf("%s did not open exactly one form", page)
		}
		app.closeRemotePage()
		if app.remotes.open != "" || app.remotePage() != nil || app.remotes.guide != nil {
			t.Fatalf("%s did not return to connections", page)
		}
	}
	for _, id := range remoteItems(app) {
		if strings.Contains(id, "add") {
			t.Fatal("an Add connection command row survived in Connections")
		}
	}
	app.StopRemotes()
}

func TestRemotesPinnedLinkWaitsForOwnerWithoutSecondDecision(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	manager := &fakeRemoteManager{}
	app.SetRemoteManager(manager, remoteconn.Local)
	defer app.StopRemotes()
	runAppCommand(t, app, app.OpenRemotes())
	remoteTypeLink(t, app, "https://laptop.example.ts.net:7340/#pair="+strings.ToUpper(remoteTestPin))
	if len(manager.pairs) != 1 || manager.pairs[0].Pin != remoteTestPin || len(manager.pairing.answers) != 1 || !manager.pairing.answers[0] || len(manager.snapshot.Connections) != 1 {
		t.Fatal("the pinned link did not finish through the owner's decision")
	}
}

// A plain address still requires a local comparison. Refuse once and
// accept once, all in one window.
func TestRemotesInlinePairingJourney(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Recent: map[string][]remoteconn.RecentWorkspace{}}}
	app.SetRemoteManager(manager, remoteconn.Local)
	runAppCommand(t, app, app.OpenRemotes())
	remoteTypeLink(t, app, "https://laptop.example.ts.net:7340/")
	remoteAdd(t, app, remotesscreen.ActionPair)
	if len(manager.pairs) != 1 || app.remotes.add.Phase() != remotesscreen.AddComparing {
		t.Fatal("Pair did not ask to compare the emoji")
	}
	draft := manager.pairs[0]
	if draft.Pin != "" || draft.Connection.URL != "https://laptop.example.ts.net:7340" || draft.Connection.Name != "laptop" || draft.Connection.Fingerprint != "" {
		t.Fatalf("pairing draft %+v", draft.Connection)
	}
	app.paintShellFrame()
	screen := ansi.Strip(app.View().RenderContent())
	for _, text := range []string{"They match", "They don't match", "guitar"} {
		if !strings.Contains(screen, text) {
			t.Fatalf("the comparison does not show %q:\n%s", text, screen)
		}
	}
	first := manager.pairing
	remoteAdd(t, app, remotesscreen.ActionMismatch)
	if len(first.answers) != 1 || first.answers[0] || len(manager.snapshot.Connections) != 0 || app.remotes.add.Phase() != remotesscreen.AddIdle {
		t.Fatal("a mismatch saved the connection or left the comparison")
	}
	// The answer goes to the pairing that asked, once.
	remoteAdd(t, app, remotesscreen.ActionMatch)
	if len(first.answers) != 1 {
		t.Fatal("an answer reached a finished pairing")
	}
	remoteAdd(t, app, remotesscreen.ActionPair)
	second := manager.pairing
	if second == first || app.remotes.add.Phase() != remotesscreen.AddComparing {
		t.Fatal("pairing did not start again")
	}
	remoteAdd(t, app, remotesscreen.ActionMatch)
	if len(second.answers) != 1 || !second.answers[0] {
		t.Fatal("a match did not finish the pairing")
	}
	saved := manager.snapshot.Connections[0]
	if saved.Fingerprint != remoteTestPin || app.remotes.add.Phase() != remotesscreen.AddDone || app.remotes.add.Link() != "" {
		t.Fatalf("paired connection %+v, form %v", saved, app.remotes.add.Phase())
	}
	app.paintShellFrame()
	if screen := ansi.Strip(app.View().RenderContent()); !strings.Contains(screen, "Connected to laptop") || !strings.Contains(screen, "Open a folder") {
		t.Fatalf("the window does not say that it is done:\n%s", screen)
	}
	remoteAdd(t, app, remotesscreen.ActionFolder)
	if app.remotes.open != "" || app.remotes.guide != nil || app.overlayHost.Window(ui.OverlayFilePicker) == nil {
		t.Fatal("Open a folder did not go from the window to the folders of the new computer")
	}
	ids := strings.Join(remoteItems(app), " ")
	if !strings.Contains(ids, "remote:"+saved.ID+":folder") {
		t.Fatalf("the new connection does not offer Open folder: %s", ids)
	}
	if first.canceled != 0 || second.canceled != 0 {
		t.Fatal("an answered pairing was cancelled")
	}
	app.StopRemotes()
}

// A pairing whose form stopped before the emoji arrived ends, so the host's
// window does not wait for nobody.
func TestRemotesPairingNobodyShowsIsCancelled(t *testing.T) {
	app := newTestApp(t)
	manager := &fakeRemoteManager{}
	app.SetRemoteManager(manager, remoteconn.Local)
	runAppCommand(t, app, app.OpenRemotes())
	app.openRemotePage(remotePageAdd)
	app.remotes.add.SetTarget(remoteconn.Connection{ID: "tv", Name: "Hallway", URL: "https://laptop.example.ts.net"})
	_, cmd := app.HandleRemoteMessage(remotesscreen.AddMsg{Target: app.remotes.add, Action: remotesscreen.ActionPair})
	if app.remotes.add.Phase() != remotesscreen.AddConnecting {
		t.Fatal("Pair did not show that it is connecting")
	}
	job := cmd()
	remoteAdd(t, app, remotesscreen.ActionCancel)
	runAppCommand(t, app, func() tea.Msg { return job })
	if len(manager.pairs) != 1 || manager.pairing.canceled != 1 || app.remotes.add.Phase() != remotesscreen.AddIdle {
		t.Fatalf("pairing nobody shows was not cancelled: pairs=%d", len(manager.pairs))
	}
	app.StopRemotes()
}

// Esc in the link field is back: the form closes, the link stays for the next
// time, and the keyboard returns to the sidebar.
func TestRemotesEscLeavesTheFormAndKeepsTheLink(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {48, 32}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			app.SetRemoteManager(&fakeRemoteManager{}, remoteconn.Local)
			runAppCommand(t, app, app.OpenRemotes())
			const link = "https://laptop.example.ts.net:7340/"
			remoteTypeLink(t, app, link)
			window := app.remotes.guide != nil
			if window != (size[0] > 100) {
				t.Fatalf("%v shows a window: %t", size, window)
			}
			press := func(code rune) {
				_, cmd := app.Update(tea.KeyPressMsg{Code: code})
				runAppCommand(t, app, cmd)
				app.paintShellFrame()
			}
			press(tea.KeyEsc)
			want := activitylist.ListID
			if window {
				want = app.activity.list.StartID(0) // the row that opened it
			}
			if focused := app.rootHost.Focused(); focused != want || app.focusTarget() != FocusTree {
				t.Fatalf("Esc left the keyboard on %s, want %s", focused, want)
			}
			if app.remotes.add.Link() != link || app.remotes.open != "" || app.remotes.guide != nil {
				t.Fatal("Esc lost the link or left the form open")
			}
			app.openRemotePage(remotePageAdd)
			app.paintShellFrame()
			if focused := remoteFormFocus(app); app.remotes.add.Link() != link || !activitylist.InPage(focused) {
				t.Fatalf("the form opened again without its link or the keyboard: %s", focused)
			}
			app.StopRemotes()
		})
	}
}

func TestRemotesBadLinkAndKeychainKeepTheForm(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {60, 22}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newFullTestApp(t)
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			manager := &fakeRemoteManager{pairErr: shellport.ErrRemoteIdentityStorage}
			app.SetRemoteManager(manager, remoteconn.Local)
			runAppCommand(t, app, app.OpenRemotes())
			remoteTypeLink(t, app, "laptop.example")
			remoteAdd(t, app, remotesscreen.ActionPair)
			paint := ansi.Strip(app.View().RenderContent())
			if len(manager.pairs) != 0 || !strings.Contains(paint, "not a pairing link") || app.remotes.add.Link() != "laptop.example" {
				t.Fatalf("a bad link reached the manager or lost the draft:\n%s", paint)
			}
			app.remotes.add.Reset()
			remoteTypeLink(t, app, "https://laptop.example.ts.net/#pair="+remoteTestPin)
			if len(manager.pairs) != 1 || manager.pairs[0].AllowFileFallback || app.remotes.add.AllowFileFallback() {
				t.Fatal("the private file was used without consent")
			}
			paint = ansi.Strip(app.View().RenderContent())
			if !strings.Contains(paint, "keychain") || !strings.Contains(paint, "private file") {
				t.Fatalf("the keychain problem does not offer the private file:\n%s", paint)
			}
			app.StopRemotes()
		})
	}
}

func TestRemotesBackendFailureUsesExistingSwitchLifecycle(t *testing.T) {
	rt := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	app := shell.app
	old := app.ws
	manager := &fakeRemoteManager{err: errors.New("destination unavailable")}
	app.SetRemoteManager(manager, "local")
	cmd := app.switchRemoteBackend("other", old.RootPath())
	if manager.attaches != 0 || app.ws != old || app.workspaces.switchIntent == nil {
		t.Fatal("switch did I/O on Update or bypassed existing intent")
	}
	runAppCommand(t, app, cmd)
	if app.ws != old || app.remotes.current != "local" || app.workspaces.switchIntent != nil || manager.attaches != 1 {
		t.Fatal("failed destination disturbed current workspace")
	}
	app.StopRemotes()
}

func TestRemotesBackendDirtyCancelNeverAttaches(t *testing.T) {
	rt := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	app := shell.app
	old := app.ws
	path := switchTestFile(t, old.RootPath(), "dirty.txt", "original")
	ed := liveTestOpen(t, app, path)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.editor.live[ed].topicReady })
	ed.InsertRune('X')
	manager := &fakeRemoteManager{}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.switchRemoteBackend("other", t.TempDir()))
	runAppCommand(t, app, app.drainLiveEditorCommands())
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.editor.dirtyPromptPath != "" || app.workspaces.switchIntent == nil })
	if app.editor.dirtyPromptPath != path || manager.attaches != 0 {
		t.Fatal("dirty decision bypassed")
	}
	switchTestKey(t, app, tea.KeyEsc)
	if app.ws != old || ed.Value() != "Xoriginal" || !ed.IsOpen() || manager.attaches != 0 {
		t.Fatal("cancel lost dirty editor")
	}
	app.StopRemotes()
}

// Opening a recent workspace of another connection switches to it without
// a dialog; the attachment replaces the old one only when it is ready.
func TestRemotesOpenRecentWorkspaceSwitchesToThatComputer(t *testing.T) {
	rt := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	app := shell.app
	old := app.ws
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "other", Name: "Development", URL: "https://dev.example", Fingerprint: remoteTestPin}},
		Recent: map[string][]remoteconn.RecentWorkspace{"other": {{Path: old.RootPath(), Name: "project"}}}}}
	manager.attach = func(ctx context.Context, id, root string) (shellport.Workspace, error) {
		if app.ws != old {
			t.Fatal("old attachment released before destination attach")
		}
		return old.(shellport.Connection).AttachWorkspace(ctx, root)
	}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	remoteClickItem(t, app, "remote:other")
	remoteClickItem(t, app, "remote:other:open:"+old.RootPath())
	if manager.attaches != 1 || app.ws == old || app.remotes.current != "other" || app.workspaces.switchIntent != nil {
		t.Fatal("the recent workspace on the other computer did not open")
	}
	if !strings.Contains(app.remoteBackendName(), "Development") {
		t.Fatalf("backend identity not updated: %s", app.remoteBackendName())
	}
	app.StopRemotes()
}

func TestRemotesRemoveAsksAndStartsOnCancel(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "other", Name: "Development", URL: "https://dev.example", Fingerprint: remoteTestPin}}}}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	remoteClickItem(t, app, "remote:other")
	remoteMenuRun(t, app, "remote:other", "Remove…")
	if top := app.overlayHost.Top(); top == nil || top.ID != remoteRemoveOverlay {
		t.Fatal("Remove did not ask first")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if len(manager.removes) != 0 || app.overlayHost.Window(remoteRemoveOverlay) != nil {
		t.Fatal("Enter did not cancel safely")
	}
	remoteMenuRun(t, app, "remote:other", "Remove…")
	app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if strings.Join(manager.removes, ",") != "other" {
		t.Fatalf("removed %v", manager.removes)
	}
	app.StopRemotes()
}

// A connection that an older Crude saved for SSH needs a new pairing; its
// row offers that, and pairing it again keeps its name.
func TestRemotesUnpairedConnectionPairsAgain(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "build", Name: "Build server"}}}}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	for _, item := range app.remoteConnectionItems() {
		if item.ID == "remote:build" && (item.Detail != "pair again" || item.DetailTone != ui.ColorWarning || item.Foldable) {
			t.Fatalf("unpaired row %+v", item)
		}
	}
	if ids := strings.Join(remoteItems(app), " "); strings.Contains(ids, "build:folder") {
		t.Fatalf("an unpaired connection offered to connect: %s", ids)
	}
	remoteClickItem(t, app, "remote:build")
	if app.remotes.open != remotePageAdd || app.remotes.add.Target().ID != "build" {
		t.Fatal("a click on it did not open the form for this connection")
	}
	app.paintShellFrame()
	_, cmd := app.Update(tea.PasteMsg{Content: "https://build.example/#pair=" + remoteTestPin})
	runAppCommand(t, app, cmd)
	if len(manager.pairs) != 1 || manager.pairs[0].Connection.ID != "build" || manager.pairs[0].Connection.Name != "Build server" {
		t.Fatalf("pairing again lost the connection: %+v", manager.pairs)
	}
	app.StopRemotes()
}

// Open folder on another computer uses the shared folder picker on that
// computer; choosing a folder opens it there.
func TestRemotesOpenFolderBrowsesTheOtherComputer(t *testing.T) {
	rt := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, rt, t.TempDir())
	app := shell.app
	old := app.ws
	var opened string
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "srv", Name: "Server", URL: "https://srv.example", Fingerprint: remoteTestPin}}}}
	manager.attach = func(ctx context.Context, id, root string) (shellport.Workspace, error) {
		opened = id + ":" + root
		return old.(shellport.Connection).AttachWorkspace(ctx, old.RootPath())
	}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	remoteClickItem(t, app, "remote:srv")
	remoteClickItem(t, app, "remote:srv:folder")
	if app.remoteFoldersFor(app.FilePicker) == nil || app.overlayHost.Window(ui.OverlayFilePicker) == nil {
		t.Fatal("Open folder did not show the picker on the other computer")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(manager.folders.browsedPaths()) >= 2 && !app.FilePicker.AsyncDirectoryLoading() && app.FilePicker.Current() == "/home/sysadmin"
	})
	if browsed := manager.folders.browsedPaths(); browsed[0] != "." || browsed[1] != "/home/sysadmin" {
		t.Fatalf("browsed %v", browsed)
	}
	runAppCommand(t, app, app.FilePicker.ConfirmSelection().Cmd)
	if opened != "srv:/home/sysadmin" || app.remotes.current != "srv" {
		t.Fatalf("the chosen folder opened as %q on %s", opened, app.remotes.current)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return manager.folders.closedCount() == 1 })
	app.StopRemotes()
}

// Test connection says in plain words that the computer answered, without
// the internal state and carrier names.
func TestRemotesTestConnectionSaysTheComputerAnswered(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{{ID: "other", Name: "Development", URL: "https://dev.example", Fingerprint: remoteTestPin}}}}
	app.SetRemoteManager(manager, "local")
	runAppCommand(t, app, app.OpenRemotes())
	remoteClickItem(t, app, "remote:other")
	remoteMenuRun(t, app, "remote:other", "Test the connection")
	frame := frameText(app)
	if !strings.Contains(frame, "Development answered.") || strings.Contains(frame, "connected · web") {
		t.Fatalf("Test connection result is not plain:\n%s", frame)
	}
	if got := remoteTestText("Development", shellport.RemoteStatus{State: "connected", Carrier: "web", RTT: 238 * time.Millisecond}); got != "Development answered in 238 ms." {
		t.Fatalf("measured result %q", got)
	}
	app.StopRemotes()
}
