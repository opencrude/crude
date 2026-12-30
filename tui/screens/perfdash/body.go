package perfdash

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	minCardWidth = 30
	minTileGap   = 3
	tileHeight   = 3 // the value, its label and a blank row

	findingIndent = 2 // the width of the severity glyph
	cardGap       = 2
	chartRows     = 4
	cardHeight    = chartRows + 2
	blockGap      = 1
)

type blockKind uint8

const (
	blockVerdict blockKind = iota
	blockTiles
	blockFinding
	blockAction
	blockHeading
	blockCards
	blockTable
	blockEvents
	blockText
	blockRows
)

type tile struct {
	label string
	value string
	sev   perfdata.Severity
}

// block is one laid-out piece of the scrollable body. y is in content rows.
type block struct {
	kind     blockKind
	y, h     int
	text     string
	lines    []string // the verdict, wrapped
	status   string   // stands at the end of the verdict's first line
	sev      perfdata.Severity
	tiles    []tile
	finding  perfdata.Finding
	button   *ui.Button
	cards    []card
	cardW    int
	table    tableBlockData
	rowLimit int
	events   []processedEvent
	rows     []resourceRow
	// columns titles the value columns of a heading over rows.
	columns [2]string
	// target is the section a click on this block opens (overview only).
	target string
}

// body is the scrollable dashboard content: it lays out blocks for the
// active section and paints only the rows in view.
type body struct {
	ui.Base
	touch  bool
	owner  *Screen
	blocks []block
	scroll *ui.ScrollModel
	width  int
	hoverX int
	hoverY int // content row; -1 when the pointer is outside
}

func newBody(owner *Screen) *body {
	return &body{Base: ui.NewBase(BodyID), owner: owner, scroll: ui.NewScrollModel(), hoverY: -1}
}

func (b *body) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (b *body) Layout(ctx ui.LayoutContext, r ui.Rect) {
	b.SetBounds(r)
	if r.W != b.width || b.touch != ctx.Touch {
		b.width, b.touch = r.W, ctx.Touch
		b.rebuild()
	}
	b.scroll.SetViewport(r.H)
	for i := range b.blocks {
		blk := &b.blocks[i]
		if btn := blk.button; btn != nil {
			pos := ui.Rect{}
			if y := blk.y - b.scroll.Offset(); y >= 0 && y+blk.h <= r.H {
				pos = ui.Rect{Y: y, W: btn.Measure(ctx, ui.Loose(r.W, blk.h)).W, H: blk.h}
			}
			btn.Layout(ctx, pos)
		}
	}
}

func (b *body) Children() []ui.Component {
	var visible []ui.Component
	for i := range b.blocks {
		blk := &b.blocks[i]
		if blk.button != nil && !blk.button.Bounds().Empty() {
			visible = append(visible, blk.button)
		}
	}
	return visible
}

