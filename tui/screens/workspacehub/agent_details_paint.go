package workspacehub

import (
	"fmt"
	"math"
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
	if !d.nerd() {
		return ""
	}
	return nerd + " "
}

// inner is the pen of a section at col, width cells wide.
func inner(p pen, col, width int) pen {
	p.x += col
	p.width = max(1, width)
	return p
}

// paintHeading draws a section's title with its icon, and its note at the
// right end.
func (d *AgentDetails) paintHeading(p pen, row int, c card) {
	x := 0
	if icon := d.glyph(c.icon); icon != "" {
		x = p.text(0, row, p.width, icon, ui.ColorAccent, 0)
	}
	x = p.text(x, row, p.width-x, c.title, ui.ColorFg, cell.AttrBold)
	if c.note != "" && x+rendering.VisibleWidth(c.note)+2 <= p.width {
		p.right(0, row, p.width, c.note, ui.ColorMuted, 0)
	}
}

// paintCards lays sections out in rows of one or two, with a blank row after
// each, and returns the next row.
func (d *AgentDetails) paintCards(p pen, row int, cards []card, columns int) int {
	gap := 4
	for start := 0; start < len(cards); start += columns {
		group := cards[start:min(len(cards), start+columns)]
		width := (p.width - (len(group)-1)*gap) / len(group)
		bottom := row + 1
		for i, c := range group {
			col := i * (width + gap)
			w := width
			if i == len(group)-1 {
				w = p.width - col
			}
			section := inner(p, col, w)
			d.paintHeading(section, row, c)
			bottom = max(bottom, c.body(section, row+1))
		}
		row = bottom + 1
	}
	return row
}

// paint draws the page and returns the rows used. A zero viewport measures.
func (d *AgentDetails) paint(p pen) int {
	data := d.data
	row := 2
	x := 0
	if glyph := data.Icon.ForFont(d.nerd()); glyph != "" {
		x = p.text(0, row, p.width, glyph, data.IconRole, cell.AttrBold) + 1
	}
	p.text(x, row, p.width-x, data.Title, ui.ColorFg, cell.AttrBold)
	if data.State != "" && x+rendering.VisibleWidth(data.Title)+rendering.VisibleWidth(data.State)+4 <= p.width {
		p.right(0, row, p.width, data.State, data.IconRole, cell.AttrBold)
	}
	row++
	if data.Subtitle != "" {
		p.text(x, row, p.width-x, data.Subtitle, ui.ColorMuted, 0)
		row++
	}
	row++
	switch {
	case data.Problem != "":
		p.text(0, row, p.width, data.Problem, ui.ColorError, 0)
		row += 2
	case data.Loading && data.Read.IsZero():
		p.text(0, row, p.width, "Reading this agent's history…", ui.ColorMuted, 0)
		row += 2
	case !data.Read.IsZero():
		row = d.paintStats(p, row)
		columns := 1
		if p.width >= 96 {
			columns = 2
		}
		row = d.paintCards(p, row, []card{
			d.spendCard(), d.contextCard(),
			d.workCard(), d.eventsCard(),
			d.toolsCard(), d.diskCard(),
		}, columns)
		row = d.paintCards(p, row, []card{d.modelsCard()}, 1)
		if unreadable := data.Report.Unreadable; unreadable > 0 {
			p.text(0, row, p.width, fmt.Sprintf("Crude could not read %d of this agent's files. Their numbers are not shown.", unreadable), ui.ColorWarning, 0)
			row += 2
		}
	}
	if len(data.Facts) > 0 {
		row = d.paintCards(p, row, []card{{icon: "\uf05a", title: "Details", body: d.paintFacts}}, 1)
	}
	return row
}

