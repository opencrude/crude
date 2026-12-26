package viewmodel

import (
	"context"
	"encoding/base64"
	"errors"
	uv "github.com/charmbracelet/ultraviolet"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clipboard"
	"crude/tui/editor"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/workspace"
)

func TestEditorCopyToCustomAccount(t *testing.T) {
	for _, name := range []string{"headless", "wayland", "menu"} {
		t.Run(name, func(t *testing.T) {
			app, _, _ := newSettingsPromptApp(t)
			t.Cleanup(app.StopAsyncIO)
			t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
				terminalRead: name == "wayland",
				read:         func(clipboard.Format) []byte { return nil },
				writeText:    func(string) error { return errors.New("no desktop clipboard") },
			}))
			page, _ := app.openSettingsPage(settingsui.PageAccounts, "")
			page.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.begin-add"})
			page.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: "connect/custom"})
			app.View()
			ed := editableClipboardFixture(t, app, "connection.txt")
			app.bindEditorClipboard(ed)
			for _, field := range []struct{ id, label, text string }{
				{"account-endpoint", "Server address", "http://localhost:9000/v1"},
				{"api-key", "API key", "example-credential"},
			} {
				ed.HandleEvent(tea.PasteMsg{Content: field.text})
				ed.HandleEvent(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
				runAppCommand(t, app, ed.HandleEvent(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}))
				if name == "menu" {
					x, y, ok := presentedTextAt(app, field.label)
					if !ok {
						t.Fatalf("missing %s", field.label)
					}
					rowJourneyClick(t, app, x, y, tea.MouseRight)
					if field.id == "api-key" && (!menuItem(t, app.LastContextMenu, "Copy").Disabled ||
						!menuItem(t, app.LastContextMenu, "Cut").Disabled) {
						t.Fatal("the API key allows clipboard export")
					}
					chooseMenuItem(t, app, "Paste")
				} else {
					page.FocusField(field.id)
					app.View()
					_, cmd := app.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
					if cmd == nil {
						t.Fatalf("%s dropped Ctrl+V", field.id)
					}
					runAppCommand(t, app, cmd)
				}
				app.View()
				if page.Model().ValueForTest(page.Model().SelectedCategory(), field.id) != field.text {
					t.Errorf("%s did not receive the selected editor text", field.id)
				}
			}
		})
	}
}

func TestClipboardEditorCopyThenComposerPaste(t *testing.T) {
	copyKey := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	pasteKey := tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}
	for _, unavailable := range []bool{false, true} {
		name := "system"
		if unavailable {
			name = "terminal-only"
		}
		t.Run(name, func(t *testing.T) {
			app := setupChatInputApp(t, 100, 30, false)
			wsOf(app).Logger = stubLogger{}
			activatePasteSession(app, workspace.NewSession("clipboard-transfer", t.TempDir(), nil, stubLogger{}))
			t.Cleanup(app.StopAsyncIO)
			value := "old clipboard contents"
			t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
				// X11 owners can return their text even for an image request.
				read: func(clipboard.Format) []byte {
					if !unavailable {
						return []byte(value)
					}
					return nil
				},
				writeText: func(text string) error {
					if unavailable {
						return errors.New("no desktop clipboard")
					}
					value = text
					return nil
				},
			}))
			first := editableClipboardFixture(t, app, "first.txt")
			second := editableClipboardFixture(t, app, "second.txt")
			for _, source := range []struct {
				editor *editor.Editor
				text   string
			}{{first, "first file"}, {second, "second file"}} {
				app.bindEditorClipboard(source.editor)
				source.editor.HandleEvent(tea.PasteMsg{Content: source.text})
				source.editor.HandleEvent(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
			}
			for _, source := range []struct {
				editor *editor.Editor
				text   string
			}{{first, "first file"}, {second, "second file"}, {first, "first file"}} {
				app.EditorState.Editor = source.editor
				_, copyCmd := app.dispatchEditorKey(copyKey)
				if copyCmd == nil {
					t.Fatal("editor copy returned no command")
				}
				// The next key may be handled before Bubble Tea starts the copy
				// command. Admission must already know what text was copied.
				app.composer.input.SetInput("")
				_, pasteCmd := app.dispatchChatKey(pasteKey, nil)
				runAppCommand(t, app, pasteCmd)
				if got := app.composer.input.Value(); got != source.text {
					t.Fatalf("composer pasted %q; want %q from the selected file", got, source.text)
				}
				runAppCommand(t, app, copyCmd)
			}
		})
	}
}