// rebuild lays the active section out for the current width.
func (b *body) rebuild() {
	s := b.owner
	width := max(b.width, 1)
	var blocks []block
	y := 0
	push := func(blk block) {
		blk.y = y
		blocks = append(blocks, blk)
		y += blk.h
	}
	gap := func() { y += blockGap }
	if !s.hasData {
		push(block{kind: blockText, h: 1, text: "Measuring memory, CPU and disk"})
		b.install(blocks, y)
		return
	}
	d := s.data
	switch s.section {
	case SectionOverview:
		sev, verdict := Verdict(s.findings)
		push(b.verdictBlock(verdict, sev, width))
		tiles := overviewTiles(d)
		if tileColumns(tiles, width) > 0 {
			gap()
		}
		push(block{kind: blockTiles, h: tileRows(tiles, width), tiles: tiles})
		if len(s.findings) > 0 {
			gap()
			for i, f := range s.findings {
				if i >= 8 && f.Severity != SeverityCrit {
					break
				}
				label, until := s.alertLabel(f.Kind)
				if !until.IsZero() {
					f.Detail += " · Muted until " + until.Format("15:04")
				}
				detail := findingDetail(f, width)
				push(block{kind: blockFinding, finding: f, h: 1 + len(detail), lines: detail, target: f.Section})
				if (f.Severity == SeverityCrit || !until.IsZero()) && f.Kind != "" {
					button := s.newButton(ui.NewID(BodyID, fmt.Sprintf("mute-%s-%d", f.Kind, i)), label, ActionMute+f.Kind)
					button.SetWheelTarget(BodyID)
					h := 1
					if b.touch {
						h = ui.PhoneTargetRows
					}
					push(block{kind: blockAction, button: button, h: h})
				}
			}
		}
		gap()
		y = b.pushCards(&blocks, y, d, overviewRefs, true)
		if events := d.events(); len(events) > 0 {
			push(block{kind: blockHeading, h: 1, text: "Recent events", target: SectionEvents})
			push(block{kind: blockEvents, h: min(len(events), 5), events: events})
		}
	case SectionResources:
		views := resources(d)
		if len(views) == 0 {
			push(block{kind: blockText, h: 1, text: "Resource usage is not available yet."})
			break
		}
		for _, view := range views {
			tiles := resourceTiles(view)
			push(block{kind: blockTiles, h: tileRows(tiles, width), tiles: tiles})
			gap()
			rows := processRows(view)
			push(block{kind: blockHeading, h: 1, text: "Processes · " + view.Label, columns: [2]string{"memory", "cpu"}})
			push(rowsBlock(rows, width))
			if disk := view.Disk; disk != nil {
				gap()
				push(block{kind: blockHeading, h: 1, text: diskHeading(disk, d.Fetched), columns: [2]string{"size"}})
				if rows := diskPartRows(disk); len(rows) > 0 {
					push(rowsBlock(rows, width))
				}
				if rows := workspaceRows(disk); len(rows) > 0 {
					gap()
					push(block{kind: blockHeading, h: 1, text: workspacesHeading(disk), columns: [2]string{"size"}})
					push(rowsBlock(rows, width))
				}
				if note := orphanNote(disk); note != "" {
					gap()
					for _, line := range rendering.WordWrap(note, width) {
						push(block{kind: blockText, h: 1, text: line})
					}
				}
			}
		}
	case SectionEvents:
		events := d.events()
		if len(events) == 0 {
			push(block{kind: blockText, h: 1, text: "No stalls, failures or blocking calls in this window."})
			break
		}
		for i, event := range events {
			push(block{kind: blockEvents, h: 1, events: events[i : i+1]})
			detail := event.StackNote
			if len(event.Stack) > 0 {
				detail = "Sample: " + event.Stack[0]
			}
			if detail != "" {
				for _, line := range rendering.WordWrap(detail, width) {
					push(block{kind: blockText, h: 1, text: line})
				}
			}
		}
	default:
		refs := sectionRefs(d, s.section)
		if len(refs) == 0 {
			push(block{kind: blockText, h: 1, text: "Nothing recorded here yet in this window."})
			break
		}
		var charts, tables []seriesRef
		for _, ref := range refs {
			if d.isTable(ref) {
				tables = append(tables, ref)
			} else {
				charts = append(charts, ref)
			}
		}
		y = b.pushCards(&blocks, y, d, charts, false)
		for _, ref := range tables {
			table, ok := buildTable(d, ref)
			if !ok {
				continue
			}
			rows := min(len(table.rows), 12)
			push(block{kind: blockTable, h: 2 + rows, table: table, rowLimit: rows})
			gap()
		}
	}
	b.install(blocks, y)
}

// pushCards lays refs out as rows of chart cards.
func (b *body) pushCards(blocks *[]block, y int, d Data, refs []seriesRef, overview bool) int {
	var cards []card
	for _, ref := range refs {
		if c, ok := buildCard(d, d.resolve(ref)); ok {
			cards = append(cards, c)
		}
	}
	if len(cards) == 0 {
		return y
	}
	columns := max(1, (b.width+cardGap)/(minCardWidth+cardGap))
	cardW := max(1, (b.width-cardGap*(columns-1))/columns)
	for start := 0; start < len(cards); start += columns {
		row := cards[start:min(len(cards), start+columns)]
		blk := block{kind: blockCards, y: y, h: cardHeight, cards: row, cardW: cardW}
		if overview {
			blk.target = "cards"
		}
		*blocks = append(*blocks, blk)
		y += cardHeight + blockGap
	}
	return y
}

func (b *body) install(blocks []block, content int) {
	b.blocks = blocks
	b.scroll.SetContent(content)
	b.scroll.Clamp()
}

// chartPoints is the widest chart in columns: the snapshot resolution worth
// requesting.
func (b *body) chartPoints() int {
	if b.width <= 0 {
		return metrics.HistorySeconds // not laid out yet: full resolution
	}
	columns := max(1, (b.width+cardGap)/(minCardWidth+cardGap))
	return max(8, (b.width-cardGap*(columns-1))/columns)
}

