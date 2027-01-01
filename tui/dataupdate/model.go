// Package dataupdate shows the core's data update: the detached page a user
// sees the first time a new Crude starts with data that an older Crude saved.
// It shows the update's progress, the backup it keeps and anything it could
// not update. It owns no data and no connection: the shell feeds it the
// statuses the core publishes.
package dataupdate

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreprotocol"
	"crude/internal/elevation"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/hostterm"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Result is the user's choice when the page closes.
type Result int

const (
	// Continue opens Crude.
	Continue Result = iota
	// Quit closes this window; the core keeps updating.
	Quit
)

// Status is one item of the status feed.
type Status struct {
	Update coreprotocol.DataUpdate
	// Err ends the feed: the core closed the connection without a final status.
	Err error
}

const (
	continueID ui.ComponentID = "dataupdate/continue"
	retryID    ui.ComponentID = "dataupdate/retry"
	quitID     ui.ComponentID = "dataupdate/quit"
	barID      ui.ComponentID = "dataupdate/bar"
)

// finishedPause shows a clean finish at 100% before Crude opens.
const finishedPause = 900 * time.Millisecond

type statusMsg Status
type frameMsg struct{}
type continueMsg struct{ generation int }

// Model is the standalone Tea model of the page.
type Model struct {
	ctx        context.Context
	feed       <-chan Status
	retry      func()
	status     coreprotocol.DataUpdate
	feedErr    error
	result     Result
	generation int
	rate       rateMeter
	root       *page
	host       *ui.Host
	comp       *compositor.Compositor
	surf       *surface.Surface
	closed     bool
}

// Run shows the page until the update finishes or the user quits.
// A hosted viewer (a paired browser) gets it on its terminal, with its icons
// and its pointing device; nil is this process's console.
func Run(ctx context.Context, first coreprotocol.DataUpdate, feed <-chan Status, retry func(), viewer *hostterm.Terminal) (Result, error) {
	var options []tea.ProgramOption
	if viewer != nil {
		options = viewer.ProgramOptions()
	}
	m := newModel(ctx, first, feed, retry, viewer)
	_, err := tea.NewProgram(m, append(options, tea.WithContext(ctx), tea.WithWidthMethod(ansi.GraphemeWidth))...).Run()
	return m.result, err
}

// NewModel builds the page for a first status.
func NewModel(ctx context.Context, first coreprotocol.DataUpdate, feed <-chan Status, retry func()) *Model {
	return newModel(ctx, first, feed, retry, nil)
}

func newModel(ctx context.Context, first coreprotocol.DataUpdate, feed <-chan Status, retry func(), viewer *hostterm.Terminal) *Model {
	th := theme.FromPreset(first.Theme)
	th.Tree.Config.UseNerdFont = first.NerdFont
	if viewer != nil && viewer.NerdFont {
		th.Tree.Config.UseNerdFont = &viewer.NerdFont // the browser ships the font
	}
	tokens := ui.NewTokenSet(th)
	m := &Model{ctx: ctx, feed: feed, retry: retry, result: Quit}
	m.root = newPage(tokens)
	m.host = ui.NewHost(th, m.root)
	if viewer != nil {
		m.host.SetCoarsePointer(viewer.Touch())
	}
	m.comp = compositor.NewCompositor(80, 24)
	m.surf = surface.NewSurface("dataupdate", 80, 24, cell.BlankCell(tokens.Color(ui.ColorBg)))
	m.host.Resize(80, 24)
	m.apply(Status{Update: first})
	return m
}

// Result reports the choice after the program ends.
func (m *Model) Result() Result { return m.result }

// Init starts the frame clock and follows the first status. An update can
// already be finished by the time the shell opens this page.
func (m *Model) Init() tea.Cmd { return tea.Batch(m.followStatus(), frame()) }

func (m *Model) followStatus() tea.Cmd {
	if m.feedErr != nil {
		return nil
	}
	if !m.status.Final {
		return m.next()
	}
	if m.status.Phase != coreprotocol.DataUpdateFinished || len(m.status.Problems) != 0 {
		return nil
	}
	m.generation++
	generation := m.generation
	return tea.Tick(finishedPause, func(time.Time) tea.Msg { return continueMsg{generation} })
}

