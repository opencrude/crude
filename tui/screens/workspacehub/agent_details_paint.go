package workspacehub

import (
	"fmt"
	"math"
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// The details page uses the Overview page's language: accent-edged tiles,
// bold section headings and charts without frames. Wide pages put two
// sections side by side; narrow pages stack them. The accent color carries
// the data, the second accent marks the highlight, and success, warning and
// error colors appear only where they mean a state (context use, failures).

// card is one titled section. body paints the content into a pen at the
// section's column and returns the next free row.
type card struct {
	icon, title, note string
	body              func(p pen, row int) int
}

func (d *AgentDetails) nerd() bool { return d.tokens != nil && d.tokens.NerdFont() }

// glyph returns the Nerd Font icon and its gap, or nothing in plain mode.
func (d *AgentDetails) glyph(nerd string) string {
	if nerd == "" || !d.nerd() {
		return ""
	}
	return nerd + "  "
}

// inner is the pen of a section at col, width cells wide.
func inner(p pen, col, width int) pen {
	p.x += col
	p.width = max(1, width)
	return p
}

// flow uses the same word and grapheme boundaries for measurement and paint.
// Explicit line breaks in a prompt or summary also start a new row.
func (p pen) flow(row int, text string, role ui.SemanticColor, attr cell.Attrs) int {
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\t", "    "), "\n") {
		for _, part := range rendering.WordWrap(line, p.width) {
			if p.visible(row) {
				p.text(0, row, p.width, part, role, attr)
			}
			row++
		}
	}
	return row
}

// pair keeps a short value on the right, or moves it below the label.
func (p pen) pair(row int, label, value string, role ui.SemanticColor, attr cell.Attrs) int {
	next := p.flow(row, label, role, attr)
	if value == "" {
		return next
	}
	if next == row+1 && rendering.VisibleWidth(label)+2+rendering.VisibleWidth(value) <= p.width {
		p.right(0, row, p.width, value, ui.ColorActivityText, 0)
		return next
	}
	return p.flow(next, value, ui.ColorActivityText, 0)
}

// Sections have a common scan line: icon, title, quiet rule, then a summary.
func (d *AgentDetails) paintCards(p pen, row int, cards ...card) int {
	for _, c := range cards {
		x := p.text(0, row, p.width, d.glyph(c.icon), ui.ColorMuted, 0)
		title := inner(p, x, p.width-x)
		next := title.pair(row, c.title, c.note, ui.ColorFg, cell.AttrBold)
		end := p.width
		if c.note != "" && next == row+1 {
			end -= rendering.VisibleWidth(c.note) + 1
		}
		if p.visible(row) {
			for i := x + rendering.VisibleWidth(c.title) + 1; i < end; i++ {
				p.glyph(i, row, '─', ui.ColorBorder)
			}
		}
		row = c.body(p, next) + 1
	}
	return row
}

// Keep the two timelines aligned. Events and disk use together balance the
// taller hourly and daily charts. Long tool and model names get the full page.
func (d *AgentDetails) paintActivity(p pen, row int) int {
	if p.width >= 96 {
		const gap = 4
		w := (p.width - gap) / 2
		left, right := inner(p, 0, w), inner(p, w+gap, p.width-w-gap)
		row = max(d.paintCards(left, row, d.spendCard()), d.paintCards(right, row, d.contextCard()))
		row = max(d.paintCards(left, row, d.workCard()), d.paintCards(right, row, d.eventsCard(), d.diskCard()))
	} else {
		row = d.paintCards(p, row, d.spendCard(), d.contextCard(), d.workCard(), d.eventsCard(), d.diskCard())
	}
	return d.paintCards(p, row, d.toolsCard(), d.modelsCard())
}