func overviewTiles(d Data) []tile { return tilesFrom(perfdata.OverviewHeadlines(perfdata.Data(d))) }

func tileWidth(t tile) int {
	return rendering.VisibleWidth(t.label) + 1 + rendering.VisibleWidth(t.value)
}

const tileSeparator = "  │  "

// findingDetail is the explanation of a finding when it does not fit after the
// title: its lines stand below it, for the advice must not be cut.
func findingDetail(f perfdata.Finding, width int) []string {
	if f.Detail == "" || findingIndent+rendering.VisibleWidth(f.Title)+3+rendering.VisibleWidth(f.Detail) <= width {
		return nil
	}
	return rendering.WordWrap(f.Detail, max(1, width-findingIndent))
}

// verdictBlock puts the diagnosis on one line with the window at its end. A
// narrow page wraps the diagnosis, and its Window button names the window.
func (b *body) verdictBlock(verdict string, sev perfdata.Severity, width int) block {
	const glyphW = 2
	blk := block{kind: blockVerdict, sev: sev, lines: []string{verdict}, status: b.owner.statusLine()}
	if glyphW+rendering.VisibleWidth(verdict)+2+rendering.VisibleWidth(blk.status) > width {
		blk.status = ""
		blk.lines = rendering.WordWrap(verdict, max(1, width-glyphW))
		if b.owner.paused {
			blk.lines = append(blk.lines, b.owner.statusLine())
		}
	}
	blk.h = len(blk.lines)
	return blk
}

// tileRows is the height of the figures at width (tileColumns).
func tileRows(tiles []tile, width int) int {
	switch columns := tileColumns(tiles, width); columns {
	case 0:
		return tileLines(tiles, width)
	case 1:
		return len(tiles)
	default:
		return (len(tiles)+columns-1)/columns*tileHeight - 1
	}
}

// tileColumns says how the figures stand at width: 0 runs them on over up to
// three lines, 1 lists them with the values at the end, and more is a grid
// with each value above its label. A narrow page always lists them: the
// values change all the time, and the page must not change its shape with
// them.
func tileColumns(tiles []tile, width int) int {
	if width < resourceBarMinW {
		return 1
	}
	if tileLines(tiles, width) <= 3 {
		return 0
	}
	widest := 1
	for _, t := range tiles {
		widest = max(widest, rendering.VisibleWidth(t.label), rendering.VisibleWidth(t.value))
	}
	return max(1, (width+minTileGap)/(widest+minTileGap))
}

func tileLines(tiles []tile, width int) int {
	rows, x := 1, 0
	sep := rendering.VisibleWidth(tileSeparator)
	for i, t := range tiles {
		w := tileWidth(t)
		if i > 0 && x+sep+w > width {
			rows++
			x = 0
		} else if i > 0 {
			x += sep
		}
		x += w
	}
	return rows
}

// --- input -------------------------------------------------------------------

func (b *body) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventMouseWheel:
		b.scroll.ScrollBy(evt.WheelDelta())
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
	case ui.EventMouseMotion:
		x, y := ctx.LocalX, ctx.LocalY+b.scroll.Offset()
		if ctx.LocalX < 0 || ctx.LocalY < 0 || ctx.LocalY >= b.Bounds().H {
			y = -1
		}
		if x != b.hoverX || y != b.hoverY {
			b.hoverX, b.hoverY = x, y
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		if section := b.targetAt(ctx.LocalX, ctx.LocalY+b.scroll.Offset()); section != "" {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionSection, Payload: section}, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: b.ID()}}
	case ui.EventKey:
		switch evt.Key.Code {
		case tea.KeyUp:
			b.scroll.ScrollBy(-1)
		case tea.KeyDown:
			b.scroll.ScrollBy(1)
		case tea.KeyPgUp:
			b.scroll.ScrollBy(-max(1, b.Bounds().H-1))
		case tea.KeyPgDown:
			b.scroll.ScrollBy(max(1, b.Bounds().H-1))
		case tea.KeyHome:
			b.scroll.ScrollTo(0)
		case tea.KeyEnd:
			b.scroll.ScrollTo(b.scroll.MaxOffset())
		default:
			return ui.EventResult{}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
	}
	return ui.EventResult{}
}