// paintStats draws the headline numbers as the Overview page's tiles.
func (d *AgentDetails) paintStats(p pen, row int) int {
	r := d.data.Report
	disk := r.DatabaseBytes + r.SubagentBytes + r.FolderBytes
	priced := requests(r.Requests)
	if r.UnknownCost > 0 {
		priced = fmt.Sprintf("%s not priced", requests(r.UnknownCost))
	}
	type stat struct{ icon, label, value, caption string }
	stats := []stat{
		{"\uf155", "Spent", USD(r.CostUSD), priced},
		{"\uf0e4", "Tokens", Tokens(r.InputTokens + r.OutputTokens), Tokens(r.CachedTokens) + " from cache"},
		{"\uf086", "Messages", Count(int64(r.Prompts + r.Steering)), plural(r.Steering, "steer")},
		{"\uf0a0", "On disk", rendering.FormatBytes(disk), plural(r.Subagents, "subagent")},
	}
	columns := tileColumns(p.width)
	gap := 2
	tileW := max(8, (p.width-(columns-1)*gap)/columns)
	for index, t := range stats {
		col := (index % columns) * (tileW + gap)
		top := row + (index/columns)*4
		for line := range 3 {
			p.glyph(col, top+line, '▎', ui.ColorAccent)
		}
		x := col + 2
		if icon := d.glyph(t.icon); icon != "" {
			x = p.text(x, top, tileW-2, icon, ui.ColorAccent, 0)
		}
		p.text(x, top, col+tileW-x, t.label, ui.ColorMuted, 0)
		p.text(col+2, top+1, tileW-2, t.value, ui.ColorFg, cell.AttrBold)
		p.text(col+2, top+2, tileW-2, t.caption, ui.ColorMuted, 0)
	}
	return row + ((len(stats)+columns-1)/columns)*4
}

// brailleDots are the braille bits of a cell's left and right columns, top
// to bottom.
var brailleDots = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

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
			grid[dot/4][s/2] |= brailleDots[s%2][dot%4]
		}
	}
	return grid
}