// paint draws the page and returns the rows used. A zero viewport measures.
func (d *AgentDetails) paint(p pen) int {
	data := d.data
	// The actions are in the footer, so the title starts the page.
	if p.width <= 0 {
		return 0
	}
	x := 0
	if glyph := data.Icon.ForFont(d.nerd()); glyph != "" {
		x = p.text(0, 0, p.width, glyph, data.IconRole, cell.AttrBold) + 2
	}
	header := inner(p, x, p.width-x)
	row := header.flow(0, data.Title, ui.ColorFg, cell.AttrBold)
	if data.State != "" {
		if row == 1 && rendering.VisibleWidth(data.Title)+rendering.VisibleWidth(data.State)+2 <= header.width {
			header.right(0, 0, header.width, data.State, data.IconRole, cell.AttrBold)
		} else {
			row = header.flow(row, data.State, data.IconRole, cell.AttrBold)
		}
	}
	if data.Subtitle != "" {
		row = header.flow(row, data.Subtitle, ui.ColorActivityText, 0)
	}
	row++
	ready := !data.Read.IsZero() && data.Problem == ""
	switch {
	case data.Problem != "":
		row = p.flow(row, data.Problem, ui.ColorError, 0) + 1
	case data.Loading && data.Read.IsZero():
		row = p.flow(row, "Reading this agent's history…", ui.ColorMuted, 0) + 1
	case ready:
		row = d.paintStats(p, row)
		if unreadable := data.Report.Unreadable; unreadable > 0 {
			row = p.flow(row, fmt.Sprintf("Crude could not read %d of this agent's files. Their numbers are not shown.", unreadable), ui.ColorWarning, 0) + 1
		}
	}
	if len(data.Facts) > 0 {
		row = d.paintCards(p, row, factsCard("\uf2bb", "Details", data.Facts))
	}
	if ready {
		row = d.paintActivity(p, row)
	}
	if len(data.Usage) > 0 {
		row = d.paintCards(p, row, factsCard("\uf080", "Usage by scope", data.Usage))
	}
	return row
}

// paintStats draws the headline numbers as the Overview page's tiles.
func (d *AgentDetails) paintStats(p pen, row int) int {
	r := d.data.Report
	disk := r.DatabaseBytes + r.SubagentBytes + r.FolderBytes
	spent, priced := USD(r.CostUSD), counted(int64(r.Requests), requests(r.Requests))
	if r.UnknownCost > 0 {
		priced = fmt.Sprintf("%s not priced", requests(r.UnknownCost))
		if r.CostUSD == 0 {
			spent, priced = "No price", requests(r.UnknownCost)
		}
	}
	type stat struct{ icon, label, value, caption string }
	stats := []stat{
		{"\uf155", "Spent", spent, priced},
		{"\uf0ec", "Tokens", Tokens(r.InputTokens + r.OutputTokens), counted(r.CachedTokens, Tokens(r.CachedTokens)+" from cache")},
		{ui.MessagesIcon.Nerd, "Messages", Count(int64(r.Prompts + r.Steering)), counted(int64(r.Steering), plural(r.Steering, "steer"))},
		{ui.StorageIcon.Nerd, "On disk", rendering.FormatBytes(disk), counted(int64(r.Subagents), plural(r.Subagents, "subagent"))},
	}
	const gap = 2
	columns := tileColumns(p.width)
	tileW := (p.width - (columns-1)*gap) / columns
	for start := 0; start < len(stats); start += columns {
		bottom := row
		for i, t := range stats[start : start+columns] {
			col := i * (tileW + gap)
			tile := inner(p, col, tileW)
			x := tile.text(0, row, tile.width, d.glyph(t.icon), ui.ColorMuted, 0)
			next := inner(tile, x, tile.width-x).flow(row, t.label, ui.ColorActivityText, 0)
			next = tile.flow(next, t.value, ui.ColorFg, cell.AttrBold)
			if t.caption != "" {
				next = tile.flow(next, t.caption, ui.ColorActivityText, 0)
			}
			bottom = max(bottom, next)
		}
		row = bottom + 1
	}
	return row
}

// counted is a caption that names n of something, and nothing for zero.
func counted(n int64, caption string) string {
	if n == 0 {
		return ""
	}
	return caption
}

// brailleArea plots values as a filled area in a width by height grid of
// braille cells, two samples per cell, so the top edge is smooth to a
// quarter of a cell. The first row is the top.
func brailleArea(values []float64, peak float64, width, height int) [][]rune {
	grid := make([][]rune, height)
	for i := range grid {
		grid[i] = make([]rune, width)
	}
	if len(values) == 0 || peak <= 0 || width <= 0 || height <= 0 {
		return grid
	}
	samples, levels := width*2, height*4
	for s := range samples {
		pos := 0.0
		if samples > 1 {
			pos = float64(s) * float64(len(values)-1) / float64(samples-1)
		}
		lo := int(pos)
		hi := min(lo+1, len(values)-1)
		value := values[lo] + (values[hi]-values[lo])*(pos-float64(lo))
		y := levels - 1 - min(levels-1, max(0, int(math.Round(value/peak*float64(levels-1)))))
		if value <= 0 {
			continue
		}
		for dot := y; dot < levels; dot++ {
			grid[dot/4][s/2] |= ui.BrailleDots[s%2][dot%4]
		}
	}
	return grid
}