// ClearHover drops the hover readout when the pointer leaves the dashboard.
func (b *body) clearHover() bool {
	if b.hoverY < 0 {
		return false
	}
	b.hoverY = -1
	return true
}

// targetAt maps a content position to the section a click opens.
func (b *body) targetAt(x, y int) string {
	for _, blk := range b.blocks {
		if y < blk.y || y >= blk.y+blk.h {
			continue
		}
		switch blk.kind {
		case blockFinding:
			return blk.target
		case blockHeading:
			return blk.target
		case blockCards:
			if blk.target == "" {
				return ""
			}
			if i := x / (blk.cardW + cardGap); i < len(blk.cards) && x-i*(blk.cardW+cardGap) < blk.cardW {
				return sectionOfRef(blk.cards[i].ref)
			}
		case blockEvents:
			return SectionEvents
		}
	}
	return ""
}

func sectionOfRef(ref seriesRef) string {
	for section, refs := range curated {
		for _, r := range refs {
			if r.name == ref.name {
				return section
			}
		}
	}
	return SectionUI
}

// --- paint -------------------------------------------------------------------

type painter struct {
	buf    *surface.CellBuffer
	tokens *ui.TokenSet
	bg     cell.Color
	// clip rows in buffer coordinates
	top, bottom int
}

func (p *painter) text(x, y, maxW int, text string, fg cell.Color, attr cell.Attrs) int {
	if maxW <= 0 || y < p.top || y >= p.bottom {
		return x
	}
	if rendering.VisibleWidth(text) > maxW {
		text = rendering.TruncateVisual(text, maxW, "…")
	}
	return p.buf.WriteString(x, y, text, fg, p.bg, attr)
}

func (p *painter) link(x, y, maxW int, label string, hovered bool) int {
	if maxW <= 0 || y < p.top || y >= p.bottom {
		return x
	}
	label = rendering.TruncateVisual(label, maxW, "…")
	w := rendering.VisibleWidth(label)
	link := ui.RowLink{W: w, H: 1, Label: label, Ink: ui.ColorAccent2}
	link.Paint(p.buf, x, y, p.tokens, p.bg, ui.ResolveControlState(false, false, false, false, hovered))
	return x + w
}

func (p *painter) set(x, y int, ch rune, fg, bg cell.Color) {
	if y < p.top || y >= p.bottom {
		return
	}
	p.buf.Set(x, y, cell.NewCell(ch, fg, bg, 0))
}

func (p *painter) sevColor(sev perfdata.Severity) cell.Color {
	switch sev {
	case SeverityCrit:
		return p.tokens.Color(ui.ColorError)
	case SeverityUnknown:
		return p.tokens.Color(ui.ColorMuted)
	case SeverityWarn:
		return p.tokens.Color(ui.ColorWarning)
	}
	return p.tokens.Color(ui.ColorAccent2)
}

func (p *painter) sevGlyph(sev perfdata.Severity) string {
	switch sev {
	case SeverityCrit:
		return ui.ErrorIcon.ForFont(p.tokens.NerdFont())
	case SeverityUnknown:
		if p.tokens.NerdFont() {
			return ui.PerformanceIcon.Nerd
		}
		return ""
	case SeverityWarn:
		return ui.WarningIcon.ForFont(p.tokens.NerdFont())
	}
	return ui.SuccessIcon.ForFont(p.tokens.NerdFont())
}

func (b *body) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	// Hover belongs to the pointer's current component; a stale position
	// from before the pointer left must not keep painting a readout.
	stored := b.hoverY
	if !ctx.Hovered {
		b.hoverY = -1
	}
	defer func() { b.hoverY = stored }()
	tokens := b.owner.tokens
	r := b.Bounds()
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	p := &painter{buf: buf, tokens: tokens, bg: bg, top: oy + r.Y, bottom: oy + r.Y + r.H}
	offset := b.scroll.Offset()
	x0 := ox + r.X
	for i := range b.blocks {
		blk := &b.blocks[i]
		if blk.y+blk.h <= offset || blk.y >= offset+r.H {
			continue
		}
		b.paintBlock(p, blk, x0, oy+r.Y+blk.y-offset, r.W)
	}
}

