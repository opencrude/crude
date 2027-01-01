package question

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// On a phone a request is a card: the question, each choice as a touch
// target of its own with the write-in as the last one, and the decisions as
// touch buttons. It has no rail and no shortcuts. One question sends its
// answer from the card; more questions end with the review, as on a desktop.

const (
	// phoneChoiceCol is the column of a choice's text in its box, after its
	// mark, a large icon. The write-in's text is on the same column.
	phoneChoiceCol = ui.PhoneLabelCol
	// phoneInputRows is the most text rows of the write-in.
	phoneInputRows = input.MaxComposerTextRows
	// A short card puts its decisions at the right when the text keeps
	// phoneTextCols columns beside them, phoneSideGap apart.
	phoneTextCols = 28
	phoneSideGap  = 2
)

// SetPhone chooses between the card and the desktop form. The deck calls it
// before it measures the screen. The answers and drafts are kept.
func (s *Screen) SetPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone = on
	s.options.setPhone(on)
	s.paintInputs()
	if s.Count() == 0 {
		return
	}
	if s.reviewing {
		s.showReview()
		return
	}
	s.syncOptions()
	s.actions = s.newActions(s.actionButtons()...)
}

// paintInputs puts the write-ins on their fill.
func (s *Screen) paintInputs() {
	for index, composer := range s.composers {
		composer.SetSurfaceBackground(s.inputSurface(index))
	}
}

// inputSurface is the fill of a write-in: the deck's surface, or on a phone
// the field around the text, which looks like the other choices.
func (s *Screen) inputSurface(index int) ui.SemanticColor {
	switch {
	case !s.phone:
		return s.surface
	case index < len(s.choices) && containsCustom(s.choices[index]):
		return ui.ColorSelection
	}
	return ui.ColorPopupSubtleBg // ui.FilterSurface
}

// sendsDirectly reports a request that a phone sends without the review: one
// question, whose answer is on the screen.
func (s *Screen) sendsDirectly() bool { return s.phone && len(s.items) == 1 }

// phoneParts are the parts of the card at width in room rows: the width of
// the text, the heights of the question with its choices, of the write-in's
// field and of the decisions. The decisions stand under the text, or in a
// column at its right when the text is then narrower than the card.
func (s *Screen) phoneParts(width, room int) (text, reader, field, buttons int) {
	measure := func(width int) (reader, field int) {
		if !s.reviewing {
			field = min(phoneInputRows, s.inputNaturalH(max(1, width-s.phoneInputX()-ui.PhoneMargin), phoneInputRows)) + 2
		}
		return s.options.rowsAt(width), field
	}
	reader, field = measure(width)
	// Touch buttons leave room for the write-in, a blank row and one choice.
	buttons = s.actions.TouchHeightBeside(width, field+1+ui.PhoneTargetRows, room)
	if side := s.actions.TouchColumnWidth(); reader+field+1+buttons > room && width-side-phoneSideGap >= phoneTextCols {
		// A phone on its side is wide and short.
		if column := s.actions.TouchHeightBeside(side, 0, room); column > ui.PhoneTargetRows {
			text = width - side - phoneSideGap
			reader, field = measure(text)
			return text, reader, field, column
		}
	}
	return width, reader, field, buttons
}

func (s *Screen) phoneHeight(width, maxHeight int) int {
	text, reader, field, buttons := s.phoneParts(width, maxHeight)
	if text < width {
		return min(maxHeight, max(reader+field, buttons)+1)
	}
	return min(maxHeight, reader+field+1+buttons+1)
}

