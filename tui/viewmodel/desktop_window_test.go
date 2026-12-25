package viewmodel

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"crude/internal/fileuri"
	"crude/tui/viewstate"
	"crude/tui/window"
)

func TestDesktopWindowRestoresSelectionOnSameCore(t *testing.T) {
	root := t.TempDir()
	path := writePaneFile(t, root, "spaced name.go", "package sample\n")
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:9")
	first := newRemoteJourneyShell(t, runtime, root)
	second := newRemoteJourneyShell(t, runtime, root)
	src, dst := first.app, second.app
	runAppCommand(t, src, src.openPaneFilesChecked(t.Context(), []string{path}, src.Win.ActiveGroup(), true))
	if src.EditorState.Editor == nil {
		t.Fatal("source file did not open")
	}
	src.EditorState.Editor.SelectOffsets(14, 8)
	src.ConfigureDesktopWindows(func(context.Context, WindowTarget) error { return nil }, WindowTarget{}, nil)
	target := src.windowTarget(src.Win.ActiveTab().ID, "")
	if target.File == "" {
		t.Fatal("a saved local file did not offer a desktop window")
	}
	accepted := false
	dst.ConfigureDesktopWindows(nil, target, func() error { accepted = true; return nil })
	dst.SetLaunchFile(target.File, false)
	dst.installViewMemory(viewstate.Memory{})
	runAppCommand(t, dst, dst.drainLiveEditorCommands())
	if !accepted || dst.EditorState.Editor == nil || dst.Win.ActiveTab().Resource.ID != target.File {
		t.Fatalf("destination did not open and acknowledge %q", target.File)
	}
	if a, b := dst.EditorState.Editor.CaretOffsets(); a != 14 || b != 8 {
		t.Fatalf("selection changed on transfer: %d..%d", a, b)
	}
	if src.EditorState.Editor == dst.EditorState.Editor {
		t.Fatal("the two shells share a mutable editor")
	}
}

func TestDesktopWindowAgentKeepsItsSessionAndPrivateDraft(t *testing.T) {
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:9")
	first := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, first)
	app := first.app
	app.ConfigureDesktopWindows(func(context.Context, WindowTarget) error { return nil }, WindowTarget{}, nil)
	tab := app.Win.ActiveTab().ID
	target := app.windowTarget(tab, "")
	if target.Agent != id || target.File != "" {
		t.Fatal("agent tab lost its identity")
	}
	app.composer.input.SetInput("a private unsent draft")
	if app.windowTarget(tab, "").Root != "" {
		t.Fatal("a draft must stay in this shell")
	}
	second := newRemoteJourneyShell(t, runtime, root)
	dst := second.app
	remoteJourneyUntil(t, []remoteJourneyShell{first, second}, func() bool {
		return dst.ws.AgentMgr().Node(id) != nil
	})
	dst.minimizeAgent(id)
	ready := false
	dst.ConfigureDesktopWindows(nil, target, func() error { ready = true; return nil })
	runAppCommand(t, dst, dst.acceptDesktopWindow())
	runAppCommand(t, dst, dst.acceptDesktopWindow())
	if !ready || dst.activeAgentTabID() != id || dst.ActiveSession == nil || dst.ActiveSession.SessionID != app.ActiveSession.SessionID ||
		dst.composer.input.Value() != "" || app.composer.input.Value() != "a private unsent draft" {
		t.Fatal("window switch lost the session or shared the draft")
	}
}

func TestDesktopWindowKittyExportRequiresCapturedCopyGesture(t *testing.T) {
	app, _ := treeActionsApp(t)
	app.viewer.nativeDrops = true
	x, y := editorTreePoint(t, app, "notes.txt")
	for _, step := range []string{"request only", "no modifier", "cancel", "ssh", "copy", "motion cell", "outside grid"} {
		startX := x
		switch step {
		case "motion cell":
			// Kitty reports the drag threshold crossing, not the mouse down.
			startX += 3
		case "outside grid":
			startX = app.width
		}
		request := uv.UnknownOscEvent(fmt.Sprintf("\x1b]72;t=o:x=%d:y=%d\x1b\\", startX, y))
		app.viewer.ssh = step == "ssh"
		var reply string
		send := func(msg tea.Msg) {
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd, func(msg tea.Msg) {
				if raw, ok := msg.(tea.RawMsg); ok {
					reply += raw.Msg.(string)
				}
			})
		}
		if step != "request only" {
			mod := tea.ModAlt
			if step == "no modifier" {
				mod = 0
			}
			send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
			send(tea.MouseMotionMsg{X: x + 3, Y: y, Button: tea.MouseLeft, Mod: mod})
			if step == "copy" && !app.tree.screen.Dragging() {
				t.Fatal("Alt+drag did not capture the file row")
			}
			if step == "cancel" {
				send(tea.KeyPressMsg{Code: tea.KeyEsc})
			}
		}
		send(request)
		if step == "copy" || step == "motion cell" {
			uri := fileuri.FromPath(app.chatFilePath("notes.txt"))
			if !strings.Contains(reply, "t=o:o=1;text/uri-list") || !strings.Contains(reply, base64.StdEncoding.EncodeToString([]byte(uri+"\r\n"))) || !strings.HasSuffix(reply, "\x1b]72;t=P:x=-1\x1b\\") || app.tree.screen.Dragging() {
				t.Fatalf("no native copy of the pressed file: %q", reply)
			}
		} else if reply != "" {
			t.Fatalf("%s leaked a path: %q", step, reply)
		}
		send(tea.KeyPressMsg{Code: tea.KeyEsc})
	}
	requireFile(t, app.chatFilePath("notes.txt"), "notes")
}

