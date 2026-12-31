package workspacehub

import (
	"fmt"
	"slices"
	"time"

	"crude/workspace/projectstore"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

const (
	// OverviewID is the Overview page.
	OverviewID        ui.ComponentID = "workspace-hub/overview"
	overviewRefreshID ui.ComponentID = "workspace-hub/overview/refresh"
	// ActionRefreshUsage reads the cost report again.
	ActionRefreshUsage = "workspacehub.refresh-usage"
)

// SessionSpend is the shown session's cost as this shell knows it.
type SessionSpend struct {
	Cost     statuscenter.CostValue
	Requests int
}

// OverviewData is what the Overview tab shows. Problem explains a report
// that could not be read; the tab never shows a zero in its place.
type OverviewData struct {
	Loading bool
	Problem string
	Report  projectstore.UsageReport
	Session SessionSpend
	Read    time.Time
}

// Overview shows the workspace's cost: tiles for this session, today, the
// last seven days and the whole workspace, a daily chart and a table by model.
type Overview struct {
	ui.Base
	tokens  *ui.TokenSet
	data    OverviewData
	refresh *ui.Button
	scroll  pageScroll
	now     func() time.Time
}

// NewOverview builds an empty Overview that shows that it is reading.
func NewOverview(tokens *ui.TokenSet) *Overview {
	o := &Overview{Base: ui.NewBase(OverviewID), tokens: tokens, data: OverviewData{Loading: true}, now: time.Now}
	o.refresh = ui.NewButton(overviewRefreshID, "Refresh", ActionRefreshUsage)
	o.refresh.SetVariant(ui.VariantSecondary)
	o.refresh.SetWheelTarget(OverviewID)
	o.scroll = newPageScroll(OverviewID, tokens)
	o.SetTokens(tokens)
	return o
}

// SetTokens applies a theme.
func (o *Overview) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	o.tokens = tokens
	o.refresh.SetTokens(tokens)
	o.refresh.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	o.scroll.bar.SetTokens(tokens)
	o.scroll.bar.SetSurfaceBackground(ui.ColorBg)
}

// SetData replaces what the tab shows.
func (o *Overview) SetData(data OverviewData) {
	o.data = data
	o.refresh.SetDisabled(data.Loading)
}

// Data is what the tab shows now.
func (o *Overview) Data() OverviewData { return o.data }

// PreferredFocus is the page itself, so the keyboard can scroll it.
func (o *Overview) PreferredFocus() ui.ComponentID { return OverviewID }

// FocusOrder is the page, then Refresh.
func (o *Overview) FocusOrder() []ui.ComponentID {
	return []ui.ComponentID{OverviewID, overviewRefreshID}
}

// Children are Refresh and the scrollbar.
func (o *Overview) Children() []ui.Component {
	children := []ui.Component{o.refresh}
	if !o.scroll.bar.Bounds().Empty() {
		children = append(children, o.scroll.bar)
	}
	return children
}

// Measure fills the space it is given.
func (o *Overview) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout places Refresh with the heading and the scrollbar at the right edge.
func (o *Overview) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	o.SetBounds(bounds)
	o.refresh.Layout(ctx, ui.Rect{})
	o.scroll.bar.Layout(ctx, ui.Rect{})
	if bounds.Empty() {
		return
	}
	o.scroll.layout(ctx, bounds, o.contentHeight)
	if !ctx.Phone() {
		o.scroll.placeAction(ctx, o.refresh, 0, rendering.VisibleWidth("Cost and use")+1)
	}
}

// PhoneMenu implements ui.PhoneMenu.
func (o *Overview) PhoneMenu() []ui.ActionBarButton {
	return []ui.ActionBarButton{{Label: "Refresh", Action: ActionRefreshUsage, Enabled: !o.data.Loading}}
}

// tile is one headline number. Its detail is the first of details that fits
// the tile, so a narrow tile drops the least important words.
type tile struct {
	label, value string
	details      []string
}