func TestClipboardKeepsInterleavedCopiesAndPastes(t *testing.T) {
	app := newTestApp(t)
	t.Cleanup(app.StopAsyncIO)
	target := editableClipboardFixture(t, app, "target.txt")
	app.EditorState.Editor = target

	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	var text string
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		read: func(clipboard.Format) []byte { return []byte(text) },
		writeText: func(value string) error {
			if value == "previous" {
				close(started)
				<-release
			}
			text = value
			return nil
		},
	}))

	first := app.clipboardCopyCommand("previous")
	select {
	case <-started: // Keep both succeeding copies queued at the same time.
	case <-time.After(5 * time.Second):
		t.Fatal("clipboard worker did not start the first copy")
	}
	copyAlpha := app.clipboardCopyCommand("alpha")
	pasteAlpha := app.beginEditorClipboardPaste(target)
	copyBeta := app.clipboardCopyCommand("beta")
	pasteBeta := app.beginEditorClipboardPaste(target)
	close(release)

	// Bubble Tea may deliver the last notification first. Both pastes must
	// already have captured their own values, and each applies only once.
	runAppCommand(t, app, pasteBeta)
	for _, cmd := range []tea.Cmd{first, copyAlpha, pasteAlpha, copyBeta} {
		runAppCommand(t, app, cmd)
	}
	if got := target.Value(); got != "alphabeta" {
		t.Fatalf("pasted %q; want each clipboard value in gesture order", got)
	}
}

// A Wayland desktop without wl-clipboard cannot be read safely: XWayland's
// copy can hold an older entry. Ctrl+V names the package to install instead.
func TestPasteNamesTheMissingClipboardTool(t *testing.T) {
	for _, operation := range []clipboardAsyncOperation{clipboardAsyncPasteInputText, clipboardAsyncPasteInputImageFirst, clipboardAsyncPasteNative} {
		result := executeClipboardAsyncRequest(clipboardAsyncBackend{
			read:        func(clipboard.Format) []byte { return nil },
			missingTool: func() string { return "wl-clipboard" },
		}, clipboardAsyncRequestMsg{operation: operation})
		if !errors.Is(result.operationErr, errClipboardRead) || result.missingTool != "wl-clipboard" {
			t.Fatalf("operation %d: err=%v tool=%q", operation, result.operationErr, result.missingTool)
		}
	}
	if got := ui.ClipboardReadUnavailable("wl-clipboard"); !strings.HasPrefix(got, "Install wl-clipboard to paste with Ctrl+V, or paste with your terminal's ") {
		t.Fatalf("message = %q", got)
	}
}