func (m *Model) next() tea.Cmd {
	if m.feed == nil {
		return nil
	}
	feed, ctx := m.feed, m.ctx
	return func() tea.Msg {
		select {
		case s, ok := <-feed:
			if !ok {
				return nil
			}
			return statusMsg(s)
		case <-ctx.Done():
			return nil
		}
	}
}

func frame() tea.Cmd {
	return tea.Tick(33*time.Millisecond, func(time.Time) tea.Msg { return frameMsg{} })
}

func (m *Model) apply(s Status) {
	if s.Err != nil {
		if !m.status.Final {
			m.feedErr = s.Err
		}
	} else {
		m.feedErr = nil
		if s.Update.Phase == coreprotocol.DataUpdateUpdating && m.status.Phase != coreprotocol.DataUpdateUpdating {
			m.rate = rateMeter{}
		}
		m.status = s.Update
		m.rate.add(time.Now(), s.Update.Done)
	}
	m.root.set(m.status, m.feedErr, m.rate.remaining(m.status.Total-m.status.Done))
	m.layout()
	if id := m.root.primary(); id != "" {
		m.host.Focus(id)
	}
}

func (m *Model) layout() { m.host.MarkLayout(); m.host.Layout() }

// View paints the page through the same host and compositor as the
// introduction, so the wordmark, colors and controls match.
func (m *Model) View() tea.View {
	m.layout()
	m.host.SetFrame(int(time.Now().UnixMilli()))
	m.comp.BeginFrame()
	m.comp.Root().AddChild(m.surf)
	m.host.Paint(m.surf.Buffer())
	m.comp.Composite()
	v := tea.NewView(m.comp.Present())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true
	v.KeyboardEnhancements = ui.KeyboardEnhancements()
	v.WindowTitle = elevation.Title("Crude")
	v.IconName = v.WindowTitle
	return v
}

// Update applies core progress and routes input to the visible controls.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.closed {
		return m, nil
	}
	msg = ui.NormalizeKeyMsg(msg)
	switch v := msg.(type) {
	case hostterm.ViewerMsg:
		m.host.SetCoarsePointer(v.Touch)
		m.layout()
		return m, nil
	case tea.WindowSizeMsg:
		w, h := max(0, v.Width), max(0, v.Height)
		m.host.Resize(w, h)
		m.comp.Resize(w, h)
		m.surf.Resize(w, h)
		m.layout()
		return m, nil
	case tea.BlurMsg:
		m.host.SetFocusActive(false)
		return m, nil
	case tea.FocusMsg:
		m.host.SetFocusActive(true)
		return m, nil
	case frameMsg:
		// Only an unmeasured bar moves; otherwise a slow tick keeps time text fresh.
		if m.root.bar.NeedsFrame() {
			return m, frame()
		}
		return m, tea.Tick(time.Second, func(time.Time) tea.Msg { return frameMsg{} })
	case statusMsg:
		m.apply(Status(v))
		return m, m.followStatus()
	case continueMsg:
		if v.generation == m.generation {
			return m, m.finish(Continue)
		}
		return m, nil
	case tea.KeyPressMsg:
		switch {
		case v.String() == "ctrl+q" || v.Code == tea.KeyEsc && !ui.IsModifiedEscape(v):
			return m, m.finish(Quit)
		case v.Code == tea.KeyTab:
			m.root.cycle(m.host, v.Mod.Contains(tea.ModShift))
			return m, nil
		}
	}
	r := m.host.Handle(msg)
	if r.Action != nil {
		switch r.Action.ID {
		case "dataupdate.continue":
			return m, m.finish(Continue)
		case "dataupdate.quit":
			return m, m.finish(Quit)
		case "dataupdate.retry":
			if m.retry != nil {
				m.retry()
			}
			m.apply(Status{Update: coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateChecking, Version: m.status.Version, Theme: m.status.Theme}})
			// The pending feed read still owns the next core status.
			return m, nil
		}
	}
	m.layout()
	return m, r.Cmd
}

func (m *Model) finish(result Result) tea.Cmd {
	m.result, m.closed = result, true
	return tea.Quit
}

// rateMeter estimates the time left from the progress of the last seconds.
type rateMeter struct {
	start, last    time.Time
	startDone      int64
	lastDone       int64
	bytesPerSecond float64
}