func (o *Overview) tiles() []tile {
	report, now := o.data.Report, o.now()
	var today, week projectstore.DayCost
	for i, day := range report.Days {
		if i >= len(report.Days)-7 {
			week.CostUSD += day.CostUSD
			week.Requests += day.Requests
		}
		if day.Day == now.Format("2006-01-02") {
			today = day
		}
	}
	session := tile{"This agent", "No cost yet", []string{"No requests yet"}}
	if o.data.Session.Requests > 0 {
		cost, count := o.data.Session.Cost, requests(o.data.Session.Requests)
		session = tile{"This agent", rendering.FormatUsageCost(cost), []string{count}}
		// Say in words what the compact "≥" mark means. A narrow
		// tile keeps the explanation before the request count.
		switch {
		case !cost.Known && cost.USD > 0:
			session.details = []string{count + " · some have no price", "Some have no price", count}
		case !cost.Known:
			session.value = noPrice
		}
	}
	// The workspace counts sessions when the report has them, else requests.
	count := requests(report.Requests)
	if len(report.Sessions) > 0 {
		count = sessionsLabel(len(report.Sessions))
	}
	workspaceDetails := []string{count}
	if report.First > 0 {
		workspaceDetails = []string{count + " since " + Day(time.Unix(0, report.First), now), count}
	}
	return []tile{
		session,
		o.spent("Today", today),
		o.spent("Last 7 days", week),
		{"This workspace", o.cost(report.CostUSD), workspaceDetails},
	}
}

const noPrice = "No price"

// cost is an amount of the report. It has no zero for requests without a price.
func (o *Overview) cost(usd float64) string {
	if usd == 0 && o.data.Report.CostUSD == 0 && o.data.Report.UnknownCost > 0 {
		return noPrice
	}
	return USD(usd)
}

// spent is the tile of a period. A period without requests says so.
func (o *Overview) spent(label string, cost projectstore.DayCost) tile {
	if cost.Requests == 0 {
		return tile{label, "No cost yet", []string{"No requests yet"}}
	}
	return tile{label, o.cost(cost.CostUSD), []string{requests(cost.Requests)}}
}

// fitting is the first of texts that fits width, else the last.
func fitting(texts []string, width int) string {
	for _, text := range texts {
		if rendering.VisibleWidth(text) <= width {
			return text
		}
	}
	if len(texts) == 0 {
		return ""
	}
	return texts[len(texts)-1]
}

func requests(n int) string {
	if n == 1 {
		return "1 request"
	}
	return Count(int64(n)) + " requests"
}

func sessionsLabel(n int) string {
	if n == 1 {
		return "1 agent"
	}
	return Count(int64(n)) + " agents"
}

const chartRows = 6

func tileColumns(width int) int {
	if width >= 4*18+3*2 {
		return 4
	}
	if width < 2*16+2 {
		return 1
	}
	return 2
}

// waiting reports that the page shows only a short message: no totals were
// read yet. A refresh keeps the previous totals on screen, and its height,
// so the page never jumps back to its top while the core reads.
func (o *Overview) waiting() bool {
	return (o.data.Loading || o.data.Problem != "") && len(o.data.Report.Days) == 0
}

// unused reports that no agent of the workspace sent a request yet.
func (o *Overview) unused() bool {
	return !o.waiting() && o.data.Report.Requests == 0 && o.data.Session.Requests == 0
}

// priced reports a day with a cost, which the chart can draw.
func (o *Overview) priced() bool {
	return slices.ContainsFunc(o.data.Report.Days, func(day projectstore.DayCost) bool { return day.CostUSD > 0 })
}

func (o *Overview) contentHeight(width int) int {
	if o.waiting() || o.unused() {
		return 3
	}
	rows := 2 // heading and gap
	rows += (4 / tileColumns(width)) * 4
	rows += 2 + 2 // chart heading, then the axis or a message, and a gap
	if o.priced() {
		rows += chartRows
	}
	if narrowModels(width) {
		rows += 1 + 3*len(o.data.Report.Models) // heading, then a blank row and two lines each
	} else {
		rows += 3 + len(o.data.Report.Models) // heading, gap, column titles, rows
	}
	if notes := o.modelNotes(width); len(o.data.Report.Models) != 0 && len(notes) != 0 {
		rows += 1 + len(notes) // a gap above them
	}
	return rows
}

// Paint draws the whole page, skipping rows outside the viewport.
func (o *Overview) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := o.Bounds()
	bg := o.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(bg))
	p := o.scroll.pen(buf, o.tokens, originX+bounds.X, originY+bounds.Y)
	width, now := p.width, o.now()
	row := 0
	p.text(0, row, width, "Cost and use", ui.ColorFg, cell.AttrBold)
	if !o.data.Read.IsZero() {
		state := "updated " + ui.RelativeAge(o.data.Read, now)
		if o.data.Loading {
			state = "updating…"
		}
		if room := width - o.refresh.Bounds().W - 14; rendering.VisibleWidth("· "+state) <= room {
			p.text(13, row, room, "· "+state, ui.ColorMuted, 0)
		}
	}
	row += 2
	if o.waiting() {
		if o.data.Loading {
			p.text(0, row, width, "Reading the cost of every agent…", ui.ColorMuted, 0)
		} else {
			p.text(0, row, width, o.data.Problem, ui.ColorError, 0)
		}
		return
	}
	if o.unused() {
		p.text(0, row, width, "No model requests are recorded in this workspace yet.", ui.ColorMuted, 0)
		return
	}
	row = o.paintTiles(p, row, width)
	row = o.paintChart(p, row, width, now)
	o.paintModels(p, row, width)
}

