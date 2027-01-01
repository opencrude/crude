package details

import (
	"strconv"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// layoutRow keeps wrapping and activation on the same variable-height item.
type layoutRow struct {
	fact                 Row
	lines                []string
	column, top          int
	muted, bold, problem bool
}

func (s *Screen) titleColumn() int {
	if s.data.Icon != "" {
		return 2 + ui.RowIconColumns
	}
	return 2
}

func (s *Screen) rows(width int) []ui.VirtItem {
	inner := max(1, width-2)
	var items []ui.VirtItem
	var groupTitle string
	add := func(row layoutRow, height int) {
		fact := row.fact
		id, label := fact.ID, fact.Label
		if id == "" {
			id = "layout:" + strconv.Itoa(len(items))
		}
		// The shared collection exports names, not values. A compact row's
		// label can itself be private content, such as a running command.
		if fact.Compact {
			label = groupTitle
		}
		items = append(items, ui.VirtItem{ID: id, Label: label, Detail: fact.Value, Disabled: !fact.Action, Height: max(1, height), Payload: row})
	}
	s.title = nil
	subtitle := 0
	if s.phone {
		// The app bar of a phone names the page, so the subject leads the facts.
		row := layoutRow{fact: Row{Icon: s.data.Icon}, bold: true}
		if s.data.Icon != "" {
			row.column = ui.PhoneLabelCol - ui.PhoneMargin
		}
		subtitle = row.column
		row.lines = rendering.WordWrap(s.data.Title, max(1, inner-row.column))
		add(layoutRow{}, 1)
		add(row, len(row.lines))
	} else {
		room := max(1, s.width-4-s.titleColumn())
		s.title = rendering.WordWrap(s.data.Title, room)
		if len(s.title) > 3 {
			s.title = s.title[:3]
			s.title[2] = rendering.TruncateVisual(s.title[2], max(0, room-1), "") + "…"
		}
		if len(s.title) > 1 {
			add(layoutRow{bold: true, column: s.titleColumn() - 2, lines: s.title[1:]}, len(s.title)-1)
		}
	}
	if text := s.data.Subtitle; text != "" {
		lines := rendering.WordWrap(text, max(1, inner-subtitle))
		add(layoutRow{muted: true, problem: s.data.Problem, column: subtitle, lines: lines}, len(lines))
	}
	column := 0
	for _, group := range s.data.Groups {
		for _, row := range group.Rows {
			if row.Value != "" && !row.Compact && row.Meter == 0 {
				column = max(column, rendering.VisibleWidth(row.Label)+2)
			}
		}
	}
	column = min(14, column, max(0, inner-1))
	for _, group := range s.data.Groups {
		if len(group.Rows) == 0 {
			continue
		}
		if len(items) > 0 {
			add(layoutRow{}, 1)
		}
		if group.Title != "" {
			add(layoutRow{muted: true, lines: []string{group.Title}}, 1)
		}
		groupTitle = group.Title
		for _, fact := range group.Rows {
			row := layoutRow{fact: fact, column: column}
			switch {
			case fact.Compact || fact.Meter > 0:
				row.column = 0
				row.lines = []string{fact.Label}
			case fact.Value == "":
				row.column = 0
				if fact.Icon != "" {
					row.column = ui.RowIconColumns
					if s.phone {
						row.column = ui.PhoneLabelCol - ui.PhoneMargin
					}
				}
				row.lines = rendering.WordWrap(fact.Label, max(1, inner-row.column))
			case fact.Path:
				row.lines = []string{rendering.TruncateMiddleVisual(ui.ShortPath(fact.Value), inner-column, "…")}
			default:
				row.lines = rendering.WordWrap(fact.Value, inner-column)
			}
			height := max(1, len(row.lines))
			if s.phone {
				height = max(ui.PhoneTargetRows, height)
				row.top = (height - len(row.lines)) / 2
			}
			add(row, height)
		}
	}
	return items
}

func (s *Screen) paintTitle(b *surface.CellBuffer, x, y, width int) {
	if len(s.title) == 0 {
		return
	}
	t := s.tokens
	fill := t.Color(s.bg)
	col := s.titleColumn()
	room := width - 4 - col
	if room <= 0 {
		return
	}
	if s.data.Icon != "" {
		b.WriteString(x+2, y, s.data.Icon, t.Color(ui.ColorMuted), fill, 0)
	}
	text := s.title[0]
	if len(s.title) > 1 && s.list.Scroll().Offset() > 0 {
		text = s.data.Title
	}
	ui.WriteTitle(b, x+col, y, room, text, t.Color(ui.ColorFg), fill, cell.AttrBold, t)
}

func (s *Screen) paintRow(b *surface.CellBuffer, x, y, w int, item ui.VirtItem, local int, state ui.ControlState, ctx ui.PaintContext, t *ui.TokenSet) {
	row := item.Payload.(layoutRow)
	fact := row.fact
	bg := t.Color(s.bg)
	ink, muted := t.Color(ui.ColorFg), t.Color(ui.ColorMuted)
	if fact.Current {
		ink = t.Color(ui.ColorAccent)
		muted = ink
	}
	if fact.Action && !s.phone {
		switch {
		case state == ui.StateFocused:
			bg = t.TreeCursorBg()
			ink = t.TreeCursorFg()
			muted = ink
		case ctx.Hovered && item.ID == s.list.hover:
			bg = t.Color(ui.ColorHover)
		}
	}
	ui.FillRect(b, x, y, ui.Rect{W: w, H: 1}, cell.BlankCell(bg))
	x++
	w -= 2
	n := local - row.top
	if w <= 0 || n < 0 || n >= len(row.lines) {
		return
	}
	if fact.Line != nil {
		fact.Line.PaintDetail(b, x-1, y, w+2, ink, muted, bg, t, state == ui.StateFocused && !s.phone)
		return
	}
	if fact.Compact || fact.Meter > 0 {
		paintCompact(b, x, y, w, fact, ink, muted, bg, t, s.phone, state == ui.StateFocused)
		return
	}
	if n == 0 {
		if fact.Value != "" {
			b.WriteString(x, y, rendering.TruncateVisual(fact.Label, max(0, row.column-1), "…"), muted, bg, 0)
		} else if fact.Icon != "" && row.column < w {
			ui.PaintIcon(b, x, y, fact.Icon, muted, bg, s.phone, false)
		}
		if s.phone && fact.Action && fact.Value == "" && fact.Icon == "" && w > 2 {
			w -= 2
			b.WriteString(x+w+1, y, "›", muted, bg, 0) // a page opens
		}
	}
	if row.problem {
		ink = t.Color(ui.ColorError)
	} else if row.muted {
		ink = muted
	}
	var attr cell.Attrs
	if row.bold {
		attr = cell.AttrBold
	}
	if room := w - row.column; room > 0 {
		b.WriteString(x+row.column, y, rendering.TruncateVisual(row.lines[n], room, "…"), ink, bg, attr)
	}
}

func paintCompact(b *surface.CellBuffer, x, y, w int, f Row, ink, muted, bg cell.Color, t *ui.TokenSet, phone, focused bool) {
	if f.Meter > 0 {
		label := rendering.TruncateVisual(f.Value, w, "…")
		start := w - rendering.VisibleWidth(label)
		ui.PaintMeter(b, x, y, max(0, start-1), f.Meter, t.Color(f.MeterRole), t.Color(ui.ColorBorder), bg, t)
		b.WriteString(x+start, y, label, ink, bg, 0)
		return
	}
	end := x + w
	x += min(max(0, w-4), 2*f.Depth)
	tail := func(text string, role ui.SemanticColor) {
		width := rendering.VisibleWidth(text)
		if width == 0 || end-x < width+2 {
			return
		}
		color := t.Color(role)
		if focused && !phone {
			color = ink
		}
		end -= width
		b.WriteString(end, y, text, color, bg, 0)
		end--
	}
	if f.Removed > 0 {
		tail("-"+strconv.Itoa(f.Removed), ui.ColorDiffDeletion)
	}
	if f.Added > 0 {
		tail("+"+strconv.Itoa(f.Added), ui.ColorDiffAddition)
	}
	tail(f.End, f.EndRole)
	if f.FilePath != "" {
		color := cell.NoColor
		if focused && !phone {
			color = ink
		}
		x += t.PaintFileIcon(b, x, y, end-x, f.FilePath, color, bg)
	} else if f.Icon != "" && end-x > ui.RowIconColumns {
		ui.PaintIcon(b, x, y, f.Icon, muted, bg, phone, false)
		x += ui.RowIconColumns
	}
	if end > x {
		b.WriteString(x, y, rendering.TruncateVisual(f.Label, end-x, "…"), ink, bg, 0)
	}
}
