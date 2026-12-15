package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"crude/tui/chatprojection"
	"crude/tui/editor"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/workspace"
)

func newInputContractEditorApp(t *testing.T, names ...string) (*App, []string) {
	t.Helper()
	dir := t.TempDir()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	restrictSyntheticFixture(t, app, dir)
	app.launcher.screen = nil
	app.editor.buffers = editor.NewBufferManager()

	paths := make([]string, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.openEditorTab(path); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return app, paths
}

func contextMenuItem(st *ui.ContextMenuState, label string) (ui.ContextMenuItem, bool) {
	if st == nil {
		return ui.ContextMenuItem{}, false
	}
	for _, section := range st.Sections {
		for _, item := range section.Items {
			if item.Label == label {
				return item, true
			}
		}
	}
	return ui.ContextMenuItem{}, false
}

func TestInputContractsFocusChatTypesIntoInputWithEditorOpen(t *testing.T) {
	app, _ := setupChatRoutingApp(t, 3, []chatprojection.MessageRow{{
		ID: "m1", Lines: []string{"assistant reply"},
	}})
	path := filepath.Join(t.TempDir(), "main.go")
	ed := editor.NewPreview(app.Theme, path, "package main\n", 1)
	app.EditorState.Editor = ed
	app.EditorState.ActiveView = path
	beforeEditor := ed.Value()

	app.setFocusInput()
	if app.focusTarget() != FocusInput {
		t.Fatalf("focusTarget=%v want FocusInput", app.focusTarget())
	}
	app.composer.input.ClearInput()
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'x', Text: "x"})

	if got := app.composer.input.Value(); got != "x" {
		t.Fatalf("explicit Focus Chat typing reached input=%q want x", got)
	}
	if got := ed.Value(); got != beforeEditor {
		t.Fatalf("explicit Focus Chat mutated editor: got %q want %q", got, beforeEditor)
	}
}

func TestInputContractsCtrlWUsesDirtySafeEditorClose(t *testing.T) {
	t.Run("clean tab closes", func(t *testing.T) {
		app, paths := newInputContractEditorApp(t, "clean.go")
		_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
		if _, ok := app.EditorState.Tabs[paths[0]]; ok {
			t.Fatal("Ctrl+W left the clean editor tab open")
		}
		if app.editor.dirtyPromptPath != "" {
			t.Fatalf("clean close opened dirty prompt for %q", app.editor.dirtyPromptPath)
		}
	})

	t.Run("dirty tab prompts", func(t *testing.T) {
		app, paths := newInputContractEditorApp(t, "dirty.go")
		app.EditorState.Editor.InsertRune('x')
		if !app.EditorState.Editor.Modified() {
			t.Fatal("precondition: editor should be dirty")
		}

		_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
		if _, ok := app.EditorState.Tabs[paths[0]]; !ok {
			t.Fatal("Ctrl+W destroyed a dirty tab before confirmation")
		}
		if app.editor.dirtyPromptPath != paths[0] {
			t.Fatalf("dirty prompt path=%q want %q", app.editor.dirtyPromptPath, paths[0])
		}
		if app.overlayHost.Window(ui.OverlayDirtyClose) == nil {
			t.Fatal("Ctrl+W did not open the dirty-close prompt")
		}
	})
}

func TestInputContractsGlobalTabSwitchWorksFromEditor(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "first.go", "second.go")
	if app.focusTarget() != FocusEditor || app.EditorState.ActiveView != paths[1] {
		t.Fatalf("precondition: focus=%v active=%q", app.focusTarget(), app.EditorState.ActiveView)
	}

	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: '[', Mod: tea.ModCtrl})
	if got := app.EditorState.ActiveView; got != paths[0] {
		t.Fatalf("Ctrl+[ active=%q want %q", got, paths[0])
	}
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl})
	if got := app.EditorState.ActiveView; got != paths[1] {
		t.Fatalf("Ctrl+] active=%q want %q", got, paths[1])
	}
}