func (o *Overview) paintTiles(p pen, row, width int) int {
	columns := tileColumns(width)
	gap := 2
	tileW := max(8, (width-(columns-1)*gap)/columns)
	for index, t := range o.tiles() {
		col := (index % columns) * (tileW + gap)
		top := row + (index/columns)*4
		p.text(col, top, tileW, t.label, ui.ColorMuted, 0)
		p.text(col, top+1, tileW, t.value, ui.ColorFg, cell.AttrBold)
		p.text(col, top+2, tileW, fitting(t.details, tileW), ui.ColorMuted, 0)
	}
	return row + (4/columns)*4
}

func (o *Overview) paintChart(p pen, row, width int, now time.Time) int {
	// Bars with a gap between them read better than a day more: a narrow
	// page shows fewer days.
	days := o.data.Report.Days
	if fit := max(7, (width+1)/3); 2*len(days) > width && len(days) > fit {
		days = days[len(days)-fit:]
	}
	p.text(0, row, width, "Cost per day", ui.ColorFg, cell.AttrBold)
	end := p.text(13, row, width-13, fmt.Sprintf("· last %d days", len(days)), ui.ColorMuted, 0)
	peak, peakDay := 0.0, ""
	for _, day := range days {
		if day.CostUSD > peak {
			peak, peakDay = day.CostUSD, day.Day
		}
	}
	if peak > 0 && width-end > 20 {
		at, _ := time.ParseInLocation("2006-01-02", peakDay, time.Local)
		p.right(0, row, width, "highest "+USD(peak)+" on "+Day(at, now), ui.ColorMuted, 0)
	}
	row += 2
	if peak <= 0 || len(days) == 0 {
		p.text(0, row, width, "No priced requests in this period.", ui.ColorMuted, 0)
		return row + 2
	}
	colW := min(4, max(1, (width+1)/len(days)))
	barW := colW
	if colW >= 2 {
		barW = colW - 1
	}
	today := now.Format("2006-01-02")
	for index, day := range days {
		level := ui.ColumnLevel(day.CostUSD, peak, chartRows)
		role := ui.ColorAccent
		if day.Day == today {
			role = ui.ColorAccent2
		}
		for cellRow := range chartRows {
			glyph := ui.ColumnCell(level, cellRow)
			for x := range barW {
				if glyph == ' ' && cellRow == 0 {
					p.glyph(index*colW+x, row+chartRows-1, '▁', ui.ColorBorder)
					continue
				}
				p.glyph(index*colW+x, row+chartRows-1-cellRow, glyph, role)
			}
		}
	}
	axis := row + chartRows
	chartW := min(width, colW*len(days))
	first, _ := time.ParseInLocation("2006-01-02", days[0].Day, time.Local)
	middle, _ := time.ParseInLocation("2006-01-02", days[len(days)/2].Day, time.Local)
	p.text(0, axis, chartW, Day(first, now), ui.ColorMuted, 0)
	if label := Day(middle, now); chartW >= 40 {
		p.text((len(days)/2)*colW, axis, chartW/2, label, ui.ColorMuted, 0)
	}
	p.right(0, axis, chartW, "today", ui.ColorMuted, 0)
	return axis + 2
}