// layoutPhone places the card. A request taller than the room keeps its
// write-in and its decisions; the question and the choices scroll.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.railVisible = false
	s.divider.Layout(ctx, ui.Rect{})
	s.railGate.Layout(ctx, ui.Rect{})
	s.railScroll.Layout(ctx, ui.Rect{})
	if composer := s.currentComposer(); composer != nil {
		composer.SetPrompt("") // paintPhoneField paints the mark
	}
	text, reader, field, buttons := s.phoneParts(r.W, r.H)
	pad := 1 // the row under the card
	var bottom int
	if text < r.W {
		if buttons+pad > r.H {
			pad = 0
		}
		bottom = r.H - pad
		s.actions.Layout(ctx, ui.Rect{X: text + phoneSideGap, Y: bottom - buttons, W: r.W - text - phoneSideGap, H: buttons})
	} else {
		if field+2+buttons+pad > r.H {
			pad = 0
		}
		buttons = min(buttons, r.H)
		bottom = r.H - pad - buttons
		s.actions.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: buttons})
		bottom = max(0, bottom-1)
	}
	field = min(field, bottom)
	s.whole = reader <= bottom-field
	reader = min(reader, bottom-field)
	s.paneX, s.paneW = 0, text
	s.optionsGate.Layout(ctx, ui.Rect{W: text, H: reader})
	s.field, s.inputH = ui.Rect{}, 0
	if s.reviewing {
		s.inputGate.Layout(ctx, ui.Rect{})
		return
	}
	s.field = ui.Rect{Y: reader, W: text, H: field}
	edge := min(1, max(0, field-1)/2)
	s.inputH = max(0, field-2*edge)
	s.inputGate.Layout(ctx, ui.Rect{X: s.phoneInputX(), Y: reader + edge, W: max(0, text-s.phoneInputX()-ui.PhoneMargin), H: s.inputH})
}

// phoneInputX is the first column of the write-in in its field: after its
// mark while there are choices, as it reads as the last one.
func (s *Screen) phoneInputX() int {
	if item, ok := s.currentItem(); ok && len(item.Options) > 0 {
		return phoneChoiceCol
	}
	return ui.PhoneMargin
}

// paintPhoneField paints the field around the write-in with its mark.
func (s *Screen) paintPhoneField(buf *surface.CellBuffer, ox, oy int) {
	item, ok := s.currentItem()
	if !ok || s.field.Empty() {
		return
	}
	fill := s.tokens.Color(s.inputSurface(s.index))
	// The write-in is the last row of the choices while they are in view.
	card := ui.CardRow{JoinAbove: len(item.Options) > 0 && s.whole, Rule: phoneChoiceCol}
	for row := range s.field.H {
		card.Paint(buf, ox+s.field.X, oy+s.field.Y+row, s.field.W, row, s.field.H, s.tokens, fill, s.tokens.Color(s.surface))
	}
	if len(item.Options) > 0 {
		paintMark(buf, ox+s.field.X, oy+s.inputGate.Bounds().Y, ui.ChoiceMark(s.tokens, item.Multiple, containsCustom(s.choices[s.index])), containsCustom(s.choices[s.index]), fill, s.tokens)
	}
}

// paintMark paints the mark of the choice whose box starts at column x.
func paintMark(buf *surface.CellBuffer, x, y int, mark string, chosen bool, fill cell.Color, tokens *ui.TokenSet) {
	ink := tokens.Color(ui.ColorMuted)
	if chosen {
		ink = tokens.Color(ui.ColorAccent2)
	}
	ui.PaintIcon(buf, x+ui.PhoneMargin, y, mark, ink, fill, true, false)
}

// phoneItems are the reading rows of the current question: a quiet heading
// when it says something, the question, then the choices.
func (s *Screen) phoneItems(item Item) []ui.ListItem {
	var items []ui.ListItem
	if heading := s.phoneHeading(item); heading != "" {
		items = append(items, ui.ListItem{ID: "title", Label: heading, Header: true})
	}
	items = append(items, ui.ListItem{ID: "question", Label: item.Question, Disabled: true})
	options := optionItems(s.tokens, item, s.choices[s.index])
	for index := range options {
		options[index].Icon = ui.ChoiceMark(s.tokens, item.Multiple, options[index].Active)
	}
	return append(items, options...)
}

func (s *Screen) phoneHeading(item Item) string {
	if len(s.items) == 1 {
		return item.Header
	}
	_, place := s.titleDetailFor(item)
	return place
}

