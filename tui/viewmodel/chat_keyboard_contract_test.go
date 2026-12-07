package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/editor"
	"crude/tui/screens/shellchat"
	"crude/tui/theme"
	"crude/types/conversation"
)

func setupChatRoutingApp(t *testing.T, viewportH int, rows []chatprojection.MessageRow) (*App, *shellchat.Screen) {
	t.Helper()
	app := newFullTestApp(t)
	app.width = 80
	app.height = 24
	app.launcher.screen = nil

	th := theme.DefaultDark()
	screen := shellchat.New(th)
	screen.SetMessages(rows, shellchat.PaintParams{
		Compose: shellchat.ComposeParams{
			InnerW:        40,
			PadLR:         th.Spacing.PadLR,
			Theme:         th,
			MainSBVisible: true,
		},
	})
	contentH := 0
	for _, row := range rows {
		h := max(len(row.Lines), 1)
		contentH += h
	}
	if contentH < viewportH {
		contentH = viewportH + 5
	}

	app.chat.screen = screen

	app.AddOrchestrator(
		"agent")

	node := app.ws.AgentMgr().Node("agent")
	node.State.Completed = false
	node.State.Streaming = false
	node.State.Thinking = false

	for _, row := range rows {
		app.appendActiveMessage(conversation.ChatMessage{
			Role:    conversation.RoleAssistant,
			Content: strings.Join(row.Lines, "\n"),
			Time:    time.Unix(1, 0),
		})
	}
	app.paintShellFrame()
	screen.SyncScrollMetrics(app.chat.rect.H, contentH)
	return app, screen
}

func TestComposerEscapeClearCanUndoThroughShell(t *testing.T) {
	app, _ := setupChatRoutingApp(t, 5, nil)
	app.setFocusInput()
	app.composer.input.SetInput("keep this exact draft\né😀")
	app.composer.input.SetCursorFlat(4)
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.composer.input.Value() != "" {
		t.Fatal("Escape did not clear the draft")
	}
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	if app.composer.input.Value() != "keep this exact draft\né😀" || app.composer.input.CursorFlat() != 4 {
		t.Fatal("shell Undo did not restore the cleared draft and cursor")
	}
}

