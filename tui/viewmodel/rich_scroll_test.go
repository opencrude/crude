package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi/kitty"

	"crude/agent/turnloop"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace/eventbus"
)

// Deliver actual image worker notices after scrolling back inside one long
// reply. Neither a late picture nor ending the turn is wheel input.
func TestChatDrawingsKeepTextAndThumbUnderTheWheel(t *testing.T) {
	const drawings = 2 // one formula and one Mermaid diagram, separated by a blank line
	for _, size := range [][2]int{{120, 36}, {48, 18}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			app := newFullTestApp(t)
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			app.Tree.Visible = false
			app.AddOrchestrator("root")
			sink := make(markdownSink, 64)
			app.eventBus = eventbus.New()
			app.eventBus.SetSink(sink)
			app.terminals.images = terminalImageState{supported: true, cellWidth: 9, cellHeight: 20}
			app.resetPictures()
			app.refreshPaneImageGraphics()
			var text strings.Builder
			text.WriteString("Measure the chart.\n\n$$\n\\frac{1}{1+x^2}\n$$\n\n```mermaid\ngraph LR\nA-->B\nB-->C\nC-->D\nD-->E\n```\n\n")
			for i := range 80 {
				fmt.Fprintf(&text, "- Record %03d\n", i)
			}
			emit := func(kind string, data any) {
				app.Update(turnloop.AgentEvent{AgentID: "root", Type: kind, Data: data})
				app.presentImmediateFrame()
				_ = app.View()
			}
			emit("turn_started", conversation.TurnIdentity{Generation: 1, ModelID: "model"})
			emit("stream_token", text.String())
			emit("stream_token", "Last line")
			area := app.chat.rect
			scroll := app.chat.screen.ScrollModel()
			wheel := tea.MouseWheelMsg{X: area.X + area.W/2, Y: area.Y + 2, Button: tea.MouseWheelUp}
			app.Update(wheel)
			app.presentImmediateFrame()
			_ = app.View()
			first := func() string {
				return strings.TrimSpace(screenText(app, ui.Rect{X: area.X, Y: area.Y, W: area.W - 4, H: 1}))
			}
			before, content := first(), scroll.Content()
			top, _ := scroll.ThumbBounds(scroll.Viewport())
			if scroll.AutoScroll() || !strings.Contains(before, "Record") {
				t.Fatalf("not reading the reply: %q, scroll %+v", before, scroll)
			}
			pumpMarkdown(t, app, sink, func() bool {
				app.presentImmediateFrame()
				_ = app.View()
				at, _ := scroll.ThumbBounds(scroll.Viewport())
				if got := first(); got != before || at != top || scroll.AutoScroll() {
					t.Fatalf("before %q/%d after %q/%d; content %d -> %d", before, top, got, at, content, scroll.Content())
				}
				// A slow drawing replaces its loading animation with source text.
				// Wait for both blocks, not just for the animation to disappear.
				// Do not request pixels offscreen: these are layout rows only.
				blocks := 0
				for _, row := range app.activeMessageList().Rows() {
					inDrawing := false
					for _, line := range row.Native {
						media := line.Media()
						if media != nil && media.Loading() {
							return false
						}
						if media != nil && !inDrawing {
							blocks++
						}
						inDrawing = media != nil
					}
				}
				return blocks == drawings
			})
			emit("done", map[string]any{"reason": "completed", "content": text.String() + "Last line"})
			if got := first(); got != before || scroll.AutoScroll() {
				t.Fatalf("completion moved %q to %q", before, got)
			}
			var frame tea.View
			for scroll.Offset() > 0 {
				previous := scroll.Offset()
				app.Update(wheel)
				app.presentImmediateFrame()
				frame = app.View()
				at, _ := scroll.ThumbBounds(scroll.Viewport())
				if at > top || scroll.Offset() >= previous {
					t.Fatalf("wheel reversed: row %d -> %d, thumb %d -> %d", previous, scroll.Offset(), top, at)
				}
				top = at
			}
			// Check the actual last wheel frame, not a later repaint. A placement
			// without a matching picture cell would leave the chat blank.
			images := contentImages(frame)
			cells := map[cell.Color]bool{}
			buf := app.compositor.CurrentBuffer()
			for y := area.Y; y < area.Y+area.H; y++ {
				for x := area.X; x < area.X+area.W; x++ {
					if c := buf.Get(x, y); c.Char == kitty.Placeholder {
						cells[c.FG] = true
					}
				}
			}
			shown := 0
			for _, image := range images {
				if cells[rendering.ImagePlaceholderColor(image.Image.ID())] {
					shown++
				}
			}
			if shown != drawings {
				t.Fatalf("after scrolling back: %d drawings with cells, want %d; top: %q, content: %d -> %d, placements: %d", shown, drawings, first(), content, scroll.Content(), len(images))
			}
		})
	}
}
