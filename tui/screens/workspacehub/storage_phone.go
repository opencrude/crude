package workspacehub

import (
	"time"

	"crude/workspace/projectstore"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// On a phone the Storage page is the storage page of a native settings app:
// the whole size, one bar with the share of each kind of data, then a list
// with an icon in the color of its share. A kind that can be cleaned has an
// icon button at the end of its row. What takes no space is not listed.

const (
	// phoneStorageBar is the row of the bar: the size, when it was measured
	// and a blank row stand above it.
	phoneStorageBar  = 3
	phoneStorageRows = phoneStorageBar + ui.PhoneGroupGap // a kind of data brings the second blank row
	phoneRowText     = ui.PhoneLabelCol - ui.PhoneMargin
)

// phoneClean reports whether the kind of data has a cleanup to offer now, or
// one that runs.
func (s *Storage) phoneClean(id string) bool {
	button := s.clean[id]
	return button != nil && (!button.Disabled() || s.data.Busy == id)
}

// layoutPhoneRows places a row for each kind: a blank row, the name, the size
// with its dates, what it holds, and a blank row, as in every phone list.
func (s *Storage) layoutPhoneRows(width int) int {
	height, now := phoneStorageRows, s.now()
	for _, c := range s.data.Report.Categories {
		if c.Bytes == 0 {
			continue
		}
		textW := width - phoneRowText
		if s.phoneClean(c.ID) {
			textW -= ui.PhoneIconCols + 1
		}
		detail := append([]string{join(rendering.FormatBytes(c.Bytes), s.dates(c, now))}, rendering.WordWrap(s.detail(c), max(1, textW))...)
		s.rows[c.ID] = categoryRows{title: height + 1, action: height, detail: detail}
		height += 3 + len(detail)
	}
	if s.data.Notice != "" {
		height += 2
	}
	return height
}

func (s *Storage) layoutPhoneActions(ctx ui.LayoutContext) {
	for _, id := range cleanupOrder {
		rows, ok := s.rows[id]
		if !ok || !s.phoneClean(id) {
			continue
		}
		button := s.clean[id]
		button.SetLabel(categories[id].cleanup)
		button.SetIcon(categories[id].clean, 0)
		if y := rows.action - s.scroll.model.Offset(); y >= 0 && y+ui.PhoneNotedRows <= s.scroll.model.Viewport() {
			button.Layout(ctx, ui.Rect{X: max(0, s.scroll.width-ui.PhoneIconCols), Y: y, W: ui.PhoneIconCols, H: ui.PhoneNotedRows})
		}
	}
}

func (s *Storage) paintPhone(p pen, now time.Time) {
	report := s.data.Report
	size := rendering.FormatBytes(report.Bytes)
	end := p.text(0, 0, p.width, size, ui.ColorFg, cell.AttrBold)
	p.text(end, 0, p.width-end, " kept for this workspace", ui.ColorMuted, 0)
	switch {
	case s.data.Loading:
		p.text(0, 1, p.width, "Measuring…", ui.ColorMuted, 0)
	case !s.data.Read.IsZero():
		p.text(0, 1, p.width, "Measured "+ui.RelativeAge(s.data.Read, now), ui.ColorMuted, 0)
	}
	p.lead(0, 0, 1)
	s.paintShares(p, phoneStorageBar, s.tokens.ShapeCells())
	for _, c := range report.Categories {
		rows, ok := s.rows[c.ID]
		if !ok {
			continue
		}
		info := categories[c.ID]
		p.icon(0, rows.title, info.icon, info.role, true)
		p.text(phoneRowText, rows.title, p.width-phoneRowText, info.label, ui.ColorFg, 0)
		for i, line := range rows.detail {
			p.text(phoneRowText, rows.title+1+i, p.width-phoneRowText, line, ui.ColorMuted, 0)
		}
		p.text(phoneRowText, rows.title+1, p.width-phoneRowText, rendering.FormatBytes(c.Bytes), ui.ColorFg, 0)
		if s.data.Busy == c.ID {
			p.right(0, rows.title, p.width-ui.PhoneIconCols-1, "Working…", ui.ColorMuted, 0)
		}
		p.lead(phoneRowText, rows.title, len(rows.detail))
	}
}

// paintShares draws one bar that shows every category's share, in the colors
// of its rows. rounded ends the bar in half circles.
func (s *Storage) paintShares(p pen, row int, rounded bool) {
	report, width := s.data.Report, p.width
	last := -1
	for index, c := range report.Categories {
		if c.Bytes > 0 {
			last = index
		}
	}
	x := 0
	for index, c := range report.Categories {
		if report.Bytes <= 0 || c.Bytes <= 0 {
			continue
		}
		cells := int(float64(c.Bytes) / float64(report.Bytes) * float64(width))
		if index == last || x+cells > width {
			cells = width - x
		}
		for i := range max(1, cells) {
			glyph := '█'
			switch {
			case rounded && x+i == 0:
				glyph = ui.FirstRune(ui.PillLeft, glyph)
			case rounded && x+i == width-1:
				glyph = ui.FirstRune(ui.PillRight, glyph)
			}
			if x+i < width {
				p.glyph(x+i, row, glyph, categories[c.ID].role)
			}
		}
		x += max(1, cells)
	}
	for ; x < width; x++ {
		p.glyph(x, row, '·', ui.ColorBorder)
	}
}

var _ ui.PhoneMenu = (*Storage)(nil)

// storageIcon is the picture of a kind of data. Without the icon font it is a
// square in the color of its share.
func storageIcon(nerd string) ui.ActionIcon { return ui.ActionIcon{Text: "■", Nerd: nerd} }

var categories = map[string]category{
	projectstore.StorageSessions:  {label: "Chats", role: ui.ColorAccent, icon: storageIcon(ui.AgentIcon.Nerd)},
	projectstore.StorageSubagents: {label: "Sub-agents", role: ui.ColorAccent2, icon: storageIcon("\U000f04aa")},
	projectstore.StorageTemporary: {label: "Temporary files", role: ui.ColorWarning, icon: storageIcon("\uf0c5"), cleanup: "Remove…", clean: ui.TrashIcon},
	projectstore.StorageHistory:   {label: "Local History", role: ui.ColorSuccess, icon: storageIcon(ui.HistoryIcon.Nerd), cleanup: "Clean up…", clean: ui.BroomIcon},
	projectstore.StorageWorktrees: {label: "Worktrees", role: ui.ColorDiffFile, icon: storageIcon(ui.BranchIcon.Nerd), cleanup: "Remove finished…", clean: ui.TrashIcon},
	projectstore.StorageIndex:     {label: "Workspace index", role: ui.ColorDiffHunk, icon: storageIcon(ui.DatabaseIcon.Nerd)},
	projectstore.StorageOther:     {label: "Other", role: ui.ColorMuted, icon: storageIcon("\uf187")},
}