// The terminal owns the current Wayland selection. Ctrl+V must read it when
// wl-paste is absent, ignore unsolicited replies and keep the initiating draft.
func TestWaylandPasteWithoutHelperUsesTerminalSelection(t *testing.T) {
	app := setupChatInputApp(t, 100, 30, false)
	wsOf(app).Logger = stubLogger{}
	activatePasteSession(app, workspace.NewSession("wayland", t.TempDir(), nil, stubLogger{}))
	t.Cleanup(app.StopAsyncIO)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{terminalRead: true, read: func(clipboard.Format) []byte { return nil }, missingTool: func() string { return "wl-clipboard" }}))
	answer := func(selection, text string) {
		raw := []byte("\x1b]52;" + selection + ";" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\")
		d := uv.EventDecoder{}
		n, e := d.Decode(raw)
		event, ok := e.(uv.ClipboardEvent)
		if !ok || n != len(raw) {
			t.Fatalf("not a terminal reply: %T", e)
		}
		app.Update(tea.ClipboardMsg(event))
	}
	answer("c", "unsolicited")
	if app.composer.input.Value() != "" {
		t.Fatal("accepted unsolicited paste")
	}
	start := func() clipboardAsyncResultMsg {
		_, cmd := app.dispatchChatKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}, nil)
		if cmd == nil {
			t.Fatal("paste key was ignored")
		}
		query, ok := cmd().(clipboardAsyncResultMsg)
		if !ok || query.terminalQuery == nil {
			t.Fatal("did not query the terminal")
		}
		if msg := app.FilterTerminalClipboard(app, query.terminalQuery); reflect.TypeOf(msg) != reflect.TypeOf(tea.ReadClipboard()) {
			t.Fatalf("wrong terminal operation %T", msg)
		}
		return query
	}
	query := start()
	answer("p", "old primary selection")
	answer("c", "new\r\nselection")
	runAppCommand(t, app, app.clipboardAsyncCommand(query.request))
	if got := app.composer.input.Value(); got != "new\nselection" {
		t.Fatalf("wrong clipboard text: %q", got)
	}
	query = start()
	app.workspaces.switchGen.Add(1)
	answer("c", "wrong workspace")
	runAppCommand(t, app, app.clipboardAsyncCommand(query.request))
	if strings.Contains(app.composer.input.Value(), "wrong workspace") {
		t.Fatal("late reply reached a different workspace")
	}
}

func TestUnconsumedTerminalPasteDoesNotHoldShutdown(t *testing.T) {
	app := newTestApp(t)
	s := asyncIOStateFor(app)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{terminalRead: true, read: func(clipboard.Format) []byte { return nil }, missingTool: func() string { return "wl-clipboard" }}))
	r := app.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncPasteInputText})
	if msg := <-r.result; msg.terminalQuery == nil {
		t.Fatal("no pending read")
	}
	app.StopAsyncIO()
	select {
	case <-s.clipboardWorkerDone:
	default:
		t.Fatal("worker outlived shutdown")
	}
}

func TestSSHExplicitPasteQueriesOnlyTheTerminal(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "synthetic")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	app := setupChatInputApp(t, 100, 30, false)
	wsOf(app).Logger = stubLogger{}
	activatePasteSession(app, workspace.NewSession("ssh", t.TempDir(), nil, stubLogger{}))
	t.Cleanup(app.StopAsyncIO)
	// Keep this test isolated even on a desktop or with broken SSH detection.
	b := asyncIOStateFor(app).clipboardBackend
	b.read = func(clipboard.Format) []byte { return nil }
	b.missingTool = nil
	b.tmuxPaste = nil
	t.Cleanup(installAsyncClipboardBackendForTest(app, b))
	for _, op := range []clipboardAsyncOperation{clipboardAsyncReadText, clipboardAsyncPasteInputImage} {
		r := app.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: op})
		if (<-r.result).terminalQuery != nil {
			t.Fatal("implicit read or image gesture asked for remote text")
		}
	}
	start := func() clipboardAsyncResultMsg {
		t.Helper()
		_, cmd := app.dispatchChatKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}, nil)
		query := cmd().(clipboardAsyncResultMsg)
		if query.terminalQuery == nil || reflect.TypeOf(app.FilterTerminalClipboard(app, query.terminalQuery)) != reflect.TypeOf(tea.ReadClipboard()) {
			t.Fatal("explicit paste did not request the terminal clipboard")
		}
		return query
	}
	q := start()
	var d uv.EventDecoder
	_, event := d.Decode([]byte("\x1b]52;;b25lDQp0d28=\x07"))
	app.Update(tea.ClipboardMsg(event.(uv.ClipboardEvent)))
	runAppCommand(t, app, app.clipboardAsyncCommand(q.request))
	if got := app.composer.input.Value(); got != "one\ntwo" {
		t.Fatalf("tmux response gave %q", got)
	}
	q = start()
	_, cmd := app.Update(tea.PasteMsg{Content: "!"})
	runAppCommand(t, app, cmd)
	app.Update(tea.ClipboardMsg{Selection: 'c', Content: "duplicate"})
	runAppCommand(t, app, app.clipboardAsyncCommand(q.request))
	if got := app.composer.input.Value(); got != "one\ntwo!" {
		t.Fatalf("terminal paste followed by late OSC 52 gave %q", got)
	}
}

