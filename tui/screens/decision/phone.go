package decision

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// On a phone a decision is a card, as an approval is: the question, what
// there is to know about it, and the answers as touch buttons, without
// shortcuts or keyboard guidance.

// SetPhone chooses between the card and the desktop form. The deck calls it
// before it measures the screen.
func (s *Screen) SetPhone(on bool) {
	if s.phone != on {
		s.phone = on
		s.Show(s.spec)
	}
}

// buildPhone reads the decision into the card.
func (s *Screen) buildPhone() {
	s.notes = nil
	if !s.phone {
		return
	}
	s.actions.SetShowRule(false) // blank rows part the card
	var lines []string
	for _, fact := range s.spec.Facts {
		lines = append(lines, fact.Label+": "+fact.Value)
	}
	if s.spec.Hint != "" {
		lines = append(lines, s.spec.Hint)
	}
	if len(lines) > 0 {
		s.notes = ui.NewCardText(ui.NewID(ScreenID, "notes"), strings.Join(lines, "\n"), ui.ColorMuted, s.tokens)
	}
	s.SetSurfaceBackground(s.surface)
}

// phoneRemember is the height of the check box: one touch target.
func (s *Screen) phoneRemember() int {
	if s.remember == nil {
		return 0
	}
	return ui.PhoneTargetRows
}

// phoneParts are the heights of the title with the blank rows around it, the
// notes and the answers in room rows.
func (s *Screen) phoneParts(width, room int) (head, notes, buttons int) {
	room -= s.phoneRemember()
	head = 1 + len(ui.CardTitle(s.spec.Title, width)) + 1
	if s.notes != nil {
		notes = s.notes.VisualLineCount(max(1, width))
	}
	// Touch buttons leave room for two lines of the notes and a blank row.
	return head, notes, s.actions.TouchHeightBeside(width, head+min(notes, 2)+1, room)
}

func (s *Screen) phoneHeight(width, maxHeight int) int {
	head, notes, buttons := s.phoneParts(width, maxHeight)
	return min(maxHeight, head+notes+s.phoneRemember()+1+buttons+1)
}

// layoutPhone places the card. In a short room the notes scroll; the
// question and the answers stay.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	head, notes, buttons := s.phoneParts(r.W, r.H)
	remember := s.phoneRemember()
	pad := 1 // the row under the answers
	if head+min(notes, 1)+remember+1+buttons+pad > r.H {
		pad = 0
	}
	buttons = min(buttons, r.H)
	bottom := r.H - pad - buttons
	s.actions.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: buttons})
	if s.remember != nil {
		bottom = max(0, bottom-remember)
		s.remember.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: remember})
	}
	if s.notes != nil {
		s.notes.Layout(ctx, ui.Rect{Y: head, W: r.W, H: max(0, min(notes, bottom-1-head))})
	}
}

func (s *Screen) paintPhone(buf *surface.CellBuffer, ox, oy int) {
	r := s.Bounds()
	bg := s.tokens.Color(s.surface)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	ui.PaintCardTitle(buf, ox+r.X, oy+r.Y+1, ui.CardTitle(s.spec.Title, r.W), s.tokens, bg)
}