func (b *body) paintBlock(p *painter, blk *block, x, y, w int) {
	fg := p.tokens.Color(ui.ColorFg)
	muted := p.tokens.Color(ui.ColorMuted)
	switch blk.kind {
	case blockText:
		p.text(x, y, w, blk.text, muted, 0)
	case blockVerdict:
		ink := p.sevColor(blk.sev)
		if blk.sev == SeverityOK {
			ink = p.tokens.Color(ui.ColorSuccess)
		}
		text := p.text(x, y, w, p.sevGlyph(blk.sev)+" ", ink, cell.AttrBold)
		for i, line := range blk.lines {
			p.text(text, y+i, w-(text-x), line, ink, cell.AttrBold)
		}
		if statusW := rendering.VisibleWidth(blk.status); statusW > 0 {
			p.text(x+w-statusW, y, statusW, blk.status, muted, 0)
		}
	case blockTiles:
		valueInk := func(t tile) cell.Color {
			if t.sev > SeverityOK {
				return p.sevColor(t.sev)
			}
			return fg
		}
		if columns := tileColumns(blk.tiles, w); columns > 0 {
			columnW := (w + minTileGap) / columns
			for i, t := range blk.tiles {
				if columns == 1 {
					end := p.text(x, y+i, w, t.label, muted, 0)
					valueW := min(rendering.VisibleWidth(t.value), max(0, w-(end-x)-1))
					p.text(x+w-valueW, y+i, valueW, t.value, valueInk(t), cell.AttrBold)
					continue
				}
				cx, cy := x+i%columns*columnW, y+i/columns*tileHeight
				room := min(columnW-minTileGap, w-(cx-x))
				p.text(cx, cy, room, t.value, valueInk(t), cell.AttrBold)
				p.text(cx, cy+1, room, t.label, muted, 0)
			}
			break
		}
		cx, cy := x, y
		sep := rendering.VisibleWidth(tileSeparator)
		for i, t := range blk.tiles {
			tw := tileWidth(t)
			if i > 0 && cx-x+sep+tw > w {
				cx, cy = x, cy+1
			} else if i > 0 {
				cx = p.text(cx, cy, sep, tileSeparator, p.tokens.Color(ui.ColorBorder), 0)
			}
			cx = p.text(cx, cy, w-(cx-x), t.label+" ", muted, 0)
			cx = p.text(cx, cy, w-(cx-x), t.value, valueInk(t), cell.AttrBold)
		}
	case blockFinding:
		f := blk.finding
		hovered := b.hoverY >= blk.y && b.hoverY < blk.y+blk.h
		end := p.text(x, y, w, p.sevGlyph(f.Severity)+" ", p.sevColor(f.Severity), 0)
		if f.Section != "" {
			end = p.link(end, y, w-(end-x), f.Title, hovered)
		} else {
			end = p.text(end, y, w-(end-x), f.Title, fg, cell.AttrBold)
		}
		if f.Detail != "" && blk.lines == nil {
			p.text(end, y, w-(end-x), " — "+f.Detail, muted, 0)
		}
		for i, line := range blk.lines {
			p.text(x+findingIndent, y+1+i, w-findingIndent, line, muted, 0)
		}
	case blockHeading:
		titleW := w
		if blk.columns[0] != "" {
			titleW = max(0, w-resourceColumnsWidth(w, blk.columns[1] != "")-1)
			paintResourceColumns(p, x, y, w, blk.columns)
		}
		if blk.target != "" {
			p.link(x, y, titleW, blk.text, b.hoverY == blk.y)
		} else {
			p.text(x, y, titleW, blk.text, fg, cell.AttrBold)
		}
	case blockRows:
		extra := len(blk.rows) > 0 && blk.rows[0].extra != ""
		for _, row := range blk.rows {
			paintResourceRow(p, row, x, y, w, extra)
			y += resourceRowHeight(row, w)
		}
	case blockCards:
		for i := range blk.cards {
			cx := x + i*(blk.cardW+cardGap)
			hoverCol := -1
			if b.hoverY >= blk.y+1 && b.hoverY < blk.y+1+chartRows {
				local := b.hoverX - i*(blk.cardW+cardGap)
				if local >= 0 && local < blk.cardW {
					hoverCol = local
				}
			}
			b.paintCard(p, &blk.cards[i], cx, y, blk.cardW, hoverCol, blk.target != "", b.hoverY >= blk.y && b.hoverY < blk.y+blk.h && b.hoverX >= i*(blk.cardW+cardGap) && b.hoverX < i*(blk.cardW+cardGap)+blk.cardW)
		}
	case blockTable:
		b.paintTable(p, blk, x, y, w)
	case blockEvents:
		now := b.owner.data.Fetched
		for i, event := range blk.events {
			if i >= blk.h {
				break
			}
			row := y + i
			sev := SeverityWarn
			if event.Severity == "crit" {
				sev = SeverityCrit
			}
			end := p.text(x, row, w, event.At.Format("15:04:05")+" ", muted, 0)
			end = p.text(end, row, w-(end-x), p.sevGlyph(sev)+" ", p.sevColor(sev), 0)
			if event.Micros > 0 {
				end = p.text(end, row, w-(end-x), formatMicros(event.Micros)+" ", p.sevColor(sev), cell.AttrBold)
			}
			end = p.text(end, row, w-(end-x), event.Title, fg, cell.AttrBold)
			tail := ""
			if event.Label != "" {
				tail += " · " + shortKey(event.Label)
			}
			if event.Detail != "" {
				tail += " · " + event.Detail
			}
			tail += " · " + event.Process.Label()
			if now.Sub(event.At) > 2*time.Second {
				tail += " · " + formatAgo(now, event.At)
			}
			p.text(end, row, w-(end-x), tail, muted, 0)
		}
	}
}