// paintArea draws a braille area chart with its scale at the left and a
// baseline under it. It returns the row after the baseline.
func (d *AgentDetails) paintArea(p pen, row, height int, values []float64, peak float64, top string, role ui.SemanticColor) int {
	gutter := max(rendering.VisibleWidth(top), 2) + 1
	width := max(4, p.width-gutter)
	if row+height < p.offset || row >= p.offset+p.viewport {
		return row + height + 1
	}
	grid := brailleArea(values, peak, width, height)
	p.right(0, row, gutter-1, top, ui.ColorMuted, 0)
	p.right(0, row+height-1, gutter-1, "0", ui.ColorMuted, 0)
	for y, line := range grid {
		for x, bits := range line {
			if bits != 0 {
				p.glyph(gutter+x, row+y, 0x2800+bits, role)
			}
		}
	}
	for x := range width {
		p.glyph(gutter+x, row+height, '─', ui.ColorBorder)
	}
	return row + height + 1
}

// paintBars draws eighth-block columns, one cell wide with a gap when there
// is room. role colors each column.
func (d *AgentDetails) paintBars(p pen, row, height int, values []float64, peak float64, role func(int, float64) ui.SemanticColor) int {
	step := 1
	if len(values)*2 <= p.width {
		step = 2
	}
	for i, value := range values {
		level := ui.ColumnLevel(value, peak, height)
		for cellRow := range height {
			glyph := ui.ColumnCell(level, cellRow)
			x, y := i*step, row+height-1-cellRow
			if glyph == ' ' {
				if cellRow == 0 {
					p.glyph(x, y, '▁', ui.ColorBorder)
				}
				continue
			}
			p.glyph(x, y, glyph, role(i, value))
		}
	}
	return row + height
}

// Give the legend a separate line when it would collide with either date.
func (d *AgentDetails) paintTimeAxis(p pen, row, offset int, first, last int64, legend string) int {
	now := d.now()
	stamp := func(at int64) string {
		if at <= 0 {
			return ""
		}
		t := time.Unix(0, at)
		return Day(t, now) + " " + t.Format("15:04")
	}
	left, right := stamp(first), stamp(last)
	if left == right {
		right = ""
	}
	lw, rw := rendering.VisibleWidth(left), rendering.VisibleWidth(right)
	if offset+lw+rw+2 > p.width {
		offset = 0
	}
	if legend != "" {
		w := rendering.VisibleWidth(legend)
		if lw+rw+w+4 <= p.width {
			p.text(lw+(p.width-lw-rw-w)/2, row, w, legend, ui.ColorFg, 0)
		} else {
			row = p.flow(row, legend, ui.ColorFg, 0)
		}
	}
	return inner(p, offset, p.width-offset).pair(row, left, right, ui.ColorActivityText, 0)
}

func (d *AgentDetails) spendCard() card {
	spend := d.data.Report.Spend
	c := card{icon: "\uf201", title: "Spend over time"}
	if len(spend) == 0 {
		c.body = func(p pen, row int) int {
			return p.flow(row, "No priced requests yet.", ui.ColorMuted, 0)
		}
		return c
	}
	values := make([]float64, len(spend))
	for i, point := range spend {
		values[i] = point.Value
	}
	total := values[len(values)-1]
	c.note = plural(d.data.Report.Requests-d.data.Report.UnknownCost, "priced request")
	c.body = func(p pen, row int) int {
		top := USD(total)
		next := d.paintArea(p, row, 5, values, total, top, ui.ColorAccent)
		return d.paintTimeAxis(p, next, rendering.VisibleWidth(top)+1, spend[0].At, spend[len(spend)-1].At, "")
	}
	return c
}

// contextRole colors context use: green below 60 percent of the window,
// amber below 85 percent, red above.
func contextRole(share float64) ui.SemanticColor {
	switch {
	case share >= 0.85:
		return ui.ColorError
	case share >= 0.6:
		return ui.ColorWarning
	}
	return ui.ColorSuccess
}

