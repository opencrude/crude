package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellchat"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/workspace/subpane"
)

// thinkingSelectionApp streams a long thought of numbered paragraphs that
// opens a thinking pane, and records what explicit Copy writes.
type thinkingSelectionApp struct {
	app        *App
	projection *subPaneProjection
	trace      string
	copied     string
	kind       reasoning.Kind
}

func newThinkingSelectionApp(t *testing.T, kind reasoning.Kind) *thinkingSelectionApp {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 100, 30
	app.AddOrchestrator("agent")
	app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "test-model"}})
	fixture := &thinkingSelectionApp{app: app, kind: kind}
	var trace strings.Builder
	for i := range 40 {
		fmt.Fprintf(&trace, "Paragraph %02d holds evidence.\n\n", i)
	}
	fixture.stream(trace.String() + "selectable tokens stay here")
	paneID := app.thinkingPaneID(app.ws.AgentMgr().Node("agent").State)
	if paneID == "" {
		t.Fatal("long thought did not open a pane")
	}
	fixture.projection = app.subPaneProjections.ForOwner("agent").Get(paneID, subpane.PaneThinking)
	// Rendering budget is not the subject of these interaction tests.
	fixture.projection.renderer.MaterializeClock = func() time.Time { return time.Unix(0, 0) }
	app.chat.screen.SetClipboardCopy(func(text string) tea.Cmd { fixture.copied = text; return nil })
	return fixture
}

func (f *thinkingSelectionApp) copySelection(t *testing.T) {
	t.Helper()
	if f.copied != "" {
		t.Fatalf("Release copied %q before Ctrl+C", f.copied)
	}
	_, cmd := f.app.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	runAppCommand(t, f.app, cmd)
}

func (f *thinkingSelectionApp) stream(text string) {
	f.trace += text
	f.app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "thinking", Data: reasoning.Delta{Text: text, Kind: f.kind}})
}

// lastVisibleParagraph returns the last paragraph the pane shows.
func (f *thinkingSelectionApp) lastVisibleParagraph(t *testing.T) (int, int, int) {
	t.Helper()
	for i := 39; i >= 0; i-- {
		if x, y, ok := presentedTextAt(f.app, fmt.Sprintf("Paragraph %02d", i)); ok {
			return i, x, y
		}
	}
	t.Fatal("the pane shows no paragraph")
	return 0, 0, 0
}

func (f *thinkingSelectionApp) at(paragraph int) int {
	return strings.Index(f.trace, fmt.Sprintf("Paragraph %02d", paragraph))
}

// A real pointer drag over a thinking pane must survive new tokens. The pane
// must not move the pressed text away, cancel capture, or copy a different row.
func TestThinkingPaneSelectionSurvivesStreaming(t *testing.T) {
	for _, kind := range []reasoning.Kind{reasoning.Raw, reasoning.Summary} {
		t.Run(string(kind), func(t *testing.T) {
			f := newThinkingSelectionApp(t, kind)
			app, projection := f.app, f.projection
			x, y, ok := presentedTextAt(app, "selectable tokens")
			if !ok {
				t.Fatal("streamed text is not painted")
			}
			app.rootHost.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			app.rootHost.Handle(tea.MouseMotionMsg{X: x + len("selectable tokens"), Y: y, Button: tea.MouseLeft})
			if got := app.chat.screen.SelectedText(); got != "selectable tokens" {
				t.Fatalf("initial drag = %q", got)
			}
			if projection.scroll.AutoScroll() {
				t.Fatal("thinking pane still follows new tokens during capture")
			}
			f.stream(" and more text\n\n" + strings.Repeat("New evidence.\n\n", 12))
			app.paintShellFrame()
			if !app.chat.screen.IsSelecting() || !app.rootHost.HasPointerCapture() {
				t.Fatal("streaming cancelled the captured text drag")
			}
			if got := app.chat.screen.SelectedText(); got != "selectable tokens" {
				t.Fatalf("streaming moved the selection: %q", got)
			}
			if nx, ny, found := presentedTextAt(app, "selectable tokens"); !found || nx != x || ny != y {
				t.Fatalf("pressed text moved from %d,%d to %d,%d (visible=%t)", x, y, nx, ny, found)
			}
			app.rootHost.Handle(tea.MouseReleaseMsg{X: x + len("selectable tokens"), Y: y, Button: tea.MouseLeft})
			f.copySelection(t)
			if f.copied != "selectable tokens" || app.rootHost.HasPointerCapture() || app.chat.screen.IsSelecting() {
				t.Fatalf("release copied %q or retained the drag", f.copied)
			}
			if !projection.scroll.AutoScroll() {
				t.Fatal("release did not restore the pane's stream following")
			}
		})
	}
}