// paintArea draws a braille area chart with its scale at the left and a
// baseline under it. It returns the row after the baseline.
func (d *AgentDetails) paintArea(p pen, row, height int, values []float64, peak float64, top string, role ui.SemanticColor) int {
	gutter := max(rendering.VisibleWidth(top), 2) + 1
	width := max(4, p.width-gutter)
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

// paintTimeAxis labels the first and last time under a chart.
func (d *AgentDetails) paintTimeAxis(p pen, row, offset int, first, last int64) {
	now := d.now()
	if first > 0 {
		p.text(offset, row, p.width-offset, Day(time.Unix(0, first), now)+" "+time.Unix(0, first).Format("15:04"), ui.ColorMuted, 0)
	}
	if last > 0 {
		p.right(0, row, p.width, Day(time.Unix(0, last), now)+" "+time.Unix(0, last).Format("15:04"), ui.ColorMuted, 0)
	}
}

func (d *AgentDetails) spendCard() card {
	spend := d.data.Report.Spend
	c := card{icon: "\uf201", title: "Spend over time"}
	if len(spend) == 0 {
		c.body = func(p pen, row int) int {
			p.text(0, row, p.width, "No priced requests yet.", ui.ColorMuted, 0)
			return row + 1
		}
		return c
	}
	values := make([]float64, len(spend))
	for i, point := range spend {
		values[i] = point.Value
	}
	total := values[len(values)-1]
	c.note = plural(len(spend), "priced request")
	c.body = func(p pen, row int) int {
		top := USD(total)
		next := d.paintArea(p, row, 5, values, total, top, ui.ColorAccent)
		d.paintTimeAxis(p, next, rendering.VisibleWidth(top)+1, spend[0].At, spend[len(spend)-1].At)
		return next + 1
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
	c := card{icon: "\uf2db", title: "Context use"}
	if len(points) == 0 {
		c.body = func(p pen, row int) int {
			p.text(0, row, p.width, "No context use is recorded.", ui.ColorMuted, 0)
			return row + 1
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
		d.paintTimeAxis(p, next, 0, points[0].At, last.At)
		p.text(max(0, p.width/2-rendering.VisibleWidth(legend)/2), next, rendering.VisibleWidth(legend), legend, ui.ColorMuted, 0)
		return next + 1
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
	c := card{icon: "\uf14e", title: "How you worked"}
	if total > 0 {
		c.note = fmt.Sprintf("%d%% steering", r.Steering*100/total)
	}
	c.body = func(p pen, row int) int {
		if total == 0 {
			p.text(0, row, p.width, "You have not sent a prompt to this agent.", ui.ColorMuted, 0)
			return row + 1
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
		p.text(0, row+1, p.width, fmt.Sprintf("%s · %s", plural(r.Prompts, "prompt"), plural(r.Steering, "steer")), ui.ColorMuted, 0)
		row += 3
		p.text(0, row, p.width, fmt.Sprintf("By hour · busiest %02d:00", busiest), ui.ColorFg, 0)
		next := d.paintBars(p, row+1, 3, hours, float64(busiestCount), func(i int, _ float64) ui.SemanticColor {
			if i == busiest {
				return ui.ColorAccent2
			}
			return ui.ColorAccent
		})
		step := 1
		if 48 <= p.width {
			step = 2
		}
		for _, hour := range []int{0, 6, 12, 18} {
			p.text(hour*step, next, 2, fmt.Sprintf("%02d", hour), ui.ColorMuted, 0)
		}
		row = next + 2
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
			p.text(0, row+1, p.width, "No messages in this period.", ui.ColorMuted, 0)
			return row + 2
		}
		next = d.paintBars(p, row+1, 3, values, peak, func(i int, _ float64) ui.SemanticColor {
			if i == len(values)-1 {
				return ui.ColorAccent2
			}
			return ui.ColorAccent
		})
		step = 1
		if len(values)*2 <= p.width {
			step = 2
		}
		first, _ := time.ParseInLocation("2006-01-02", days[0].Day, time.Local)
		p.text(0, next, p.width, Day(first, d.now()), ui.ColorMuted, 0)
		p.right(0, next, (len(values)-1)*step+1, "today", ui.ColorMuted, 0)
		return next + 1
	}
	return c
}

// shareRow is one labelled bar of a ranked list.
type shareRow struct {
	label  string
	value  int
	note   string
	role   ui.SemanticColor
	symbol string
}

// paintRanked draws labelled bars against the largest value: label, bar,
// count, then an optional note in the error color.
func (d *AgentDetails) paintRanked(p pen, row int, rows []shareRow) int {
	peak, labelW, countW, noteW := 0, 0, 0, 0
	for _, r := range rows {
		peak = max(peak, r.value)
		labelW = max(labelW, rendering.VisibleWidth(d.glyph(r.symbol)+r.label))
		countW = max(countW, rendering.VisibleWidth(Count(int64(r.value))))
		if r.note != "" {
			noteW = max(noteW, rendering.VisibleWidth(r.note)+1)
		}
	}
	labelW = min(labelW, max(8, p.width/2))
	barW := max(3, min(28, p.width-labelW-countW-3-noteW))
	for _, r := range rows {
		x := 0
		if icon := d.glyph(r.symbol); icon != "" {
			x = p.text(0, row, labelW, icon, r.role, 0)
		}
		p.text(x, row, labelW-x, r.label, ui.ColorFg, 0)
		share := 0.0
		if peak > 0 {
			share = float64(r.value) / float64(peak)
		}
		p.bar(labelW+1, row, barW, share, r.role)
		p.right(labelW+2+barW, row, countW, Count(int64(r.value)), ui.ColorMuted, 0)
		if r.note != "" {
			p.text(labelW+3+barW+countW, row, noteW, r.note, ui.ColorError, 0)
		}
		row++
	}
	return row
}

func (d *AgentDetails) eventsCard() card {
	r := d.data.Report
	failed := 0
	for _, e := range r.Errors {
		failed += e.Count
	}
	return card{icon: "\uf0e7", title: "Events", note: requests(r.Requests), body: func(p pen, row int) int {
		return d.paintRanked(p, row, []shareRow{
			{label: "Prompts", value: r.Prompts, role: ui.ColorAccent, symbol: "\uf007"},
			{label: "Steering", value: r.Steering, role: ui.ColorAccent2, symbol: "\uf14e"},
			{label: "Replies", value: r.Replies, role: ui.ColorAccent, symbol: "\uf27a"},
			{label: "Tool calls", value: r.ToolCalls, role: ui.ColorAccent, symbol: "\uf0ad"},
			{label: "Tool errors", value: r.ToolErrors, role: ui.ColorError, symbol: "\uf071"},
			{label: "Failed requests", value: failed, role: ui.ColorError, symbol: "\uf00d"},
		})
	}}
}

func (d *AgentDetails) toolsCard() card {
	tools := d.data.Report.Tools
	return card{icon: "\uf0ad", title: "Tools", body: func(p pen, row int) int {
		if len(tools) == 0 {
			p.text(0, row, p.width, "This agent has not used a tool.", ui.ColorMuted, 0)
			return row + 1
		}
		rows := make([]shareRow, len(tools))
		for i, tool := range tools {
			rows[i] = shareRow{label: tool.Name, value: tool.Calls, role: ui.ColorAccent}
			if tool.Errors > 0 {
				rows[i].note = fmt.Sprintf("%d failed", tool.Errors)
			}
		}
		return d.paintRanked(p, row, rows)
	}}
}

func (d *AgentDetails) diskCard() card {
	r := d.data.Report
	total := r.DatabaseBytes + r.SubagentBytes + r.FolderBytes
	return card{icon: "\uf0a0", title: "Disk use", note: rendering.FormatBytes(total), body: func(p pen, row int) int {
		if total <= 0 {
			p.text(0, row, p.width, "Nothing is saved on disk yet.", ui.ColorMuted, 0)
			return row + 1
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
			p.text(2, row, p.width-2, part.label, ui.ColorFg, 0)
			p.right(0, row, p.width, fmt.Sprintf("%s  %3.0f%%", rendering.FormatBytes(part.bytes), float64(part.bytes)*100/float64(total)), ui.ColorMuted, 0)
			row++
		}
		return row
	}}
}

func (d *AgentDetails) modelsCard() card {
	r := d.data.Report
	return card{icon: "\uf085", title: "Models", note: plural(len(r.Models), "model"), body: func(p pen, row int) int {
		if len(r.Models) == 0 {
			p.text(0, row, p.width, "No model requests are recorded.", ui.ColorMuted, 0)
			return row + 1
		}
		nameW := 8
		for _, model := range r.Models {
			nameW = max(nameW, rendering.VisibleWidth(modelName(model)))
		}
		nameW = min(nameW, max(8, p.width/2))
		barW := max(4, min(24, p.width-nameW-28))
		for _, model := range r.Models {
			p.text(0, row, nameW, modelName(model), ui.ColorFg, 0)
			share := 0.0
			if r.CostUSD > 0 {
				share = model.CostUSD / r.CostUSD
			}
			p.bar(nameW+2, row, barW, share, ui.ColorAccent)
			p.text(nameW+3+barW, row, p.width, fmt.Sprintf("%s · %s · %s in", USD(model.CostUSD), requests(model.Requests), Tokens(model.InputTokens)), ui.ColorMuted, 0)
			row++
		}
		return row
	}}
}

func (d *AgentDetails) paintFacts(p pen, row int) int {
	labelW := 0
	for _, fact := range d.data.Facts {
		if fact.Label != "" {
			labelW = max(labelW, rendering.VisibleWidth(fact.Label))
		}
	}
	labelW = min(labelW, max(10, p.width/3))
	first := true
	for _, fact := range d.data.Facts {
		switch {
		case fact.Label == "" && fact.Value == "":
		case fact.Label == "":
			if !first {
				row++
			}
			p.text(0, row, p.width, fact.Value, ui.ColorAccent2, cell.AttrBold)
			row++
		default:
			p.text(0, row, labelW, fact.Label, ui.ColorMuted, 0)
			p.text(labelW+2, row, p.width-labelW-2, fact.Value, fact.Role, 0)
			row++
		}
		first = false
	}
	return row
}