func (d *AgentDetails) contextCard() card {
	points := d.data.Report.Context
	c := card{icon: "\uf0e4", title: "Context use"}
	if len(points) == 0 {
		c.body = func(p pen, row int) int {
			return p.flow(row, "No context use is recorded.", ui.ColorMuted, 0)
		}
		return c
	}
	last := points[len(points)-1]
	values := make([]float64, len(points))
	peak, window := 0.0, last.Limit
	for i, point := range points {
		values[i] = point.Value
		if point.Limit > 0 {
			values[i] = point.Value / float64(point.Limit)
		}
		peak = math.Max(peak, values[i])
	}
	scale := 1.0
	if window > 0 {
		c.note = fmt.Sprintf("now %.0f%% of %s", values[len(values)-1]*100, Tokens(window))
	} else {
		scale = peak
		c.note = "now " + Tokens(int64(last.Value))
	}
	c.body = func(p pen, row int) int {
		columns := columnsOf(values, max(1, p.width/2), true)
		if len(values)*2 <= p.width {
			columns = values
		}
		next := d.paintBars(p, row, 5, columns, scale, func(_ int, value float64) ui.SemanticColor {
			if window == 0 {
				return ui.ColorAccent
			}
			return contextRole(value)
		})
		legend := fmt.Sprintf("peak %.0f%%", peak*100)
		if window == 0 {
			legend = "peak " + Tokens(int64(peak))
		}
		for x := range p.width {
			p.glyph(x, next, '─', ui.ColorBorder)
		}
		return d.paintTimeAxis(p, next+1, 0, points[0].At, last.At, legend)
	}
	return c
}

// columnsOf folds a series into width columns: each column keeps its last
// value, or its highest one when peak is set.
func columnsOf(values []float64, width int, peak bool) []float64 {
	out := make([]float64, max(0, width))
	if len(values) == 0 || width <= 0 {
		return out
	}
	for c := range out {
		from, to := c*len(values)/width, (c+1)*len(values)/width
		if to <= from {
			to = min(len(values), from+1)
		}
		out[c] = values[to-1]
		if peak {
			for _, v := range values[from:to] {
				out[c] = math.Max(out[c], v)
			}
		}
	}
	return out
}

func (d *AgentDetails) workCard() card {
	r := d.data.Report
	total := r.Prompts + r.Steering
	c := card{icon: "\uf073", title: "How you worked"}
	if total > 0 {
		c.note = fmt.Sprintf("%d%% steering", r.Steering*100/total)
	}
	c.body = func(p pen, row int) int {
		if total == 0 {
			return p.flow(row, "You have not sent a prompt to this agent.", ui.ColorMuted, 0)
		}
		busiest, busiestCount := 0, 0
		hours := make([]float64, 24)
		for hour, count := range r.PromptHours {
			if hour < 24 {
				hours[hour] = float64(count)
				if count > busiestCount {
					busiest, busiestCount = hour, count
				}
			}
		}
		// Prompts and steering share one bar, so the mix is visible at once.
		barW := max(4, min(p.width, 48))
		prompts := int(math.Round(float64(r.Prompts) / float64(total) * float64(barW)))
		for i := range barW {
			role := ui.ColorAccent
			if i >= prompts {
				role = ui.ColorAccent2
			}
			p.glyph(i, row, '▆', role)
		}
		row = inner(p, 0, barW).pair(row+1, plural(r.Prompts, "prompt"), plural(r.Steering, "steer"), ui.ColorFg, 0) + 1
		row = p.flow(row, fmt.Sprintf("By hour · busiest %02d:00", busiest), ui.ColorFg, 0)
		// At the minimum pane width the scrollbar takes the 24th cell.
		// Split at noon rather than losing the last hour of the day.
		span := 24
		if p.width < span {
			span = 12
		}
		for start := 0; start < len(hours); start += span {
			axis := d.paintBars(p, row, 3, hours[start:start+span], float64(busiestCount), func(i int, _ float64) ui.SemanticColor {
				if start+i == busiest {
					return ui.ColorAccent2
				}
				return ui.ColorAccent
			})
			step := min(2, max(1, p.width/span))
			for hour := 0; hour < span; hour += 6 {
				p.text(hour*step, axis, 2, fmt.Sprintf("%02d", start+hour), ui.ColorMuted, 0)
			}
			row = axis + 1
		}
		row++
		days := r.PromptDays
		if len(days) == 0 {
			return row
		}
		values := make([]float64, len(days))
		peak := 0.0
		for i, day := range days {
			values[i] = float64(day.Count)
			peak = math.Max(peak, values[i])
		}
		p.text(0, row, p.width, fmt.Sprintf("Last %d days", len(days)), ui.ColorFg, 0)
		if peak == 0 {
			return p.flow(row+1, "No messages in this period.", ui.ColorMuted, 0)
		}
		next := d.paintBars(p, row+1, 3, values, peak, func(i int, _ float64) ui.SemanticColor {
			if i == len(values)-1 {
				return ui.ColorAccent2
			}
			return ui.ColorAccent
		})
		step := min(2, max(1, p.width/len(values)))
		first, _ := time.ParseInLocation("2006-01-02", days[0].Day, time.Local)
		axis := inner(p, 0, min(p.width, len(values)*step))
		return axis.pair(next, Day(first, d.now()), "today", ui.ColorActivityText, 0)
	}
	return c
}