// paintModels draws the table by model. Each column is as wide as its widest
// cell over every row, so numbers line up and no column wastes space.
func (o *Overview) paintModels(p pen, row, width int) {
	models := o.data.Report.Models
	p.text(0, row, width, "By model", ui.ColorFg, cell.AttrBold)
	if narrowModels(width) && len(models) > 0 {
		o.paintModelNotes(p, o.paintNarrowModels(p, row+1, width), width)
		return
	}
	row++
	if len(models) == 0 {
		p.text(0, row+1, width, "No model requests are recorded in this workspace yet.", ui.ColorMuted, 0)
		return
	}
	type column struct {
		title string
		cell  func(projectstore.ModelCost) string
		width int
	}
	columns := []column{
		{title: "Requests", cell: func(m projectstore.ModelCost) string { return Count(int64(m.Requests)) }},
		{title: "Input", cell: func(m projectstore.ModelCost) string { return Tokens(m.InputTokens) }},
		{title: "Cached", cell: func(m projectstore.ModelCost) string { return Tokens(m.CachedTokens) }},
		{title: "Output", cell: func(m projectstore.ModelCost) string { return Tokens(m.OutputTokens) }},
		{title: "Cost", cell: func(m projectstore.ModelCost) string { return o.cost(m.CostUSD) }},
	}
	for i := range columns {
		columns[i].width = rendering.VisibleWidth(columns[i].title)
		for _, model := range models {
			columns[i].width = max(columns[i].width, rendering.VisibleWidth(columns[i].cell(model)))
		}
	}
	const shareW = 16
	share := width >= 70 && o.data.Report.CostUSD > 0
	nameW := 0
	for _, model := range models {
		nameW = max(nameW, rendering.VisibleWidth(modelName(model)))
	}
	fixed := func() int {
		total := 0
		for _, c := range columns {
			total += c.width + 2
		}
		if share {
			total += shareW + 2
		}
		return total
	}
	// Drop columns from the least important while the model name is cramped.
	for _, drop := range []string{"Cached", "Output", "Input", "Requests"} {
		if width-fixed() >= min(nameW, 24) {
			break
		}
		for i, c := range columns {
			if c.title == drop {
				columns = append(columns[:i], columns[i+1:]...)
				break
			}
		}
	}
	nameW = max(8, min(nameW, width-fixed()))
	x := nameW + 2
	p.text(0, row+1, nameW, "Model", ui.ColorMuted, 0)
	for _, c := range columns {
		p.right(x, row+1, c.width, c.title, ui.ColorMuted, 0)
		x += c.width + 2
	}
	if share {
		p.text(x, row+1, shareW, "Share of cost", ui.ColorMuted, 0)
	}
	total := o.data.Report.CostUSD
	for index, model := range models {
		y := row + 2 + index
		p.text(0, y, nameW, modelName(model), ui.ColorFg, 0)
		x := nameW + 2
		for _, c := range columns {
			role := ui.ColorMuted
			if c.title == "Cost" {
				role = ui.ColorFg
			}
			p.right(x, y, c.width, c.cell(model), role, 0)
			x += c.width + 2
		}
		if share && total > 0 {
			fraction := model.CostUSD / total
			p.bar(x, y, shareW-5, fraction, ui.ColorAccent)
			p.right(x+shareW-5, y, 5, fmt.Sprintf("%.0f%%", fraction*100), ui.ColorMuted, 0)
		}
	}
	o.paintModelNotes(p, row+2+len(models)+1, width)
}

// narrowModels reports a page too narrow for the columns of the table.
func narrowModels(width int) bool { return width < 48 }

// paintNarrowModels lists the models of a narrow page: the name with its cost,
// then its use. It returns the row after them.
func (o *Overview) paintNarrowModels(p pen, row, width int) int {
	for _, m := range o.data.Report.Models {
		cost := o.cost(m.CostUSD)
		p.text(0, row+1, width-rendering.VisibleWidth(cost)-2, modelName(m), ui.ColorFg, 0)
		p.right(0, row+1, width, cost, ui.ColorFg, cell.AttrBold)
		p.text(0, row+2, width, join(requests(m.Requests), Tokens(m.InputTokens)+" in", Tokens(m.OutputTokens)+" out"), ui.ColorMuted, 0)
		if p.phone {
			p.lead(0, row+1, 1)
		}
		row += 3
	}
	return row + 1
}

// modelNote says what the totals leave out.
type modelNote struct {
	line string
	role ui.SemanticColor
}

func (o *Overview) modelNotes(width int) []modelNote {
	var notes []modelNote
	add := func(text string, role ui.SemanticColor) {
		for _, line := range rendering.WordWrap(text, max(1, width)) {
			notes = append(notes, modelNote{line, role})
		}
	}
	if unknown := o.data.Report.UnknownCost; unknown > 0 {
		add(fmt.Sprintf("%s had no known price and are not in the totals.", requests(unknown)), ui.ColorMuted)
	}
	if unreadable := o.data.Report.Unreadable; unreadable > 0 {
		add(fmt.Sprintf("Crude could not read the files of %d agents. Their cost is not shown.", unreadable), ui.ColorWarning)
	}
	return notes
}

func (o *Overview) paintModelNotes(p pen, row, width int) {
	for i, note := range o.modelNotes(width) {
		p.text(0, row+i, width, note.line, note.role, 0)
	}
}

func modelName(model projectstore.ModelCost) string {
	if model.ModelID == "" {
		return "Unknown model"
	}
	return model.ModelID
}

// Handle scrolls the page.
func (o *Overview) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if o.scroll.handle(evt) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// Semantics describes the page.
func (o *Overview) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace cost", Description: "This workspace: " + USD(o.data.Report.CostUSD)}
}

var _ ui.Parent = (*Overview)(nil)
