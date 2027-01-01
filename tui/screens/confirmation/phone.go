package confirmation

import (
	"strings"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/conversation"
)

// phoneCard is a request on a phone: what the agent asks, the exact command
// or target in a box of its own, what there is to know about it, and the
// answers as touch buttons. It has no field names, tool names or shortcuts,
// which a desktop form shows beside the same details.
type phoneCard struct {
	on      bool
	title   string
	kind    string       // the operation, under the title
	command *ui.TextArea // nil without a target
	notes   *ui.TextArea // nil without notes
	box     ui.Rect      // the rounded box around the command
}

// SetPhone chooses between the card and the form. The deck calls it before it
// measures the screen.
func (s *Screen) SetPhone(on bool) {
	if s.phone.on != on {
		s.phone.on = on
		s.buildPhone()
	}
}

// buildPhone reads the request into the card.
func (s *Screen) buildPhone() {
	s.phone = phoneCard{on: s.phone.on}
	s.actions.SetShowRule(!s.phone.on) // the box and the blank rows part the card
	if !s.phone.on {
		return
	}
	d := s.details
	var notes []string
	if d.Operation == conversation.ModelSwitchOperation {
		s.phone.title = "Switch to " + d.Target + "?"
		notes = []string{modelSwitchNote}
	} else {
		s.phone.title, s.phone.kind = d.Question, d.operationLabel()
		if d.Target != "" {
			s.phone.command = ui.NewCardText(ui.NewID(ScreenID, "command"), d.Target, ui.ColorFg, s.tokens)
		}
		for _, note := range []struct{ label, value string }{
			{"", d.Reason}, {"Folder: ", d.Directory}, {"", d.Suggestion}, {"Auto Review: ", d.AutoReview},
		} {
			if note.value != "" {
				notes = append(notes, note.label+note.value)
			}
		}
	}
	if len(notes) > 0 {
		s.phone.notes = ui.NewCardText(ui.NewID(ScreenID, "notes"), strings.Join(notes, "\n"), ui.ColorMuted, s.tokens)
	}
	s.paintPhoneSurfaces()
}

// paintPhoneSurfaces puts the texts on the current theme's fills.
func (s *Screen) paintPhoneSurfaces() {
	if s.phone.command != nil {
		s.phone.command.SetTokens(s.tokens)
		s.phone.command.SetBackgroundColor(ui.FilterSurface(s.tokens))
	}
	if s.phone.notes != nil {
		s.phone.notes.SetTokens(s.tokens)
		s.phone.notes.SetBackgroundColor(s.tokens.Color(s.surface))
	}
}

func (s *Screen) phoneChildren() []ui.Component {
	var children []ui.Component
	if s.phone.command != nil {
		children = append(children, s.phone.command)
	}
	if s.phone.notes != nil {
		children = append(children, s.phone.notes)
	}
	if s.remember != nil {
		children = append(children, s.remember)
	}
	return append(children, s.actions)
}

// phoneRows are the heights of the card's parts at width: the title with the
// kind and the blank rows around them, the command's box, the notes with
// their blank row, and the switch.
func (s *Screen) phoneRows(width int) (head, command, notes, remember int) {
	head = 1 + len(ui.CardTitle(s.phone.title, width)) + 1
	if s.phone.kind != "" || s.details.riskLabel() != "" {
		head++
	}
	if s.phone.command != nil {
		command = s.phone.command.VisualLineCount(max(1, ui.TouchBoxText(ui.Rect{W: width}).W)) + 2
	}
	if s.phone.notes != nil {
		notes = s.phone.notes.VisualLineCount(max(1, width))
		if command > 0 {
			notes++
		}
	}
	if s.remember != nil {
		remember = ui.PhoneTargetRows
	}
	return head, command, notes, remember
}

// phoneButtons is the height of the answers in room rows: touch buttons when
// at least one line of the command fits beside them, else one compact row.
func (s *Screen) phoneButtons(width, room int) int {
	return s.actions.TouchHeightBeside(width, 4, room) // a line in its box and a blank row
}

func (s *Screen) phoneHeight(width, maxHeight int) int {
	head, command, notes, remember := s.phoneRows(width)
	buttons := s.phoneButtons(width, maxHeight-head-remember)
	return min(maxHeight, head+command+notes+remember+1+buttons+1)
}

// layoutPhone places the card. A request taller than the room keeps its title
// and its answers; the command and the notes scroll.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	head, command, notes, remember := s.phoneRows(r.W)
	buttons := min(r.H, s.phoneButtons(r.W, r.H-head-remember))
	pad := 1 // the row under the buttons
	if head+3+remember+1+buttons+pad > r.H {
		pad = 0
	}
	bottom := r.H - pad - buttons
	s.actions.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: buttons})
	bottom = max(0, bottom-1)
	if s.remember != nil {
		bottom = max(0, bottom-remember)
		s.remember.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: remember})
	}
	room := max(0, bottom-head)
	if command+notes > room {
		// The command is what the person decides about: it goes first, and
		// the notes keep at least their first lines.
		notes = min(notes, max(room-command, min(room/3, 4)))
		command = min(command, room-notes)
	}
	s.phone.box = ui.Rect{}
	if s.phone.command != nil {
		s.phone.box = ui.Rect{Y: head, W: r.W, H: command}
		s.phone.command.Layout(ctx, ui.TouchBoxText(s.phone.box))
	}
	if s.phone.notes != nil {
		y := head + command
		if command > 0 {
			y, notes = y+1, max(0, notes-1)
		}
		s.phone.notes.Layout(ctx, ui.Rect{Y: y, W: r.W, H: notes})
	}
}

func (s *Screen) paintPhone(buf *surface.CellBuffer, ox, oy int) {
	r := s.Bounds()
	bg := s.tokens.Color(s.surface)
	x := ox + r.X
	y := ui.PaintCardTitle(buf, x, oy+r.Y+1, ui.CardTitle(s.phone.title, r.W), s.tokens, bg)
	// What it does, and how much it can change in the color of that.
	if kind := s.phone.kind; kind != "" {
		buf.WriteString(x, y, kind, s.tokens.Color(ui.ColorMuted), bg, 0)
		x += rendering.VisibleWidth(kind)
		if risk := s.details.riskLabel(); risk != "" {
			buf.WriteString(x, y, " · ", s.tokens.Color(ui.ColorMuted), bg, 0)
			x += 3
		}
	}
	if risk := s.details.riskLabel(); risk != "" {
		buf.WriteString(x, y, risk, s.tokens.Color(riskColor(s.details.Risk)), bg, 0)
	}
	if !s.phone.box.Empty() {
		ui.PaintRoundedRect(buf, ox+r.X, oy+r.Y, s.phone.box, ui.FilterSurface(s.tokens), bg, s.tokens)
	}
}

// riskColor is the ink of a riskLabel.
func riskColor(risk string) ui.SemanticColor {
	switch risk {
	case "blocked", "destructive":
		return ui.ColorError
	case "project-write", "write", "network", "unknown":
		return ui.ColorWarning
	case "safe":
		return ui.ColorSuccess
	}
	return ui.ColorMuted
}