// shareRow keeps the same reading order for events, tools and models.
type shareRow struct {
	label, amount, note string
	share               float64
	role, noteRole      ui.SemanticColor
}

// Size the columns from the data, not a sample string. A narrow table moves
// names above their bars, then notes below them. All bars keep the same scale.
func paintShares(p pen, row int, rows []shareRow) int {
	labelW, amountW, noteW := 0, 0, 0
	for _, r := range rows {
		labelW = max(labelW, rendering.VisibleWidth(r.label))
		amountW = max(amountW, rendering.VisibleWidth(r.amount))
		if r.note != "" {
			noteW = max(noteW, 2+rendering.VisibleWidth(r.note))
		}
	}
	const minBar = 5
	barX := labelW + 2
	if barX+minBar+2+amountW+noteW > p.width {
		barX = 0
	}
	if minBar+2+amountW+noteW > p.width {
		noteW = 0
	}
	barW := min(48, p.width-barX-2-amountW-noteW)
	for _, r := range rows {
		if barX == 0 {
			row = p.flow(row, r.label, ui.ColorFg, cell.AttrBold)
		} else {
			p.text(0, row, labelW, r.label, ui.ColorFg, 0)
		}
		if barW < 1 {
			p.bar(0, row, p.width, r.share, r.role)
			row = p.flow(row+1, r.amount, ui.ColorFg, 0)
		} else {
			amountX := barX + barW + 2
			if p.visible(row) {
				p.bar(barX, row, barW, r.share, r.role)
				p.right(amountX, row, amountW, r.amount, ui.ColorFg, 0)
				if noteW > 0 {
					p.text(amountX+amountW+2, row, noteW-2, r.note, r.noteRole, 0)
				}
			}
			row++
		}
		if noteW == 0 && r.note != "" {
			row = p.flow(row, r.note, r.noteRole, 0)
		}
	}
	return row
}

func countShare(label string, count, peak int, role ui.SemanticColor) shareRow {
	return shareRow{label: label, amount: Count(int64(count)), share: float64(count) / float64(max(1, peak)), role: role}
}

func (d *AgentDetails) eventsCard() card {
	r := d.data.Report
	failed := 0
	for _, e := range r.Errors {
		failed += e.Count
	}
	peak := max(r.Prompts, r.Steering, r.Replies, r.ToolCalls, r.ToolErrors, failed)
	return card{icon: ui.PerformanceIcon.Nerd, title: "Events", note: requests(r.Requests), body: func(p pen, row int) int {
		return paintShares(p, row, []shareRow{
			countShare("Prompts", r.Prompts, peak, ui.ColorAccent),
			countShare("Steering", r.Steering, peak, ui.ColorAccent2),
			countShare("Replies", r.Replies, peak, ui.ColorAccent),
			countShare("Tool calls", r.ToolCalls, peak, ui.ColorAccent2),
			countShare("Tool errors", r.ToolErrors, peak, ui.ColorError),
			countShare("Failed requests", failed, peak, ui.ColorError),
		})
	}}
}

func (d *AgentDetails) toolsCard() card {
	tools := d.data.Report.Tools
	return card{icon: "\uf0ad", title: "Tools", note: plural(d.data.Report.ToolCalls, "call"), body: func(p pen, row int) int {
		if len(tools) == 0 {
			return p.flow(row, "This agent has not used a tool.", ui.ColorMuted, 0)
		}
		peak := 0
		for _, tool := range tools {
			peak = max(peak, tool.Calls)
		}
		rows := make([]shareRow, len(tools))
		for i, tool := range tools {
			rows[i] = countShare(tool.Name, tool.Calls, peak, seriesColor(i))
			if tool.Errors > 0 {
				rows[i].note = Count(int64(tool.Errors)) + " failed"
				rows[i].noteRole = ui.ColorError
			}
		}
		return paintShares(p, row, rows)
	}}
}

