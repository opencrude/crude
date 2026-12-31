package shellchat

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

func TestChatDisclosureTracksFontThroughToggleAndResume(t *testing.T) {
	msg := conversation.ChatMessage{InternalID: "change", Role: conversation.RoleTool, ToolName: "edit_file", ToolArgs: "notes.txt", ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone, Content: "Changed two lines."}
	for _, tc := range []struct {
		name         string
		width        int
		brief, touch bool
	}{{"desktop", 100, false, false}, {"phone", 45, false, true}, {"brief", 45, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			th := theme.DefaultDark()
			th.Tree.Config.UseNerdFont = new(false)
			live, cold := chatprojection.NewRenderer(th), chatprojection.NewRenderer(th)
			for _, r := range []*chatprojection.Renderer{live, cold} {
				r.SetSize(tc.width, 18)
				r.SetChatAreaBounds(0, 18)
				r.SetBrief(tc.brief)
			}
			live.AppendMessage(msg)
			cold.SyncMessages([]conversation.ChatMessage{msg}, 1, 0)
			screen := New(th)
			host := ui.NewHost(th, screen)
			host.SetCoarsePointer(tc.touch)
			host.Resize(tc.width, 18)
			// Paint each state before and after a font-only change. The same renderer
			// and transcript remain mounted; no message or size change forces reflow.
			open := !tc.brief
			for _, step := range []struct{ nerd, click bool }{{false, false}, {true, true}, {true, false}, {false, true}, {false, false}} {
				nerd := step.nerd
				th.Tree.Config.UseNerdFont = new(nerd)
				live.SetTheme(th)
				cold.SetTheme(th)
				screen.SetTokens(live.Tokens())
				snapshot := live.ExportMessageRowsSnapshot(tc.width)
				rows := snapshot.Rows
				other, _, _ := cold.ExportMessageRows(tc.width)
				if len(rows) != 1 || len(other) != 1 || !rows[0].Toggle || strings.Join(rows[0].Lines, "\n") != strings.Join(other[0].Lines, "\n") {
					t.Fatalf("live and hydrated: %d / %d rows, missing disclosure or different text", len(rows), len(other))
				}
				glyph := ui.DisclosureGlyph(live.Tokens(), open)
				if ui.IsIcon(glyph) != nerd {
					t.Fatalf("nerd=%t, disclosure=%q", nerd, glyph)
				}
				screen.SetMessages(rows, PaintParams{SourceID: snapshot.SourceID, Generation: snapshot.Generation, Compose: ComposeParams{InnerW: tc.width - 2*th.Spacing.PadLR, PadLR: th.Spacing.PadLR, Theme: th}})
				screen.SyncScrollMetrics(18, snapshot.ContentHeight)
				host.MarkLayout()
				host.Layout()
				buf := surface.NewCellBuffer(tc.width, 18)
				host.Paint(buf)
				x, y := disclosureCell(buf, ui.FirstRune(glyph, 0))
				if x < 0 {
					t.Fatalf("nerd=%t open=%t missing painted %q: %q", nerd, open, glyph, rows[0].Lines)
				}
				if !nerd && rendering.VisibleWidth(strings.TrimRight(PlainRow(buf, y, tc.width), " ")) > tc.width-th.Spacing.PadLR {
					t.Fatalf("plain row exceeded bounds: %q", PlainRow(buf, y, tc.width))
				}
				if !step.click {
					continue
				}
				ctx := ui.EventContext{LocalX: x, LocalY: y}
				screen.Handle(ctx, ui.MouseClickEvent(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
				result := screen.Handle(ctx, ui.MouseReleaseEvent(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}))
				if result.Action == nil || result.Action.ID != chatprojection.ChatToggleActionID {
					t.Fatalf("click at %d,%d did not toggle: %+v", x, y, result.Action)
				}
				id := result.Action.Payload.(chatprojection.ChatTogglePayload).MessageID
				if id != rows[0].ID {
					t.Fatalf("click on %s reached %q, want %q", glyph, id, rows[0].ID)
				}
				live.ToggleDisclosure(id)
				cold.ToggleDisclosure(id)
				open = !open
			}
		})
	}
}

func disclosureCell(buf *surface.CellBuffer, mark rune) (int, int) {
	for y := range buf.Height() {
		for x := range buf.Width() {
			if buf.Get(x, y).Char == mark {
				return x, y
			}
		}
	}
	return -1, -1
}