func TestSSHTmuxPasteWaitsForTheRightPane(t *testing.T) {
	app := newTestApp(t)
	t.Cleanup(app.StopAsyncIO)
	start := make(chan struct{}, 1)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		read: func(clipboard.Format) []byte { return nil }, sshPaste: true,
		tmuxQuery: func(ctx context.Context) bool { start <- struct{}{}; return true },
	}))
	ask := func() clipboardAsyncRequestMsg {
		t.Helper()
		r := app.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncPasteInputText})
		q := (<-r.result).terminalQuery
		if q == nil || q.tmuxReady == nil {
			t.Fatal("tmux not selected")
		}
		if msg := app.FilterTerminalClipboard(app, q); msg != nil {
			t.Fatal("also sent a plain terminal query")
		}
		return r
	}
	r := ask()
	select {
	case <-start:
	case <-time.After(time.Second):
		t.Fatal("tmux not asked")
	}
	app.terminalPasteAnswer(tea.ClipboardMsg{Selection: 'c', Content: "desk"})
	if result := <-r.result; result.content != "desk" || !result.readable {
		t.Fatalf("missing tmux answer: %q", result.content)
	}
	app.workspaces.switchGen.Add(1)
	r = app.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncPasteInputText})
	q := (<-r.result).terminalQuery
	app.workspaces.switchGen.Add(1)
	if msg := app.FilterTerminalClipboard(app, q); msg != nil {
		t.Fatal("sent stale request")
	}
	<-r.result
	if len(start) != 0 {
		t.Fatal("asked tmux after workspace switch")
	}
}

func TestSSHPasteCancellationDrainsBeforeAnotherQuery(t *testing.T) {
	app := newTestApp(t)
	t.Cleanup(app.StopAsyncIO)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{read: func(clipboard.Format) []byte { return nil }, sshPaste: true}))
	ask := func() clipboardAsyncRequestMsg {
		return app.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncPasteInputText})
	}
	r := ask()
	q := (<-r.result).terminalQuery
	if q == nil || app.FilterTerminalClipboard(app, q) == nil {
		t.Fatal("no initial query")
	}
	app.supersedeSSHPaste()
	select {
	case <-r.result:
	case <-time.After(time.Second):
		t.Fatal("terminal paste left the worker waiting")
	}
	if v := <-ask().result; v.terminalQuery != nil || v.operationErr == nil {
		t.Fatal("untagged reply could satisfy another paste")
	}
	app.terminalPasteAnswer(tea.ClipboardMsg{Selection: 'c', Content: "late"})
	r = ask()
	q = (<-r.result).terminalQuery
	if q == nil || app.FilterTerminalClipboard(app, q) == nil {
		t.Fatal("query did not recover after draining")
	}
	app.terminalPasteAnswer(tea.ClipboardMsg{Selection: 'c', Content: "new"})
	if got := (<-r.result).content; got != "new" {
		t.Fatalf("paste = %q", got)
	}
}

func TestSSHUnavailablePasteShowsTerminalAction(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	wsOf(app).Logger = stubLogger{}
	activatePasteSession(app, workspace.NewSession("ssh", t.TempDir(), nil, stubLogger{}))
	t.Cleanup(app.StopAsyncIO)
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		read: func(clipboard.Format) []byte { return nil }, sshPaste: true,
		tmuxQuery: func(context.Context) bool { return false },
	}))
	_, cmd := app.dispatchChatKey(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl}, nil)
	r := cmd().(clipboardAsyncResultMsg)
	if r.terminalQuery == nil {
		t.Fatal("paste did not ask for terminal text")
	}
	app.FilterTerminalClipboard(app, r.terminalQuery)
	runAppCommand(t, app, app.clipboardAsyncCommand(r.request))
	app.paintShellFrame()
	if footer := rowText(app, app.height-1); !strings.Contains(footer, "Use Paste in your terminal.") || app.composer.input.Value() != "" {
		t.Fatalf("blocked clipboard did not show a usable alternative: %q", footer)
	}
}