func (d *AgentDetails) diskCard() card {
	r := d.data.Report
	total := r.DatabaseBytes + r.SubagentBytes + r.FolderBytes
	return card{icon: ui.StorageIcon.Nerd, title: "Disk use", note: rendering.FormatBytes(total), body: func(p pen, row int) int {
		if total <= 0 {
			return p.flow(row, "Nothing is saved on disk yet.", ui.ColorMuted, 0)
		}
		parts := []struct {
			label string
			bytes int64
			role  ui.SemanticColor
		}{{"Conversation", r.DatabaseBytes, ui.ColorAccent}, {"Subagents", r.SubagentBytes, ui.ColorAccent2}, {"Other files", r.FolderBytes, ui.ColorMuted}}
		x := 0
		for i, part := range parts {
			n := int(math.Round(float64(part.bytes) / float64(total) * float64(p.width)))
			if part.bytes > 0 && n == 0 {
				n = 1
			}
			if i == len(parts)-1 {
				n = p.width - x
			}
			for c := range max(0, n) {
				p.glyph(x+c, row, '▆', part.role)
			}
			x += max(0, n)
		}
		row += 2
		for _, part := range parts {
			if part.bytes == 0 {
				continue
			}
			p.glyph(0, row, '●', part.role)
			size := fmt.Sprintf("%s  %3.0f%%", rendering.FormatBytes(part.bytes), float64(part.bytes)*100/float64(total))
			row = inner(p, 2, p.width-2).pair(row, part.label, size, ui.ColorFg, 0)
		}
		return row
	}}
}

// Alternating ink separates adjacent bars without adding spacer rows.
func seriesColor(index int) ui.SemanticColor {
	if index%2 == 1 {
		return ui.ColorAccent2
	}
	return ui.ColorAccent
}

func (d *AgentDetails) modelsCard() card {
	r := d.data.Report
	return card{icon: "\uf1b3", title: "Models", note: plural(len(r.Models), "model"), body: func(p pen, row int) int {
		if len(r.Models) == 0 {
			return p.flow(row, "No model requests are recorded.", ui.ColorMuted, 0)
		}
		rows := make([]shareRow, len(r.Models))
		for i, model := range r.Models {
			name := modelName(model)
			if model.ProviderID != "" {
				name = model.ProviderID + " / " + name
			}
			rows[i] = shareRow{label: name, amount: USD(model.CostUSD), role: seriesColor(i),
				note: requests(model.Requests) + " · " + Tokens(model.InputTokens) + " in · " + Tokens(model.OutputTokens) + " out", noteRole: ui.ColorActivityText}
			if r.CostUSD > 0 {
				rows[i].share = model.CostUSD / r.CostUSD
			}
		}
		return paintShares(p, row, rows)
	}}
}

// Short facts share a value column. Put long labels and prose above the
// value on small screens rather than squeezing the reader into a gutter.
func factsCard(icon, title string, facts []DetailFact) card {
	return card{icon: icon, title: title, body: func(p pen, row int) int {
		labelW := 0
		for _, fact := range facts {
			if w := rendering.VisibleWidth(fact.Label); w <= p.width/3 {
				labelW = max(labelW, w)
			}
		}
		for i, fact := range facts {
			if fact.Heading {
				if i > 0 {
					row++
				}
				row = p.flow(row, fact.Value, ui.ColorAccent2, cell.AttrBold)
				continue
			}
			role := fact.Role
			if role == ui.ColorMuted {
				role = ui.ColorActivityText
			}
			indent := labelW + 2
			switch {
			case fact.Label == "":
				indent = 0
			case rendering.VisibleWidth(fact.Label) > labelW || (p.width-indent < 36 && rendering.VisibleWidth(fact.Value) > p.width-indent):
				row = p.flow(row, fact.Label, ui.ColorAccent, cell.AttrBold)
				indent = 0
			default:
				p.text(0, row, labelW, fact.Label, ui.ColorMuted, 0)
			}
			row = inner(p, indent, min(96, p.width-indent)).flow(row, fact.Value, role, 0)
		}
		return row
	}}
}