// phoneReviewItems are the rows of the review: each question with its
// answer. A tap on one opens it again.
func (s *Screen) phoneReviewItems() []ui.ListItem {
	rows := []ui.ListItem{{ID: "question", Label: "Review your answers", Disabled: true}}
	for index, item := range s.items {
		answer := s.answers[index]
		if strings.TrimSpace(answer) == "" {
			answer = notAnswered
		}
		rows = append(rows, ui.ListItem{ID: reviewRowID(index), Label: item.Question, Detail: answer, Payload: index})
	}
	return rows
}

// reflowPhone wraps one row of the card. A choice or a review entry is a box
// with a blank row above and below its text; the question has a blank row
// under it, and the first row one above it.
func (a *answerList) reflowPhone(index int, item ui.ListItem, width int) (wrappedAnswer, int) {
	row := wrappedAnswer{source: item, phone: true}
	room := width
	if item.Selectable() {
		row.boxed, row.top = true, 1
		row.indent = ui.PhoneMargin
		if item.Icon != "" {
			row.indent = phoneChoiceCol
		}
		// The choices and the write-in below them are one card.
		row.card.Rule = row.indent
		row.card.JoinAbove = index > 0 && a.items[index-1].Selectable()
		row.card.JoinBelow = item.Icon != ""
		if index+1 < len(a.items) {
			row.card.JoinBelow = a.items[index+1].Selectable()
		}
		room -= row.indent + ui.PhoneMargin
	} else if index == 0 {
		row.top = 1
	}
	row.lines = wrapAnswer(item.Label, max(1, room))
	row.labelRows = len(row.lines)
	if item.Detail != "" {
		row.lines = append(row.lines, wrapAnswer(item.Detail, max(1, room))...)
	}
	height := row.top + len(row.lines)
	if row.boxed || !item.Header {
		height++
	}
	return row, height
}

// moreIcon says that the card has more choices below its last line.
var moreIcon = ui.ActionIcon{Text: "↓", Nerd: "\U000f0140"}

// paintMore marks a card that is cut: a phone has no scrollbar, and the rows can
// end exactly between two choices.
func (a *answerList) paintMore(buf *surface.CellBuffer, ox, oy int) {
	r, scroll, tokens := a.Bounds(), a.Scroll(), a.tokens
	if tokens == nil || r.H < 2 || scroll.Offset()+scroll.Viewport() >= scroll.Content() {
		return
	}
	end, y := ox+r.X+r.W-ui.PhoneMargin, oy+r.Y+r.H-2
	ui.PaintEndIcon(buf, end, y, moreIcon.ForFont(tokens.NerdFont()), tokens.Color(ui.ColorMuted), buf.Get(end-1, y).BG, false)
}

// paintPhoneRow paints one line of the card. A chosen answer has the
// selection fill; a finger has no cursor, so nothing else is highlighted.
func (a *answerList) paintPhoneRow(buf *surface.CellBuffer, x, y, width int, row wrappedAnswer, height, localRow int, tokens *ui.TokenSet) {
	behind := tokens.Color(a.surface)
	bg := behind
	if row.boxed {
		bg = ui.FilterSurface(tokens)
		if row.source.Active {
			bg = tokens.Color(ui.ColorSelection)
		}
		row.card.Paint(buf, x, y, width, localRow, height, tokens, bg, behind)
	} else {
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	}
	line := localRow - row.top
	if line < 0 || line >= len(row.lines) {
		return
	}
	if line == 0 && row.source.Icon != "" {
		paintMark(buf, x, y, row.source.Icon, row.source.Active, bg, tokens)
	}
	ink, attr := tokens.Color(ui.ColorFg), cell.Attrs(0)
	switch {
	case row.source.Header, row.source.Detail != "" && line < row.labelRows:
		ink = tokens.Color(ui.ColorMuted) // the heading, and a question above its answer
	case !row.boxed, row.source.Active:
		attr = cell.AttrBold
	}
	buf.WriteString(x+row.indent, y, rendering.TruncateVisual(row.lines[line], max(0, width-row.indent), ""), ink, bg, attr)
	switch {
	case row.labelRows >= len(row.lines):
	case line < row.labelRows:
		tokens.OffsetLine(buf, x+row.indent, y, x+width, ui.LeadTitle)
	default:
		tokens.OffsetLine(buf, x+row.indent, y, x+width, ui.LeadNote)
	}
}