func (b *body) paintCard(p *painter, c *card, x, y, w, hoverCol int, linked, linkHover bool) {
	fg := p.tokens.Color(ui.ColorFg)
	muted := p.tokens.Color(ui.ColorMuted)
	// Title row: title left, current reading right.
	headline := c.headline
	headW := rendering.VisibleWidth(headline)
	if linked {
		p.link(x, y, w-headW-1, c.title, linkHover)
	} else {
		p.text(x, y, max(0, w-headW-1), c.title, fg, cell.AttrBold)
	}
	if headW < w {
		p.text(x+w-headW, y, headW, headline, p.sevOrFg(c.headSev), cell.AttrBold)
	}
	// Chart rows.
	scale := 0.0
	for i, v := range c.values {
		scale = max(scale, v)
		if c.kind != chartLatency && c.peaks != nil {
			scale = max(scale, c.peaks[i])
		}
	}
	scale *= 1.15
	if c.warn > 0 && c.kind != chartRate {
		scale = max(scale, c.warn)
	}
	if scale <= 0 {
		scale = 1
	}
	levels := chartRows * 8
	shown := min(len(c.values), w)
	first := len(c.values) - shown
	bg := p.bg
	hoverBg := p.tokens.Color(ui.ColorHover)
	border := p.tokens.Color(ui.ColorBorder)
	warnLevel := -1
	if c.warn > 0 && c.kind != chartRate && c.warn <= scale {
		warnLevel = int(math.Round(c.warn / scale * float64(levels)))
	}
	for col := range w {
		cellBg := bg
		if col == hoverCol {
			cellBg = hoverBg
		}
		i := first + col - (w - shown)
		for row := range chartRows {
			yy := y + chartRows - row
			if i < first || i < 0 {
				p.set(x+col, yy, ' ', fg, cellBg)
				continue
			}
			v := c.values[i]
			level := int(math.Round(v / scale * float64(levels)))
			if v > 0 && level == 0 {
				level = 1
			}
			fill := min(max(level-row*8, 0), 8)
			if fill > 0 {
				p.set(x+col, yy, ui.VerticalEighths[fill], p.sevColor(c.severity(v)), cellBg)
				continue
			}
			ch, color := ' ', fg
			if warnLevel >= 0 && warnLevel/8 == row && warnLevel > 0 {
				ch, color = '·', border
			}
			if c.peaks != nil && c.kind == chartLatency && c.peaks[i] > v {
				peakLevel := min(int(math.Round(c.peaks[i]/scale*float64(levels))), levels-1)
				if peakLevel/8 == row {
					ch, color = '·', p.sevColor(c.severity(c.peaks[i]))
					if c.peaks[i] > scale {
						ch = '↑'
					}
				}
			}
			p.set(x+col, yy, ch, color, cellBg)
		}
	}
	// Footer: hover readout, else window summary with the chart scale.
	footer := "scale " + c.format(scale/1.15) + " · " + c.footer
	if c.kind == chartLatency || c.warn > 0 {
		footer = c.footer
	}
	if hoverCol >= 0 {
		if i := first + hoverCol - (w - shown); i >= first && i >= 0 {
			footer = c.readout(i)
		}
	}
	p.text(x, y+chartRows+1, w, fitParts(footer, w), muted, 0)
}