func TestInternationalSymbolShortcutPrefersLogicalBinding(t *testing.T) {
	app, paths := newInputContractEditorApp(t, "first.go", "second.go", "third.go")
	// Ghostty on French AZERTY reports $ as the logical key at the ]
	// position. With no Ctrl+$ action, the physical ] selects the next tab.
	_, _ = app.Update(decodeShortcutPress(t, &uv.EventDecoder{}, "\x1b[36::93;5u"))
	if got := app.EditorState.ActiveView; got != paths[0] {
		t.Fatalf("French Ctrl+] left tab %q active, want %q", got, paths[0])
	}
	// When both candidates are bound, the logical binding must win even
	// though the terminal also reports an alternate physical symbol.
	_, _ = app.Update(tea.KeyPressMsg{Code: ']', BaseCode: '[', Mod: tea.ModCtrl})
	if got := app.EditorState.ActiveView; got != paths[1] {
		t.Fatalf("logical Ctrl+] selected %q; want %q", got, paths[1])
	}
}

func TestInputContractsPasteStaysWithFocusedRootControl(t *testing.T) {
	t.Run("launcher search", func(t *testing.T) {
		app, screen := setupLauncherRoutingApp(t, nil)
		app.composer.input.SetInput("chat-sentinel")
		_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: '/', Text: "/"})
		if !screen.FilterActive() {
			t.Fatal("precondition: launcher filter is not active")
		}

		_, _ = app.dispatchPasteMsg(tea.PasteMsg{Content: "workspace"})
		if got := screen.Query(); got != "workspace" {
			t.Fatalf("launcher query=%q want workspace", got)
		}
		if got := app.composer.input.Value(); got != "chat-sentinel" {
			t.Fatalf("launcher paste leaked into chat input: %q", got)
		}
	})

	t.Run("tree filter", func(t *testing.T) {
		app, model, _ := setupTreeRoutingApp(t)
		app.composer.input.SetInput("chat-sentinel")
		app.FocusStack.Clear()
		app.FocusStack.Push(FocusTree)
		_ = model.EnterFilterMode()
		app.paintShellFrame()
		app.rootHost.Focus(shelltree.FilterID)

		_, _ = app.dispatchPasteMsg(tea.PasteMsg{Content: "main"})
		if got := model.Filter(); got != "main" {
			t.Fatalf("tree filter=%q want main", got)
		}
		if got := app.composer.input.Value(); got != "chat-sentinel" {
			t.Fatalf("tree paste leaked into chat input: %q", got)
		}
	})
}

func TestInputContractsEditorMenuHasNoNoopFormatSelection(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "selection.go")
	ed := app.EditorState.Editor
	item, ok := contextMenuItem(app.buildEditorContextMenu(tea.Mouse{}), "Format selection")
	if ok && !item.Disabled {
		t.Fatal("no selection must not expose an enabled formatting action")
	}
	ed.SetSelection(0, 0, 0, 7)
	before := ed.Value()
	item, ok = contextMenuItem(app.buildEditorContextMenu(tea.Mouse{}), "Format selection")
	if !ok || item.Disabled || item.Action == nil {
		t.Fatal("selected text has no formatting entry")
	}
	messages := make(chan tea.Msg, 1)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	item.Action()
	select {
	case msg := <-messages:
		runAppCommand(t, app, func() tea.Msg { return msg })
	case <-time.After(5 * time.Second):
		t.Fatal("menu did not dispatch its action")
	}
	explained := false
	for _, notice := range app.ws.Status().Notifications(true) {
		explained = explained || strings.Contains(notice.Summary, "Selection formatting needs")
	}
	if !explained || ed.Value() != before {
		t.Fatal("missing server must produce useful feedback without changing source")
	}
}