func TestDesktopWindowTabGesture(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	paths := openEditorTabs(t, app, "stay.go", "outside.go")
	_ = app.View()
	tab := app.Win.ActiveTab().ID
	group := app.Win.ActiveGroup()
	paneJourneyDrag(t, app, tab, 65, 0)
	if got := app.dragGhost().Intent; got != "Open in window" {
		t.Fatalf("no window preview at the header: %q", got)
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
	treeRelease(t, app, 65, 0)
	if app.Win.GroupOf(tab) != group {
		t.Fatal("escape detached the tab")
	}
	paneJourneyDrag(t, app, tab, 65, 0)
	treeRelease(t, app, 65, 0)
	if !app.Win.IsFloating(app.Win.GroupOf(tab)) {
		t.Fatal("the tab did not move to a window")
	}
	app.moveTabToMainTabs(tab)
	_ = app.View()
	var got WindowTarget
	failure := errors.New("no window")
	app.ConfigureDesktopWindows(func(_ context.Context, target WindowTarget) error {
		got = target
		return failure
	}, WindowTarget{}, nil)
	for _, action := range []string{"failure", "changed", "accepted"} {
		paneJourneyDrag(t, app, tab, 66, 0)
		_, cmd := app.Update(tea.MouseReleaseMsg{X: 66, Y: 0, Button: tea.MouseLeft})
		if app.Win.TabByID(tab) == nil {
			t.Fatal("source removed before handoff")
		}
		if action == "changed" {
			app.focusMainGroup(group)
			app.Win.SwitchTo(app.Win.IndexOf(app.Win.TabByTitle(app.editorTabTitle(paths[0])).ID))
			app.handleTabSwitch()
		}
		runAppCommand(t, app, cmd)
		if got.Root != ws.RootPath || got.File != paths[1] {
			t.Fatalf("wrong destination: %+v", got)
		}
		if (app.Win.TabByID(tab) == nil) != (action == "accepted") {
			t.Fatalf("incorrect source after %s", action)
		}
		failure = nil
		if action == "changed" {
			app.Win.SwitchTo(app.Win.IndexOf(tab))
			app.handleTabSwitch()
		}
		_ = app.View()
	}
	if app.Win.ActiveTab().Resource.ID != paths[0] || len(app.Win.GroupIDs()) != 1 {
		t.Fatal("another tab or pane changed")
	}
}

func TestDesktopWindowKeepsDirtyDocument(t *testing.T) {
	app, _ := newRealShellApp(t)
	paneJourneySize(app, 120, 34)
	openEditorTabs(t, app, "dirty.go")
	app.ConfigureDesktopWindows(func(context.Context, WindowTarget) error {
		t.Fatal("attempted to reopen an unsaved file from disk")
		return nil
	}, WindowTarget{}, nil)
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'X', Text: "X"})
	runAppCommand(t, app, cmd)
	_ = app.View()
	ed, id := app.EditorState.Editor, app.Win.ActiveTab().ID
	if !ed.Modified() {
		t.Fatal("expected dirty editor")
	}
	paneJourneyDrag(t, app, id, 42, 0)
	treeRelease(t, app, 42, 0)
	if !app.Win.IsFloating(app.Win.GroupOf(id)) || app.EditorState.Editor != ed || !ed.Modified() {
		t.Fatal("dirty editor lost on detach")
	}
}

func TestDesktopWindowTreeReleaseNeedsPreview(t *testing.T) {
	app, root := treeActionsApp(t)
	var opened []WindowTarget
	app.ConfigureDesktopWindows(func(_ context.Context, target WindowTarget) error {
		opened = append(opened, target)
		return nil
	}, WindowTarget{}, nil)
	treeDrag(t, app, "notes.txt", 58, 0)
	treeRelease(t, app, 58, 15)
	if len(opened) != 0 {
		t.Fatal("a stale preview started a shell")
	}
	treeDrag(t, app, "notes.txt", 58, 0)
	treeRelease(t, app, 58, 0)
	if len(opened) != 1 || opened[0].Root != root || opened[0].File != app.chatFilePath("notes.txt") {
		t.Fatalf("wrong window: %+v", opened)
	}
	requireFile(t, opened[0].File, "notes")
	if app.Win.TabByTitle(app.editorTabTitle(opened[0].File)) != nil {
		t.Fatal("tree drag also created a tab here")
	}
}

func TestDesktopWindowOnlyAcknowledgesTheRequestedTab(t *testing.T) {
	app, ws := newRealShellApp(t)
	paths := openEditorTabs(t, app, "left.go", "right.go")
	acks := 0
	app.ConfigureDesktopWindows(nil, WindowTarget{Root: ws.RootPath, File: paths[0]}, func() error { acks++; return nil })
	runAppCommand(t, app, app.acceptDesktopWindow())
	if acks != 0 {
		t.Fatal("another document acknowledged the transfer")
	}
	left := app.Win.TabByTitle(app.editorTabTitle(paths[0]))
	app.Win.SwitchTo(app.Win.IndexOf(left.ID))
	app.handleTabSwitch()
	runAppCommand(t, app, app.acceptDesktopWindow())
	runAppCommand(t, app, app.acceptDesktopWindow())
	if acks != 1 || app.Win.ActiveTab().Resource.Kind != window.ResourceDocument {
		t.Fatalf("got %d acknowledgements", acks)
	}
}
