package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
	"crude/types/conversation"
)

const copyCode = "if True:\n\tvalue = '界é👩‍💻'\n\tassert value.endswith('👩‍💻')  \n\tprint(value)"

func markdownCopyText() string {
	return "```bash\nprintf '%s\\n' \\\n    '" + strings.Repeat("same-0123456789", 18) + "' \\\n    'DONE'\n```\n\n```python\n" + copyCode + "\n```"
}

func TestMarkdownSourceCopyThroughMountedHost(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {160, 40}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := setupChatInputApp(t, size[0], size[1], false)
			wsOf(app).Logger = stubLogger{}
			state := app.ws.AgentMgr().Node(app.AgentView.ActiveID()).State
			state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: markdownCopyText()})
			app.syncAgentMessages(state.ID, false)
			app.composer.input.SetInput("Keep this draft.")
			next := recordingClipboard(t, app)
			app.paintShellFrame()
			if strings.Contains(shellText(app), "Copy code") {
				t.Fatal("the renderer still paints an automatic code action")
			}
			dragRenderedCode(t, app)
			if got := app.chat.screen.SelectedText(); got != copyCode || app.rootHost.HasPointerCapture() {
				t.Fatalf("selection after release=%q", got)
			}
			help := app.footerHelpSegments()
			if len(help) == 0 || !strings.Contains(help[0].Text, "Ctrl+C copy") || !strings.Contains(help[0].Text, "Right-click menu") {
				t.Fatalf("bottom-left help did not show how to copy: %+v", help)
			}
			_, cmd := app.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl | tea.ModShift})
			runAppCommand(t, app, cmd)
			if got := next(); got != copyCode {
				t.Fatalf("clipboard=%q want %q", got, copyCode)
			}
			if app.chat.screen.SelectedText() != copyCode {
				t.Fatal("keyboard copy changed the selected range")
			}
			expectCopyConfirmation(t, app)
			if first := app.buildChatContextMenu(tea.Mouse{}).Sections[0].Items[0].Label; first != "Copy selection" {
				t.Fatalf("the selection menu starts with %q", first)
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			if app.chat.screen.HasActiveSelection() || app.composer.input.Value() != "Keep this draft." {
				t.Fatal("Escape failed to clear just the transcript selection")
			}
			if app.hasCopySelection() {
				t.Fatal("the copy hint remained active after clearing the selection")
			}
			activateMenuItem(t, app.buildChatContextMenu(tea.Mouse{}), "Copy last code block")
			if got := next(); got != copyCode+"\n" {
				t.Fatalf("explicit whole-block copy=%q", got)
			}
		})
	}
}

// A drag over a code block in the live view selects the same source text,
// in the live preview and side by side. The copy is the source, not the
// painted cells.
func TestMarkdownFileSelectionCopiesFromPreviewAndSplit(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 160, 40)
	_, sink := openMarkdownFile(t, app, ws.RootPath, "copy.md", markdownCopyText())
	ed := app.EditorState.Editor
	next := recordingClipboard(t, app)
	for _, mode := range []markdownview.Mode{markdownview.Preview, markdownview.Split} {
		app.setMarkdownMode(mode)
		app.paintShellFrame()
		point := dragRenderedCode(t, app)
		if got := ed.SelectedText(); got != copyCode {
			t.Fatalf("%s selection=%q want %q", mode, got, copyCode)
		}
		if footer := rowText(app, app.height-1); !strings.Contains(footer, "Ctrl+C copy") {
			t.Fatalf("%s selection did not restore the copy hint: %q", mode, footer)
		}
		_, cmd := app.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		runAppCommand(t, app, cmd)
		if got := next(); got != copyCode || ed.SelectedText() != copyCode {
			t.Fatalf("%s Ctrl+C copied %q or lost the selection", mode, got)
		}
		_, cmd = app.Update(point)
		runAppCommand(t, app, cmd)
		if app.LastContextMenu == nil {
			t.Fatalf("%s right-click did not open the menu", mode)
		}
		_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd)
		if ed.HasSelection() || app.LastContextMenu != nil {
			t.Fatalf("%s menu copy did not clear the selection and menu", mode)
		}
		if got := next(); got != copyCode || ed.Modified() {
			t.Fatalf("%s menu copied %q or edited the source", mode, got)
		}
		pumpMarkdown(t, app, sink, func() bool {
			return strings.Contains(rowText(app, app.height-1), "Copied to clipboard")
		})
		expectCopyConfirmation(t, app)
	}
}

func expectCopyConfirmation(t *testing.T, app *App) {
	t.Helper()
	app.paintShellFrame()
	footer := strings.TrimLeft(rowText(app, app.height-1), " ")
	if !strings.HasPrefix(footer, "Copied to clipboard") {
		t.Fatalf("no copy confirmation at the lower left: %q", footer)
	}
}

// A real press on the last character and reverse drag to the first must keep
// the pressed grapheme, not the character to its left or right.
func dragRenderedCode(t *testing.T, app *App) tea.MouseClickMsg {
	t.Helper()
	app.paintShellFrame()
	area := ui.Rect{W: app.width, H: app.height}
	if md := app.activeMarkdown(); md != nil {
		// In Split the source pane has the same words. Use the actual Preview.
		area = app.mainScreenRect(md.PreviewRect())
	}
	var x1, y1, x2, y2 int
	var first, last bool
	for y := area.Y; y < area.Y+area.H; y++ {
		line := paneJourneyText(app, ui.Rect{X: area.X, Y: y, W: area.W, H: 1})
		if before, _, ok := strings.Cut(line, "if True:"); ok {
			x1, y1, first = area.X+rendering.VisibleWidth(before), y, true
		}
		if before, _, ok := strings.Cut(line, "print(value)"); ok {
			x2, y2, last = area.X+rendering.VisibleWidth(before), y, true
		}
	}
	if !first || !last || y2 <= y1 {
		t.Fatalf("fixture code is not visible:\n%s", shellText(app))
	}
	x2 += len("print(value)") - 1
	_, cmd := app.Update(tea.MouseClickMsg{X: x2, Y: y2, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
	_, cmd = app.Update(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
	_, cmd = app.Update(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
	return tea.MouseClickMsg{X: x1 + 1, Y: y1, Button: tea.MouseRight}
}
