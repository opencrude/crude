package input

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/agent/sessiondb"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestAttachmentChipsHaveDisjointOpenAndRemoveTargets(t *testing.T) {
	m := NewModel(theme.DefaultDark())
	refs := []sessiondb.Reference{{ID: "one", Kind: sessiondb.KindSelectedFile, Label: "[notes with spaces.txt]", Content: "notes"}, {ID: "two", Kind: sessiondb.KindSelectedFile, Label: "[second.txt]", Content: "more"}}
	m.SetReferenceStore(&pasteReferenceStore{references: refs})
	m.InsertReference(refs[0])
	m.InsertText(" ")
	m.InsertReference(refs[1])
	m.LayoutShell(32, 5)
	chips := m.ReferenceChips(32)
	if len(chips) != 2 || chips[0].Remove.W != 3 || chips[1].ID != "" {
		t.Fatalf("expected roomy close and overflow: %+v", chips)
	}
	for _, r := range []ui.Rect{chips[0].Body, chips[0].Remove} {
		for x := r.X; x < r.X+r.W; x++ {
			res := m.HandleShell(ui.EventContext{LocalX: x, LocalY: 1}, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
			want := "input.attachment.open"
			if r == chips[0].Remove {
				want = "input.attachment.remove"
			}
			if res.Action == nil || res.Action.ID != want || res.Action.Payload != "one" {
				t.Fatalf("x=%d dispatched %+v, want %s", x, res, want)
			}
		}
	}
	m.HandleShell(ui.EventContext{LocalX: chips[1].Body.X, LocalY: 1}, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if next := m.ReferenceChips(32); len(next) == 0 || next[0].ID != "two" {
		t.Fatalf("overflow lost hidden attachment: %+v", next)
	}
}

// An attachment says what it is. The icon has room of its own, and without the
// icon font there is neither an icon nor a gap.
func TestAttachmentChipsShowTheirKind(t *testing.T) {
	for _, nerd := range []bool{true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		m := NewModel(th)
		refs := []sessiondb.Reference{
			{ID: "picture", Kind: sessiondb.KindPastedImage, Label: "[Pasted IMG1]", Mime: "image/png"},
			{ID: "text", Kind: sessiondb.KindPastedText, Label: "[Pasted Text1]", Content: "a"},
			{ID: "tool", Kind: sessiondb.KindMCPTool, Label: "[open_page]"},
		}
		m.SetReferenceStore(&pasteReferenceStore{references: refs})
		for _, ref := range refs {
			m.AttachReference(ref)
		}
		m.LayoutShell(100, 5)
		buf := surface.NewCellBuffer(100, 5)
		m.PaintShell(buf, 0, 0, 100, 5, ui.PaintContext{})
		chips := m.ReferenceChips(100)
		if len(chips) != 3 {
			t.Fatalf("chips %+v", chips)
		}
		for i, want := range []ui.ActionIcon{ui.ImageIcon, ui.PasteIcon, ui.MCPIcon} {
			icon := ""
			if nerd {
				icon = want.Nerd
			}
			words := rendering.VisibleWidth(chips[i].Label) + 2
			if nerd {
				words += chipIconColumns
			}
			if chips[i].Icon != icon || chips[i].Body.W != words {
				t.Errorf("nerd %v: chip %+v, want icon %q and %d columns", nerd, chips[i], icon, words)
			}
			if at := buf.Get(chips[i].Body.X+1, chips[i].Body.Y).Char; nerd && string(at) != icon {
				t.Errorf("chip %d starts with %q", i, at)
			}
		}
	}
}