func (r *rateMeter) add(now time.Time, done int64) {
	if r.start.IsZero() {
		r.start, r.startDone = now, done
	}
	if elapsed := now.Sub(r.last).Seconds(); !r.last.IsZero() && elapsed > 0 && done >= r.lastDone {
		current := float64(done-r.lastDone) / elapsed
		if r.bytesPerSecond == 0 {
			r.bytesPerSecond = current
		} else {
			r.bytesPerSecond = 0.8*r.bytesPerSecond + 0.2*current
		}
	}
	r.last, r.lastDone = now, done
}

// remaining is the estimate, or zero before there is a measured rate.
func (r rateMeter) remaining(left int64) time.Duration {
	if left <= 0 || r.bytesPerSecond <= 0 || r.last.Sub(r.start) < 2*time.Second {
		return 0
	}
	return time.Duration(float64(left) / r.bytesPerSecond * float64(time.Second))
}

func timeLeft(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < 10*time.Second:
		return "A few seconds left"
	case d < 90*time.Second:
		return fmt.Sprintf("About %d seconds left", int(d.Seconds()+5)/10*10)
	default:
		return fmt.Sprintf("About %d minutes left", int(d.Minutes()+0.5))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// page is the one component tree of the page.
type page struct {
	ui.Base
	tokens                *ui.TokenSet
	bar                   *ui.ProgressBar
	continueButton, retry *ui.Button
	quit                  *ui.Button
	status                coreprotocol.DataUpdate
	feedErr               error
	left                  time.Duration
	content               ui.Rect
	mark                  bool // the page has room for the wordmark
	lines                 []pageLine
}

// pageLine is one line of the page, in rows of the window and columns of the
// content. An icon stands before the text.
type pageLine struct {
	row, col int
	icon     string
	iconRole ui.SemanticColor
	text     string
	role     ui.SemanticColor
	bold     bool
}

func newPage(tokens *ui.TokenSet) *page {
	p := &page{Base: ui.NewBase("dataupdate"), tokens: tokens}
	p.bar = ui.NewProgressBar(barID, tokens)
	p.bar.SetSurfaceBackground(ui.ColorBg)
	p.continueButton = ui.NewButton(continueID, "Continue", "dataupdate.continue")
	p.retry = ui.NewButton(retryID, "Try again", "dataupdate.retry")
	p.quit = ui.NewButton(quitID, "Quit", "dataupdate.quit")
	for _, b := range []*ui.Button{p.continueButton, p.retry, p.quit} {
		b.SetTokens(tokens)
		b.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	p.continueButton.SetVariant(ui.VariantPrimary)
	p.retry.SetVariant(ui.VariantPrimary)
	p.quit.SetVariant(ui.VariantSecondary)
	return p
}

func (p *page) set(status coreprotocol.DataUpdate, feedErr error, left time.Duration) {
	p.status, p.feedErr, p.left = status, feedErr, left
	if feedErr != nil {
		p.bar.SetMeasurement(status.Done, max(status.Total, 1))
		return
	}
	switch status.Phase {
	case coreprotocol.DataUpdateChecking:
		p.bar.SetMeasurement(0, 0)
	case coreprotocol.DataUpdateFinished:
		p.bar.SetMeasurement(1, 1)
	default:
		p.bar.SetMeasurement(status.Done, max(status.Total, 1))
	}
}

// buttons are the actions this status offers, the primary one first.
func (p *page) buttons() []*ui.Button {
	switch {
	case p.feedErr != nil:
		return []*ui.Button{p.continueButton, p.quit}
	case p.status.Phase == coreprotocol.DataUpdateNoSpace:
		return []*ui.Button{p.retry, p.quit}
	case p.status.Phase == coreprotocol.DataUpdateNewer || p.status.Phase == coreprotocol.DataUpdateBlocked:
		return []*ui.Button{p.quit}
	case p.status.Phase == coreprotocol.DataUpdateFinished && p.status.Final:
		return []*ui.Button{p.continueButton, p.quit}
	}
	return nil
}

func (p *page) primary() ui.ComponentID {
	if buttons := p.buttons(); len(buttons) > 0 {
		return buttons[0].ID()
	}
	return ""
}

func (p *page) cycle(host *ui.Host, back bool) {
	buttons := p.buttons()
	if len(buttons) == 0 {
		return
	}
	at := 0
	for i, b := range buttons {
		if host.Focused() == b.ID() {
			at = i
		}
	}
	step := 1
	if back {
		step = len(buttons) - 1
	}
	host.Focus(buttons[(at+step)%len(buttons)].ID())
}

func (p *page) Children() []ui.Component {
	var children []ui.Component
	if p.showProgress() {
		children = append(children, p.bar)
	}
	for _, b := range p.buttons() {
		children = append(children, b)
	}
	return children
}

func (p *page) showProgress() bool {
	if p.feedErr != nil {
		return false
	}
	switch p.status.Phase {
	case coreprotocol.DataUpdateChecking, coreprotocol.DataUpdateUpdating, coreprotocol.DataUpdateFinished:
		return true
	default:
		return false
	}
}

const (
	markRows = 1 + ui.BannerHeight + 2 // never against the edge of the window
	keysRows = 3                       // the keys, with a blank row above and below
	usual    = 24                      // the rows of a usual page; the top does not move while it grows
	iconCols = 3
)

// Layout builds the page from its content: the words, and then the buttons
// right below them. The wordmark gives its place away first, and a long list of
// files next, so the way out and the folder of the backup always show.
func (p *page) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	p.lines = p.lines[:0]
	side := 2
	if r.W < 48 {
		side = 1
	}
	w := min(ui.PageWidth, max(1, r.W-2*side))
	p.content = ui.Rect{X: max(0, (r.W-w)/2), W: w, H: r.H}
	for _, b := range []*ui.Button{p.continueButton, p.retry, p.quit} {
		b.Layout(ctx, ui.Rect{})
	}
	p.bar.Layout(ctx, ui.Rect{})

	hint := p.hint()
	bottom := r.H
	if hint != "" {
		bottom = max(0, r.H-keysRows)
	}
	buttonRows := 0
	buttons := p.buttons()
	if len(buttons) > 0 {
		buttonRows = 1 + buttons[0].Measure(ctx, ui.Loose(w, ui.PhoneTargetRows)).H
	}
	files := append(append([]coreprotocol.DataUpdateProblem(nil), p.status.Newer...), p.status.Problems...)
	room := bottom - buttonRows
	need := p.write(0, files, -1)
	top, budget := 0, -1
	p.mark = need+markRows <= room
	if p.mark {
		top = max(0, min(room-need-markRows, max(0, r.H-keysRows-usual)*2/5))
		p.content.Y = top
		top += markRows
	} else if need > room {
		p.content.Y = 0
		rest := p.write(0, nil, -1)
		budget = max(1, room-rest-1)
	}
	row := p.write(top, files, budget)
	if p.showProgress() {
		// The bar is the last thing above the numbers.
		p.bar.Layout(ctx, ui.Rect{X: p.content.X, Y: p.barRow(top), W: w, H: 1})
	}
	p.layoutButtons(ctx, row+1, buttons)
	if hint != "" {
		p.center(r.H-2, hint, ui.ColorMuted, false)
	}
}

func (p *page) layoutButtons(ctx ui.LayoutContext, row int, buttons []*ui.Button) {
	c, total := p.content, 2*max(0, len(buttons)-1)
	sizes := make([]ui.Size, len(buttons))
	for i, b := range buttons {
		sizes[i] = b.Measure(ctx, ui.Loose(c.W, ui.PhoneTargetRows))
		total += sizes[i].W
	}
	x := c.X + max(0, (c.W-total)/2)
	for i, b := range buttons {
		b.Layout(ctx, ui.Rect{X: x, Y: row, W: min(sizes[i].W, max(0, c.X+c.W-x)), H: sizes[i].H})
		x += sizes[i].W + 2
	}
}

func (p *page) center(row int, text string, role ui.SemanticColor, bold bool) {
	p.lines = append(p.lines, pageLine{row: row, col: max(0, (p.content.W-rendering.VisibleWidth(text))/2), text: text, role: role, bold: bold})
}

// paragraph is the width that words in the middle of the page wrap at.
func (p *page) paragraph() int { return min(72, p.content.W) }

func (p *page) titleRows() int {
	title, subtitle := p.title()
	rows := len(rendering.WordWrap(title, p.paragraph()))
	if subtitle != "" {
		rows += len(rendering.WordWrap(subtitle, p.paragraph()))
	}
	return rows
}

// barRow is the row of the progress bar on a page whose words start at top.
func (p *page) barRow(top int) int { return top + p.titleRows() + 1 }

// write builds the words from row top on and returns the row after them. most
// bounds the rows of files; a negative value shows them all.
func (p *page) write(top int, files []coreprotocol.DataUpdateProblem, most int) int {
	p.lines = p.lines[:0]
	nerd, row := p.tokens.NerdFont(), top
	title, subtitle := p.title()
	role := ui.ColorFg
	if p.refused() {
		role = ui.ColorWarning
	}
	for _, line := range rendering.WordWrap(title, p.paragraph()) {
		p.center(row, line, role, true)
		row++
	}
	if subtitle != "" {
		for _, line := range rendering.WordWrap(subtitle, p.paragraph()) {
			p.center(row, line, ui.ColorMuted, false)
			row++
		}
	}
	wrapped := func(col int, text string, role ui.SemanticColor) {
		for _, line := range rendering.WordWrap(text, max(1, p.content.W-col)) {
			p.lines = append(p.lines, pageLine{row: row, col: col, text: line, role: role})
			row++
		}
	}
	atEnd := func(text string, role ui.SemanticColor) {
		p.lines = append(p.lines, pageLine{row: row, col: max(0, p.content.W-rendering.VisibleWidth(text)), text: text, role: role})
	}
	detail := p.detail()
	switch {
	case p.showProgress():
		row += 2 // a blank row and the bar
		if !p.bar.NeedsFrame() {
			atEnd(fmt.Sprintf("%d%%", int(p.bar.Fraction()*100)), ui.ColorFg)
		}
		p.lines = append(p.lines, pageLine{row: row, text: rendering.TruncateVisual(detail, max(0, p.content.W-6), "…"), role: ui.ColorMuted})
		row++
	case detail != "":
		for _, line := range rendering.WordWrap(detail, p.paragraph()) {
			p.center(row, line, ui.ColorMuted, false)
			row++
		}
	}

	if stores := p.stores(); len(stores) > 0 {
		row++
		glyphs := p.tokens.Glyphs()
		for _, store := range stores {
			mark, ink, state := glyphs.SwitchOff, ui.ColorMuted, "waiting"
			switch {
			case store.Done+store.Failed == store.Files && store.Failed > 0:
				mark, ink, state = ui.WarningIcon.ForFont(nerd), ui.ColorWarning, fmt.Sprintf("%d updated, %d not updated", store.Done, store.Failed)
			case store.Done+store.Failed == store.Files:
				mark, ink, state = ui.SuccessIcon.ForFont(nerd), ui.ColorSuccess, plural(store.Done, "file updated", "files updated")
			case store.Name == p.status.Step:
				mark, ink, state = glyphs.SwitchOn, ui.ColorAccent, fmt.Sprintf("%d of %d", store.Done+store.Failed, store.Files)
			}
			p.lines = append(p.lines, pageLine{row: row, icon: mark, iconRole: ink, col: iconCols, text: store.Name, role: ui.ColorFg})
			atEnd(state, ui.ColorMuted)
			row++
		}
	}
	if len(files) > 0 {
		row++
		first := row
		for _, file := range files {
			text := file.Path + ": " + file.Detail
			if rows := len(rendering.WordWrap(text, max(1, p.content.W-iconCols))); most >= 0 && row > first && row-first+rows > most-1 {
				wrapped(iconCols, "More files are listed in core.log.", ui.ColorMuted)
				break
			}
			p.lines = append(p.lines, pageLine{row: row, icon: ui.WarningIcon.ForFont(nerd), iconRole: ui.ColorWarning})
			wrapped(iconCols, text, ui.ColorFg)
		}
	}
	if p.status.Backup != "" {
		row++
		p.lines = append(p.lines, pageLine{row: row, text: "Backup folder", role: ui.ColorMuted})
		row++
		wrapped(0, p.status.Backup, ui.ColorFg)
	}
	return row
}

// stores are the kinds of saved data that the page counts.
func (p *page) stores() []coreprotocol.DataUpdateStore {
	if p.status.Phase == coreprotocol.DataUpdateBlocked || p.feedErr != nil {
		return nil
	}
	var stores []coreprotocol.DataUpdateStore
	for _, store := range p.status.Stores {
		if store.Files > 0 {
			stores = append(stores, store)
		}
	}
	return stores
}

// refused reports that Crude cannot open now.
func (p *page) refused() bool {
	switch p.status.Phase {
	case coreprotocol.DataUpdateNewer, coreprotocol.DataUpdateBlocked, coreprotocol.DataUpdateNoSpace:
		return true
	default:
		return p.feedErr != nil
	}
}

func (p *page) hint() string {
	switch {
	case p.feedErr != nil:
		return ""
	case p.status.Phase == coreprotocol.DataUpdateNewer:
		return "Install the newer Crude to open this data."
	case p.status.Phase == coreprotocol.DataUpdateNoSpace:
		return "Free some space, then select Try again."
	case len(p.buttons()) == 0:
		return "Esc closes this window. The update continues."
	}
	return ""
}

func (p *page) title() (string, string) {
	s := p.status
	switch {
	case p.feedErr != nil:
		return "Could not read the update status", "Select Continue to connect again."
	case s.Phase == coreprotocol.DataUpdateChecking:
		return "Checking saved data", ""
	case s.Phase == coreprotocol.DataUpdateUpdating:
		return "Updating saved data", ""
	case s.Phase == coreprotocol.DataUpdateNoSpace:
		return "Not enough disk space for the update", ""
	case s.Phase == coreprotocol.DataUpdateNewer:
		return "This data needs a newer Crude", "Crude did not change your files."
	case s.Phase == coreprotocol.DataUpdateBlocked:
		steps := "Quit Crude. Keep the original file and its journal files together. "
		if s.Backup == "" {
			steps += "Check the backups folder. "
		} else {
			steps += "Check the backup folder below. "
		}
		return "Crude could not update your saved data", steps + "Restore a known good backup in a separate profile with the matching Crude version."
	}
	if n := len(s.Problems); n > 0 {
		return "Crude updated your saved data", plural(n, "file stays as it was.", "files stay as they were.")
	}
	return "Your saved data is up to date", "Crude opens in a moment."
}

func (p *page) detail() string {
	s := p.status
	if p.feedErr != nil {
		if s.FilesDone > 0 && s.Phase == coreprotocol.DataUpdateUpdating {
			return fmt.Sprintf("Last report: %d of %d files updated.", s.FilesDone, s.Files)
		}
		return ""
	}
	switch s.Phase {
	case coreprotocol.DataUpdateUpdating:
		parts := []string{}
		if s.Step != "" {
			parts = append(parts, s.Step)
		}
		parts = append(parts, fmt.Sprintf("%d of %d files complete", s.FilesDone, s.Files))
		if left := timeLeft(p.left); left != "" {
			parts = append(parts, left)
		}
		return strings.Join(parts, " · ")
	case coreprotocol.DataUpdateNoSpace:
		return fmt.Sprintf("The update needs %s. The disk has %s free.", rendering.FormatBytes(s.Needed), rendering.FormatBytes(s.Free))
	case coreprotocol.DataUpdateFinished:
		if s.Files == 0 {
			return "Nothing needed an update."
		}
		return plural(s.Files-len(s.Problems), "file updated", "files updated")
	}
	return ""
}

func (p *page) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := p.Bounds()
	bg := p.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	c := p.content
	x, y := ox+r.X+c.X, oy+r.Y
	if p.mark {
		left := max(0, (c.W-ui.BannerWidth)/2)
		ui.PaintBanner(buf, x+left, y+c.Y+1, c.W-left, p.tokens, bg)
	}
	for _, line := range p.lines {
		if line.row >= r.H || line.col >= c.W {
			continue
		}
		attr := cell.Attrs(0)
		if line.bold {
			attr = cell.AttrBold
		}
		if line.icon != "" {
			buf.WriteString(x, y+line.row, line.icon, p.tokens.Color(line.iconRole), bg, 0)
		}
		buf.WriteString(x+line.col, y+line.row, rendering.TruncateVisual(line.text, c.W-line.col, "…"), p.tokens.Color(line.role), bg, attr)
	}
}

func (p *page) Handle(_ ui.EventContext, _ ui.Event) ui.EventResult { return ui.EventResult{} }

func (p *page) Semantics() ui.Semantics {
	title, _ := p.title()
	return ui.Semantics{Role: ui.RoleGroup, Label: title}
}