// A drag over several thought paragraphs copies the thought: the blank line
// between paragraphs and no thinking rail or pane chrome.
func TestThinkingPaneCopyIsTheThoughtText(t *testing.T) {
	for _, kind := range []reasoning.Kind{reasoning.Raw, reasoning.Summary} {
		t.Run(string(kind), func(t *testing.T) {
			f := newThinkingSelectionApp(t, kind)
			app := f.app
			x1, y1, ok1 := presentedTextAt(app, "Paragraph 38")
			x2, y2, ok2 := presentedTextAt(app, "selectable tokens")
			if !ok1 || !ok2 {
				t.Fatal("the paragraphs are not painted")
			}
			app.rootHost.Handle(tea.MouseClickMsg{X: x1, Y: y1, Button: tea.MouseLeft})
			app.rootHost.Handle(tea.MouseMotionMsg{X: x2 + len("selectable tokens"), Y: y2, Button: tea.MouseLeft})
			f.stream(" more\n\n" + strings.Repeat("New evidence.\n\n", 5))
			app.paintShellFrame()
			app.rootHost.Handle(tea.MouseReleaseMsg{X: x2 + len("selectable tokens"), Y: y2, Button: tea.MouseLeft})
			f.copySelection(t)
			want := "Paragraph 38 holds evidence.\n\nParagraph 39 holds evidence.\n\nselectable tokens"
			if f.copied != want {
				t.Fatalf("copied %q, want %q", f.copied, want)
			}
		})
	}
}

