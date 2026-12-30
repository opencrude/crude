package perfdash

import (
	"crude/tui/ui"
)

// Resource rows end in fixed columns: a share bar (when wide enough), the
// value and an optional second value.
const (
	resourceBarWidth   = 14
	resourceValueWidth = 10
	resourceExtraWidth = 6
	resourceBarMinW    = 56
)

// rowsBlock lists resources, one below the other.
func rowsBlock(rows []resourceRow, width int) block {
	blk := block{kind: blockRows, rows: rows}
	for _, row := range rows {
		blk.h += resourceRowHeight(row, width)
	}
	return blk
}

// resourceRowHeight gives the context of a name its own line on a narrow page,
// which has no room for it beside the values.
func resourceRowHeight(row resourceRow, width int) int {
	if row.detail != "" && width < resourceBarMinW {
		return 2
	}
	return 1
}

func resourceColumnsWidth(w int, extra bool) int {
	width := resourceValueWidth
	if extra {
		width += 1 + resourceExtraWidth
	}
	if w >= resourceBarMinW {
		width += resourceBarWidth + 1
	}
	return width
}

func paintResourceColumns(p *painter, x, y, w int, titles [2]string) {
	muted := p.tokens.Color(ui.ColorMuted)
	right := x + w
	if titles[1] != "" {
		right -= resourceExtraWidth
		p.text(right, y, resourceExtraWidth, padLeft(titles[1], resourceExtraWidth), muted, 0)
		right--
	}
	p.text(right-resourceValueWidth, y, resourceValueWidth, padLeft(titles[0], resourceValueWidth), muted, 0)
}

func paintResourceRow(p *painter, row resourceRow, x, y, w int, extra bool) {
	fg := p.tokens.Color(ui.ColorFg)
	muted := p.tokens.Color(ui.ColorMuted)
	columns := resourceColumnsWidth(w, extra)
	left := max(0, w-columns-1)
	labelFg := fg
	if row.sev > SeverityOK {
		labelFg = p.sevColor(row.sev)
	}
	end := p.text(x, y, left, row.label, labelFg, 0)
	if resourceRowHeight(row, w) > 1 {
		p.text(x+2, y+1, w-2, row.detail, muted, 0)
	} else if row.detail != "" && end-x+3 < left {
		p.text(end, y, left-(end-x), "  "+row.detail, muted, 0)
	}
	cx := x + w - columns
	if w >= resourceBarMinW {
		if row.share >= 0 {
			paintShareBar(p, cx, y, resourceBarWidth, row.share)
		}
		cx += resourceBarWidth + 1
	}
	p.text(cx, y, resourceValueWidth, padLeft(row.value, resourceValueWidth), fg, 0)
	cx += resourceValueWidth
	if extra {
		p.text(cx+1, y, resourceExtraWidth, padLeft(row.extra, resourceExtraWidth), muted, 0)
	}
}

// paintShareBar draws share of width cells in half cells.
func paintShareBar(p *painter, x, y, width int, share float64) {
	accent := p.tokens.Color(ui.ColorAccent2)
	track := p.tokens.Color(ui.ColorBorder)
	for i, glyph := range ui.ShareBar(width, share) {
		if glyph == 0 {
			p.set(x+i, y, ui.ShareTrack, track, p.bg)
			continue
		}
		p.set(x+i, y, glyph, accent, p.bg)
	}
}