func TestInputContractsCtrlCCopiesActiveChatSelection(t *testing.T) {
	app := newFullTestApp(t)
	screen, host, localX := setupCapturedChatSelection(t, app, 2, []chatprojection.MessageRow{{
		ID: "m1", Lines: []string{"hello world"},
	}})
	host.Handle(tea.MouseMotionMsg{
		X:      app.chat.rect.X + localX + 5,
		Y:      app.chat.rect.Y,
		Button: tea.MouseLeft,
	})
	if !screen.HasActiveSelection() || screen.SelectedText() == "" {
		t.Fatal("precondition: chat selection is empty")
	}

	_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("Ctrl+C on an active chat-message selection did not emit a copy command")
	}
	if host.HasPointerCapture() || screen.HasActiveSelection() {
		t.Fatal("Ctrl+C should finish capture and clear the copied chat selection")
	}
}

func TestInputContractsShortcutMetadataAndHelpStayConsistent(t *testing.T) {
	reg := ui.DefaultRegistry()

	if cancel := reg.Get("input.cancel"); cancel == nil || cancel.Label != "Cancel" {
		t.Fatalf("input.cancel metadata=%#v want Label Cancel", cancel)
	}
	for key, want := range map[tea.KeyPressMsg]ui.ActionID{
		{Code: 'o', Mod: tea.ModCtrl}: "pane.open-file",
		{Code: 'p', Mod: tea.ModCtrl}: "file.attach",
	} {
		if match := reg.MatchGlobal(key); match == nil || match.ID != want {
			t.Fatalf("%s global match=%#v want %s", key.String(), match, want)
		}
	}
	// The editor keeps Ctrl+Alt+O; Open File must not claim it globally.
	if match := reg.MatchGlobal(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl | tea.ModAlt}); match != nil && match.ID == "pane.open-file" {
		t.Fatal("Ctrl+Alt+O opened Open File instead of reaching the editor")
	}
	ctrlW := tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}
	if match := reg.MatchGlobal(ctrlW); match == nil || match.ID != "file.close" {
		t.Fatalf("Ctrl+W global match=%#v want file.close", match)
	}
	for key, want := range map[tea.KeyPressMsg]ui.ActionID{
		{Code: '[', Mod: tea.ModCtrl}: "tabs.previous",
		{Code: ']', Mod: tea.ModCtrl}: "tabs.next",
	} {
		if match := reg.MatchGlobal(key); match == nil || match.ID != want {
			t.Fatalf("%s global match=%#v want %s", key.String(), match, want)
		}
	}

	app, _ := newInputContractEditorApp(t, "menu.go")
	app.paintShellFrame()
	closeLocalX := app.panes.tabs.TabsControl().CloseLocalX(0)
	if closeLocalX < 0 {
		t.Fatal("could not resolve tab geometry")
	}
	menu := app.buildTabBarContextMenu(tea.Mouse{X: app.tabBarRailCol() + closeLocalX, Y: 3})
	closeItem, ok := contextMenuItem(menu, "Close this tab")
	if !ok {
		t.Fatal("tab context menu has no Close tab action")
	}
	for _, id := range []ui.ActionID{"file.close", "editor.close"} {
		want := ui.FormatShortcut(reg.HintFor(id))
		if want == "" || !strings.Contains(closeItem.Detail, want) {
			t.Fatalf("Close tab detail=%q missing registry hint %q (%s)", closeItem.Detail, want, id)
		}
	}
}

func TestInputContractsCtrlPOpensAttachFileGlobally(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "attach.go")
	if app.focusTarget() != FocusEditor {
		t.Fatalf("precondition: focus=%v want editor", app.focusTarget())
	}

	// Without an agent there is no prompt to attach to: say so, open nothing.
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if app.FilePicker != nil && app.FilePicker.IsOpen() {
		t.Fatal("Ctrl+P opened Attach File with no prompt to attach to")
	}
	app.ActiveSession = workspace.NewSession("attach-session", t.TempDir(), nil, stubLogger{})
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if app.FilePicker == nil || app.OverlayState.Current() != ModeFilePicker {
		t.Fatalf("Ctrl+P did not open Attach File: picker=%v mode=%v", app.FilePicker != nil, app.OverlayState.Current())
	}
}