// The pane under a held drag scrolls with the wheel and toward a pointer
// below it. The selection keeps the pressed text when the window scrolls it
// away, extends to the text that scrolled in, and copies it exactly. Release
// leaves the pane where the drag scrolled it.
func TestThinkingPaneScrollsUnderAHeldDrag(t *testing.T) {
	for _, kind := range []reasoning.Kind{reasoning.Raw, reasoning.Summary} {
		t.Run(string(kind)+"/wheel", func(t *testing.T) {
			f := newThinkingSelectionApp(t, kind)
			app, scroll := f.app, f.projection.scroll
			x, y, _ := presentedTextAt(app, "Paragraph 38")
			app.rootHost.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			app.rootHost.Handle(tea.MouseMotionMsg{X: x + 5, Y: y, Button: tea.MouseLeft})
			before := scroll.Offset()
			for range 6 {
				app.rootHost.Handle(tea.MouseWheelMsg{X: x + 5, Y: y, Button: tea.MouseWheelUp})
			}
			app.paintShellFrame()
			if scroll.Offset() >= before {
				t.Fatalf("the wheel did not scroll the pane under the drag: %d -> %d", before, scroll.Offset())
			}
			if _, _, shown := presentedTextAt(app, "Paragraph 38"); shown {
				t.Fatal("setup: the pressed paragraph is still in the pane window")
			}
			if !app.chat.screen.IsSelecting() || !app.rootHost.HasPointerCapture() {
				t.Fatal("scrolling the pane cancelled the drag")
			}
			// The drag follows the text the wheel moved under the pointer,
			// and keeps the pressed character it no longer shows.
			if got := app.chat.screen.SelectedText(); !strings.HasSuffix(got, "evidence.\n\nP") || len(got) <= len("Parag") {
				t.Fatalf("selection after the wheel = %q", got)
			}
			under, ux, uy := -1, 0, 0
			for i := 37; i >= 0; i-- {
				if px, py, ok := presentedTextAt(app, fmt.Sprintf("Paragraph %02d", i)); ok {
					under, ux, uy = i, px, py
					break
				}
			}
			if under < 0 {
				t.Fatal("the scrolled pane shows no paragraph")
			}
			app.rootHost.Handle(tea.MouseMotionMsg{X: ux + 5, Y: uy, Button: tea.MouseLeft})
			want := f.trace[f.at(under)+5 : f.at(38)+1]
			if got := app.chat.screen.SelectedText(); got != want {
				t.Fatalf("selection after the wheel = %q, want %q", got, want)
			}
			app.rootHost.Handle(tea.MouseReleaseMsg{X: ux + 5, Y: uy, Button: tea.MouseLeft})
			f.copySelection(t)
			app.paintShellFrame()
			if f.copied != want {
				t.Fatalf("release copied %q, want %q", f.copied, want)
			}
			if scroll.AutoScroll() || scroll.Offset() >= before {
				t.Fatal("release moved the scrolled pane back to the stream")
			}
		})
		t.Run(string(kind)+"/edge", func(t *testing.T) {
			f := newThinkingSelectionApp(t, kind)
			app, scroll := f.app, f.projection.scroll
			_, px, py := f.lastVisibleParagraph(t)
			app.rootHost.Handle(tea.MouseMotionMsg{X: px + 3, Y: py})
			for range 4 {
				app.rootHost.Handle(tea.MouseWheelMsg{X: px + 3, Y: py, Button: tea.MouseWheelUp})
			}
			app.paintShellFrame()
			pressed, x, y := f.lastVisibleParagraph(t)
			before := scroll.Offset()
			app.rootHost.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			app.rootHost.Handle(tea.MouseMotionMsg{X: x + 5, Y: y + 3, Button: tea.MouseLeft})
			for range 4 {
				app.Update(shellchat.SelectionTickMsg(time.Now()))
			}
			app.paintShellFrame()
			if scroll.Offset() <= before {
				t.Fatalf("dragging below the pane did not scroll it: %d -> %d", before, scroll.Offset())
			}
			app.rootHost.Handle(tea.MouseReleaseMsg{X: x + 5, Y: y + 3, Button: tea.MouseLeft})
			f.copySelection(t)
			app.paintShellFrame()
			rest := f.trace[f.at(pressed):]
			hidden := fmt.Sprintf("Paragraph %02d holds evidence.", pressed+1)
			if !strings.HasPrefix(rest, f.copied) || !strings.Contains(f.copied, hidden) {
				t.Fatalf("copied %q; want the trace from paragraph %d through text that scrolled in", f.copied, pressed)
			}
			if strings.Contains(f.copied, "│") {
				t.Fatal("copy took the pane chrome")
			}
			if scroll.AutoScroll() {
				t.Fatal("release moved the scrolled pane back to the stream")
			}
		})
	}
}

// A drag that scrolls the chat up past its top keeps that view after
// release. New tokens do not pull the chat back to the bottom.
func TestChatDragThatScrollsKeepsTheView(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 100, 30
	app.AddOrchestrator("agent")
	app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "test-model"}})
	var answer strings.Builder
	for i := range 60 {
		fmt.Fprintf(&answer, "Line %02d of the answer.\n\n", i)
	}
	app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "stream_token", Data: answer.String()})
	app.paintShellFrame()
	scroll := app.chat.screen.ScrollModel()
	if !scroll.AutoScroll() || scroll.MaxOffset() == 0 {
		t.Fatal("setup: the answer does not overflow a following chat")
	}
	x, y := -1, -1
	for i := range 60 {
		if xx, yy, ok := presentedTextAt(app, fmt.Sprintf("Line %02d", i)); ok {
			x, y = xx, yy
			break
		}
	}
	top := app.chat.screen.Bounds().Y
	app.chat.screen.SetClipboardCopy(func(string) tea.Cmd { return nil })
	app.rootHost.Handle(tea.MouseClickMsg{X: x + 4, Y: y, Button: tea.MouseLeft})
	app.rootHost.Handle(tea.MouseMotionMsg{X: x, Y: top - 1, Button: tea.MouseLeft})
	for range 5 {
		app.Update(shellchat.SelectionTickMsg(time.Now()))
	}
	app.rootHost.Handle(tea.MouseReleaseMsg{X: x, Y: top - 1, Button: tea.MouseLeft})
	app.paintShellFrame()
	held := scroll.Offset()
	app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "stream_token", Data: "More text.\n\n"})
	app.paintShellFrame()
	if scroll.AutoScroll() || scroll.Offset() != held {
		t.Fatalf("release returned the scrolled chat to the stream: offset %d -> %d", held, scroll.Offset())
	}
}