// TestChatViewmodelKeyboardContractTable verifies PgUp/PgDown/Home/End routing,
// Ctrl+C copy semantics, Esc/capture teardown, and input-empty ownership rules.
func TestChatViewmodelKeyboardContractTable(t *testing.T) {
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "scrollable line"
	}
	rows := []chatprojection.MessageRow{{ID: "m1", Lines: lines}}

	t.Run("pgup_pgdown_route_to_chat_when_input_empty", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		scroll := screen.ScrollModel()
		if scroll.MaxOffset() <= 0 {
			t.Fatalf("setup not scrollable: max=%d content=%d viewport=%d", scroll.MaxOffset(), scroll.Content(), scroll.Viewport())
		}
		scroll.StickToBottom()
		app.composer.input.ClearInput()

		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyPgUp})
		if scroll.AutoScroll() {
			t.Fatal("PgUp should disarm auto-scroll")
		}
		if scroll.Offset() >= scroll.MaxOffset() {
			t.Fatal("PgUp should scroll away from bottom")
		}

		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyPgDown})
		for i := 0; i < 10 && scroll.Offset() < scroll.MaxOffset(); i++ {
			app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyPgDown})
		}
		if !scroll.AutoScroll() {
			t.Fatal("PgDown at bottom should re-arm auto-scroll")
		}
	})

	t.Run("home_end_empty_input_routes_to_chat", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		scroll := screen.ScrollModel()
		scroll.StickToBottom()
		app.composer.input.ClearInput()

		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyHome})
		if scroll.Offset() != 0 || scroll.AutoScroll() {
			t.Fatalf("Home with empty input: off=%d auto=%v", scroll.Offset(), scroll.AutoScroll())
		}

		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEnd})
		if scroll.Offset() != scroll.MaxOffset() || !scroll.AutoScroll() {
			t.Fatalf("End with empty input: off=%d max=%d auto=%v", scroll.Offset(), scroll.MaxOffset(), scroll.AutoScroll())
		}
	})

	t.Run("home_end_nonempty_input_goes_to_input", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		scroll := screen.ScrollModel()
		scroll.StickToBottom()
		app.composer.input.SetInput("editing")
		before := scroll.Offset()

		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyHome})
		if scroll.Offset() != before {
			t.Fatal("Home with non-empty input should not scroll chat list")
		}
	})

	t.Run("ctrl_c_copy_input_selection", func(t *testing.T) {
		app, _ := setupChatRoutingApp(t, 3, []chatprojection.MessageRow{{ID: "m1", Lines: []string{"x"}}})
		app.composer.input.SetInput("copy me")
		updated, _, _ := app.composer.input.Update(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModShift, Text: "shift+home"}, true, false)
		app.composer.input = updated
		if !app.composer.input.InputSelecting() {
			t.Fatal("setup: shift+home should select input prefix")
		}
		_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Text: "ctrl+c", Mod: tea.ModCtrl, Code: 'c'})
		if cmd == nil {
			t.Fatal("Ctrl+C on input selection should emit copy cmd")
		}
	})

	t.Run("esc_clears_nonempty_input_when_agent_idle", func(t *testing.T) {
		app, _ := setupChatRoutingApp(t, 3, []chatprojection.MessageRow{{ID: "m1", Lines: []string{"x"}}})
		node := app.ws.AgentMgr().Node("agent")
		node.State.Completed = true
		node.State.Streaming = false
		node.State.Thinking = false
		if sp := app.ws.PaneMgr().Get("agent"); sp != nil {
			sp.Done = true
		}
		app.composer.input.SetInput("draft")
		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
		if app.composer.input.Value() != "" {
			t.Fatalf("Esc should clear input when agent/pane idle, got %q", app.composer.input.Value())
		}
	})

	t.Run("keyboard_dismisses_chat_capture", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		_, host, _ := setupCapturedChatSelection(t, app, 5, rows)
		app.dispatchKeyPress(tea.KeyPressMsg{Code: 'a', Text: "a"})
		if host.HasPointerCapture() || screen.IsSelecting() {
			t.Fatal("typing should cancel chat capture and selection")
		}
		if app.composer.input.Value() != "a" {
			t.Fatalf("key should reach input, got %q", app.composer.input.Value())
		}
	})

	t.Run("editor_mode_takeover_hides_chat_routing", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		path := t.TempDir() + "/edit.go"
		ed := editor.NewPreview(app.Theme, path, "package main\n", 1)
		app.EditorState.Editor = ed
		app.EditorState.ActiveView = path
		before := screen.ScrollModel().Offset()
		app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyPgUp})
		if screen.ScrollModel().Offset() != before {
			t.Fatal("PgUp must not scroll chat when editor is active")
		}
	})

	t.Run("stream_stick_to_bottom_only_when_armed", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		scroll := screen.ScrollModel()
		scroll.StickToBottom()

		app.rootHandleFocus(shellchat.ScreenID, tea.MouseWheelMsg{
			X: app.chat.rect.X + app.Theme.Spacing.PadLR + 2, Y: app.chat.rect.Y, Button: tea.MouseWheelUp,
		})
		if scroll.AutoScroll() {
			t.Fatal("wheel up should disarm auto-scroll")
		}

		scroll.StickToBottom()
		node := app.ws.AgentMgr().Node("agent")
		node.State.Messages.AppendMessage(conversation.Message{
			Role: conversation.RoleAssistant, Content: "another chunk\nmore lines", Time: time.Now(),
		})
		app.syncAgentMessages("agent", false)
		_ = app.computeContentLayout()
		app.configureChatScreen()
		if scroll.Offset() != scroll.MaxOffset() || !scroll.AutoScroll() {
			t.Fatalf("armed scroll should stick to bottom: off=%d max=%d auto=%v", scroll.Offset(), scroll.MaxOffset(), scroll.AutoScroll())
		}
	})

	t.Run("disarmed_append_preserves_offset_through_production_path", func(t *testing.T) {
		app, screen := setupChatRoutingApp(t, 5, rows)
		scroll := screen.ScrollModel()
		scroll.StickToBottom()
		app.rootHandleFocus(shellchat.ScreenID, tea.MouseWheelMsg{
			X: app.chat.rect.X + app.Theme.Spacing.PadLR + 2, Y: app.chat.rect.Y, Button: tea.MouseWheelUp,
		})
		if scroll.AutoScroll() {
			t.Fatal("wheel up should disarm auto-scroll")
		}
		wantOff := scroll.Offset()
		maxBefore := scroll.MaxOffset()
		if wantOff <= 0 || wantOff >= maxBefore {
			t.Fatalf("setup: need disarmed mid-scroll offset, off=%d max=%d", wantOff, maxBefore)
		}

		node := app.ws.AgentMgr().Node("agent")
		node.State.Messages.AppendMessage(conversation.Message{
			Role: conversation.RoleAssistant, Content: strings.Repeat("appended line\n", 8), Time: time.Now(),
		})
		app.syncAgentMessages("agent", false)
		_ = app.computeContentLayout()
		app.configureChatScreen()
		if scroll.AutoScroll() {
			t.Fatal("append while disarmed must not re-arm auto-scroll")
		}
		maxAfter := scroll.MaxOffset()
		if wantOff > maxAfter {
			wantOff = maxAfter
		}
		if scroll.Offset() != wantOff {
			t.Fatalf("disarmed append should preserve/clamp offset=%d got=%d max=%d", wantOff, scroll.Offset(), maxAfter)
		}
	})
}

// TestChatSelectionCopyContract verifies only explicit Copy writes the selected
// text and never falls through to the composer.
func TestChatSelectionCopyContract(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	state := app.ws.AgentMgr().Node(app.AgentView.ActiveID()).State
	state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "hello world"})
	app.syncAgentMessages(state.ID, false)
	app.composer.input.SetInput("untouched draft")
	screen, host := app.chat.screen, app.rootHost
	x, motionY, ok := presentedTextAt(app, "hello world")
	if !ok {
		t.Fatal("test response not on screen")
	}
	app.dispatchMouseClick(tea.MouseClickMsg{X: x, Y: motionY, Button: tea.MouseLeft})
	motionX := x + len("hello")
	host.Handle(tea.MouseMotionMsg{X: motionX, Y: motionY, Button: tea.MouseLeft})
	res := host.Handle(tea.MouseReleaseMsg{X: motionX, Y: motionY, Button: tea.MouseLeft})
	if res.Cmd != nil || !screen.HasActiveSelection() || screen.IsSelecting() || host.HasPointerCapture() {
		t.Fatal("release must only end the drag and keep the range")
	}
	res2 := host.Handle(tea.MouseReleaseMsg{X: motionX, Y: motionY, Button: tea.MouseLeft})
	if res2.Cmd != nil {
		t.Fatal("second release must not copy")
	}
	var copies []string
	screen.SetClipboardCopy(func(text string) tea.Cmd { copies = append(copies, text); return nil })
	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if len(copies) != 1 || copies[0] != "hello" || app.composer.input.Value() != "untouched draft" {
		t.Fatalf("copy=%q draft=%q", copies, app.composer.input.Value())
	}
}