// fitParts drops whole facts from the end of a line until it fits.
func fitParts(text string, width int) string {
	const between = " · "
	for rendering.VisibleWidth(text) > width {
		cut := strings.LastIndex(text, between)
		if cut < 0 {
			break
		}
		text = text[:cut]
	}
	return text
}

func (b *body) paintTable(p *painter, blk *block, x, y, w int) {
	fg := p.tokens.Color(ui.ColorFg)
	muted := p.tokens.Color(ui.ColorMuted)
	t := blk.table
	end := p.text(x, y, w, t.title, fg, cell.AttrBold)
	if t.help != "" && end-x+4 < w {
		p.text(end, y, w-(end-x), "  "+t.help, muted, 0)
	}
	// Columns, dropped right to left as width shrinks.
	type column struct {
		title string
		width int
		min   int // minimum total width to show
	}
	cols := []column{{"share", 14, 46}, {"time", 7, 0}, {"calls", 7, 56}, {"avg", 7, 64}, {"max", 7, 0}, {"trend", 14, 84}}
	var shown []column
	fixed := 0
	for _, c := range cols {
		if w >= c.min {
			shown = append(shown, c)
			fixed += c.width + 1
		}
	}
	keyW := max(8, w-fixed)
	var header strings.Builder
	header.WriteString(strings.Repeat(" ", min(keyW, w)))
	for _, c := range shown {
		header.WriteString(" ")
		header.WriteString(padLeft(c.title, c.width))
	}
	p.text(x, y+1, w, header.String(), muted, 0)
	for i, row := range t.rows {
		if i >= blk.rowLimit {
			break
		}
		ry := y + 2 + i
		rowFg := fg
		key := shortKey(row.Key)
		p.text(x, ry, keyW, key, rowFg, 0)
		cx := x + keyW
		mean := row.Sum / int64(max(row.Count, 1))
		for _, c := range shown {
			cx++
			switch c.title {
			case "share":
				share := 0.0
				if t.total > 0 {
					share = float64(row.Sum) / float64(t.total)
				}
				barW := c.width - 5
				for j, glyph := range ui.ShareBar(barW, share) {
					ink := ui.ColorAccent2
					if glyph == 0 {
						glyph, ink = ui.ShareTrack, ui.ColorBorder
					}
					p.set(cx+j, ry, glyph, p.tokens.Color(ink), p.bg)
				}
				p.text(cx+barW, ry, 5, padLeft(formatValue(share*100, "%"), 5), muted, 0)
			case "time":
				p.text(cx, ry, c.width, padLeft(formatMicros(row.Sum), c.width), fg, 0)
			case "calls":
				p.text(cx, ry, c.width, padLeft(formatCount(float64(row.Count)), c.width), muted, 0)
			case "avg":
				p.text(cx, ry, c.width, padLeft(formatMicros(mean), c.width), p.sevOrFg(severityOf(mean, t.meta)), 0)
			case "max":
				p.text(cx, ry, c.width, padLeft(formatMicros(row.Max), c.width), p.sevOrFg(severityOf(row.Max, t.meta)), 0)
			case "trend":
				b.paintSpark(p, cx, ry, c.width, row.Points)
			}
			cx += c.width
		}
	}
}

func (p *painter) sevOrFg(sev perfdata.Severity) cell.Color {
	if sev == SeverityOK {
		return p.tokens.Color(ui.ColorFg)
	}
	return p.sevColor(sev)
}

// paintSpark draws a one-row sparkline of time consumed per point.
func (b *body) paintSpark(p *painter, x, y, w int, points []int64) {
	if len(points) == 0 {
		return
	}
	values := make([]float64, len(points))
	for i, v := range points {
		values[i] = float64(v)
	}
	folded := ui.FoldColumns(values, w)
	peak := 0.0
	for _, v := range folded {
		peak = max(peak, v)
	}
	if peak == 0 {
		return
	}
	for i, v := range folded {
		p.set(x+i, y, ui.ColumnCell(ui.ColumnLevel(v, peak, 1), 0), p.tokens.Color(ui.ColorAccent2), p.bg)
	}
}

func padLeft(s string, w int) string {
	n := rendering.VisibleWidth(s)
	if n >= w {
		return s
	}
	return strings.Repeat(" ", w-n) + s
}
