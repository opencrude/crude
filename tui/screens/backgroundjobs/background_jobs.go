// Package backgroundjobs provides the session and workspace command tables.
package backgroundjobs

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/command"
	"crude/types/control"
)

const (
	workspaceID     ui.ComponentID = "workspace-jobs"
	ScreenID        ui.ComponentID = "session-background-jobs"
	ActionRowMenu   string         = "backgroundjobs.row-menu"
	ActionTerminate string         = "backgroundjobs.terminate"
	ActionBlur      string         = "backgroundjobs.blur"
	// ActionReveal shows the command's originating call in the conversation.
	ActionReveal string = "backgroundjobs.reveal"
	// ActionOutput opens the command's live output window.
	ActionOutput string = "backgroundjobs.output"
)

const (
	outputLabel    = "Output"
	terminateLabel = "Stop"
	// Bracketed button widths: "[ " + label + " ]".
	terminateButtonW = 8
)

// Control columns inside one job row, left to right.
const (
	columnCommand = iota
	columnOutput
	columnTerminate
)

// stopIcon is Stop where the row has no room for the word.
var stopIcon = ui.ActionIcon{Nerd: "\uf04d", Text: "X"}

const completedRetention = 15 * time.Second

type Job struct {
	SessionID, OwnerName string
	TaskID               string
	Progress             command.Progress
	OwnerID              string
	Handle               string
	Command              string
	PID                  int
	Status               string
	StartedAt            time.Time
	EndedAt              time.Time
	Duration             time.Duration
	ExitCode             int
	Error                string
	Stopping             bool // a stop was sent and the job has not ended yet
}

type Screen struct {
	ui.Base
	wheel  ui.WheelRest
	tokens *ui.TokenSet
	jobs   []Job
	marks  ui.RowMarks
	// lit is the row whose command has the keys, -1 for none. The command
	// paints first in its row, so the buttons beside it stand on its fill.
	lit                       int
	visible                   int
	attention                 bool
	lastNow                   time.Time
	nextExpiry                time.Time
	running                   int
	first, capacity, rowStart int
	pitch                     int  // the rows of one job
	phone                     bool // touch rows (layoutPhone)
	page                      ui.ActionSpans
	mounted                   []ui.Component
	visibleArc                bool
	rules                     map[string]*ui.ProgressRule
	rows                      []Job
	corrected                 map[string]time.Time // the last start of each command that did not fail
	statuses                  []rowStatus
	columns                   columnLayout
	controls                  map[ui.ComponentID]*rowControl
	buttonJobs                map[ui.ComponentID]Job
	children                  []ui.Component
}

// New creates the passive command table for a session deck.
func New(th *theme.Theme) *Screen { return newScreen(th, ScreenID) }

// NewWorkspace creates a table with independent controls for the Workspace page.
func NewWorkspace(th *theme.Theme) *Screen { return newScreen(th, workspaceID) }

func newScreen(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{Base: ui.NewBase(id), tokens: ui.NewTokenSet(th), controls: make(map[ui.ComponentID]*rowControl)}
	s.rebuild(time.Now())
	return s
}

// RunningCount excludes the short-lived finished rows.
func (s *Screen) RunningCount() int { return s.running }

// FailedCount is the number of the failed jobs that the table still shows.
func (s *Screen) FailedCount() int {
	n := 0
	for _, job := range s.rows {
		if job.Status == "failed" && !s.isCorrected(job) {
			n++
		}
	}
	return n
}

// ReplaceSession accepts a complete notice for just one owner. An empty notice
// retires only that owner's rows; an identical notice needs no re-layout.
func (s *Screen) ReplaceSession(session string, jobs []Job, now time.Time) bool {
	start := slices.IndexFunc(s.jobs, func(j Job) bool { return j.SessionID == session })
	if start < 0 {
		start = len(s.jobs)
	}
	end := start
	for end < len(s.jobs) && s.jobs[end].SessionID == session {
		end++
	}
	if slices.Equal(s.jobs[start:end], jobs) {
		return false
	}
	s.jobs = slices.Replace(s.jobs, start, end, jobs...)
	s.rebuild(now)
	return true
}

// Running returns the live commands of a chat in their Jobs order.
func (s *Screen) Running(session, agent string) []Job {
	var result []Job
	if s.running == 0 {
		return nil
	}
	for _, job := range s.rows {
		if job.SessionID == session && job.OwnerID == agent && job.Status == "running" {
			result = append(result, job)
		}
	}
	return result
}

// Reveal puts the page with this command on screen. Never follow a reused handle.
func (s *Screen) Reveal(job Job) ui.ComponentID {
	for i, current := range s.rows {
		if jobKey(current) == jobKey(job) && current.Status == job.Status {
			s.first = i
			return s.controlID(controlReveal, current)
		}
	}
	return s.ID()
}

// ContainsJob validates a delayed action against the actual retained execution.
func (s *Screen) ContainsJob(job Job) bool {
	for _, current := range s.rows {
		if current.SessionID == job.SessionID && current.OwnerID == job.OwnerID &&
			current.Handle == job.Handle && current.TaskID == job.TaskID && current.PID == job.PID && current.StartedAt.Equal(job.StartedAt) {
			return current.Status == job.Status
		}
	}
	return false
}

// MarkStopping answers a press on Stop at once. The next snapshot of the owner
// replaces the row, also when the stop was refused.
func (s *Screen) MarkStopping(job Job, now time.Time) {
	for i := range s.jobs {
		if jobKey(s.jobs[i]) == jobKey(job) && s.jobs[i].Status == "running" {
			s.jobs[i].Stopping = true
			s.rebuild(now)
			return
		}
	}
}

func (s *Screen) SetJobs(jobs []Job, now time.Time) {
	s.jobs = append(s.jobs[:0], jobs...)
	s.rebuild(now)
}

func (s *Screen) Refresh(now time.Time) bool {
	if !s.nextExpiry.IsZero() && now.After(s.nextExpiry) {
		s.rebuild(now)
		return true
	}
	// Time alone changes the label, not the membership or sort order.
	if s.running == 0 || now.Unix() == s.lastNow.Unix() {
		return false
	}
	s.lastNow = now
	return true
}

// TimeOutgrown reports that a shown time needs a wider column than the last
// layout gave it. The host then lays the table out again.
func (s *Screen) TimeOutgrown() bool {
	if s.columns.durationW == 0 {
		return false
	}
	for _, job := range s.rows[min(s.first, len(s.rows)):min(len(s.rows), s.first+len(s.statuses))] {
		if rendering.VisibleWidth(s.durationLabel(job)) > s.columns.durationW {
			return true
		}
	}
	return false
}

// NeedsActivityArc reports whether a visible row shows a download or connection arc.
func (s *Screen) NeedsActivityArc() bool { return s.visibleArc }

func (s *Screen) VisibleCount() int { return s.visible }

func (s *Screen) ActionFocused(id ui.ComponentID) bool {
	if id == s.ID() {
		return true
	}
	_, ok := s.controls[id]
	return ok
}

func (s *Screen) NeedsAttention() bool {
	return s.attention
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	for _, control := range s.controls {
		control.setTokens(tokens)
	}
}

// Children returns only the current rows and any page controls.
func (s *Screen) Children() []ui.Component { return s.mounted }
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: s.PreferredHeight(cs.MaxW, cs.MaxH)})
}

var _ ui.PreferredHeightComponent = (*Screen)(nil)

func (s *Screen) PreferredHeight(_, maxHeight int) int {
	if s.visible == 0 {
		return 0
	}
	if s.phone {
		return min(maxHeight, s.visible*phonePitch)
	}
	return min(maxHeight, 1+s.visible)
}

// controlID identifies a control of a job across layouts.
func (s *Screen) controlID(kind int, job Job) ui.ComponentID {
	return ui.NewID(s.ID(), controlName(kind)+"/"+jobKey(job))
}

// placeControl mounts a control of a job at r and records it in controls.
func (s *Screen) placeControl(ctx ui.LayoutContext, controls map[ui.ComponentID]*rowControl, kind, column, row int, job Job, label string, r ui.Rect) *rowControl {
	id := s.controlID(kind, job)
	control := s.controls[id]
	if control == nil {
		control = newRowControl(id, kind)
	}
	control.owner = s
	control.row, control.column, control.job = row, column, job
	control.setLabel(label)
	control.setTokens(s.tokens)
	control.base().SetDisabled(kind == controlTerminate && job.Stopping)
	control.Layout(ctx, r)
	controls[id] = control
	s.buttonJobs[id] = job
	s.children = append(s.children, control)
	return control
}

// Layout places the rows and their controls. A narrow table keeps the command
// and its state, and a phone has touch rows (layoutPhone).
func (s *Screen) Layout(ctx ui.LayoutContext, rect ui.Rect) {
	s.SetBounds(rect)
	s.phone, s.rowStart, s.pitch = ctx.Phone(), 0, 1
	if s.phone {
		s.pitch = phonePitch
		s.marks.Retain(len(s.rows), func(i int) string { return jobKey(s.rows[i]) })
		s.layoutPhone(ctx, rect)
		return
	}
	s.rowStart = 1
	s.capacity = max(0, rect.H-s.rowStart)
	if s.capacity > 0 {
		s.first = min(s.first/s.capacity, max(0, len(s.rows)-1)/s.capacity) * s.capacity
	} else {
		s.first = 0
	}
	jobs := s.rows[s.first:min(len(s.rows), s.first+s.capacity)]
	s.statuses = s.statuses[:0]
	for _, job := range jobs {
		s.statuses = append(s.statuses, describeStatus(job))
	}
	s.marks.Retain(len(s.rows), func(i int) string { return jobKey(s.rows[i]) })
	s.columns = s.columnWidths(rect.W, jobs)
	s.children = s.children[:0]
	s.buttonJobs = make(map[ui.ComponentID]Job)
	controls := make(map[ui.ComponentID]*rowControl)
	place := func(kind, column, row int, job Job, r ui.Rect, label string) {
		if r.W <= 0 {
			return
		}
		compact := r.W < 5
		if compact && kind == controlOutput {
			label = ui.TerminalIcon.ForFont(s.tokens.NerdFont())
		}
		if compact && kind == controlTerminate {
			label = stopIcon.ForFont(s.tokens.NerdFont())
		}
		control := s.placeControl(ctx, controls, kind, column, row, job, label, r)
		if control.button != nil {
			control.button.SetIcon(ui.ActionIcon{}, 0)
			control.button.SetStripIcon(compact)
		} else {
			control.link.SetInline(ctx.DockInset == 0)
		}
	}
	cols := s.columns
	s.visibleArc = false
	var rules map[string]*ui.ProgressRule
	for index, job := range jobs {
		y := s.rowStart + index
		s.visibleArc = s.visibleArc || showsArc(job) && cols.statusW >= cols.glyphW
		if cols.barW > 0 && hasBar(job) {
			if rules == nil {
				rules = make(map[string]*ui.ProgressRule)
			}
			bar := s.rules[jobKey(job)]
			if bar == nil {
				bar = ui.NewProgressRule(ui.NewID(s.ID(), "progress/"+jobKey(job)), s.tokens)
			}
			bar.SetTokens(s.tokens)
			bar.SetActive(true)
			bar.SetMeasurement(job.Progress.Current, job.Progress.Total)
			bar.Layout(ctx, ui.Rect{X: cols.barX, Y: y, W: cols.barW, H: 1})
			rules[jobKey(job)] = bar
		}
		// The padding of the link stands in the margin of the panel and in the
		// gap after the column, so its text starts below the header.
		if text := s.commandText(job); text != "" && cols.commandW > 0 {
			pad := min(1, ctx.DockInset)
			w := min(rendering.VisibleWidth(text), cols.commandW) + 2*pad
			place(controlReveal, columnCommand, index, job, ui.Rect{X: cols.commandX - pad, Y: y, W: w, H: 1}, text)
		}
		if cols.outputW > 0 {
			place(controlOutput, columnOutput, index, job, ui.Rect{X: cols.outputX, Y: y, W: cols.outputW, H: 1}, outputLabel)
		}
		if job.Status == "running" && cols.terminateW > 0 {
			label := terminateLabel
			if cols.terminateW < terminateButtonW {
				label = string(ui.FirstRune(s.tokens.Glyphs().Close, 'x'))
			}
			place(controlTerminate, columnTerminate, index, job, ui.Rect{X: cols.terminateX, Y: y, W: cols.terminateW, H: 1}, label)
		}
	}
	s.controls = controls
	s.rules = rules
	s.page.Begin(s.ID(), s.tokens)
	if s.capacity > 0 && len(s.rows) > s.capacity && rect.W >= 8 {
		for i, spec := range []struct {
			label, tip, id string
			disabled       bool
		}{{"<", "Previous jobs", "jobs.previous", s.first == 0}, {">", "Next jobs", "jobs.next", s.first+s.capacity >= len(s.rows)}} {
			s.page.Place(ctx, ui.Rect{X: rect.W - 8 + 4*i, W: 4, H: 1}, spec.label, spec.id, "", ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorAccent, PadLeft: 1, Bold: true, Disabled: spec.disabled, Tooltip: spec.tip})
		}
	}
	s.page.End()
	s.mounted = append(s.mounted[:0], s.children...)
	s.mounted = append(s.mounted, s.page.Children()...)
}

func showsArc(job Job) bool {
	return job.Status == "running" && !job.Stopping && (job.Progress.Phase == command.PhaseDownloading || job.Progress.Phase == command.PhaseConnecting)
}

func hasBar(job Job) bool {
	return job.Status == "running" && !job.Stopping && job.Progress.Phase == command.PhaseDownloading && job.Progress.Total > 0
}

// Keep the distinguishing end of a short command on phone-size rows.
// Do not split huge scripts into graphemes just to display a short link.
func (s *Screen) commandText(job Job) string {
	text := rendering.SanitizeForTerminal(job.Command)
	if s.visible > 1 && s.columns.commandW <= 8 && len(text) <= 256 {
		return rendering.TruncateMiddleVisual(text, s.columns.commandW, "…")
	}
	return rendering.TruncateVisual(text, s.columns.commandW, "…")
}

func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	s.lit = -1
	bg := s.tokens.Color(ui.ColorBg)
	muted := s.tokens.Color(ui.ColorMuted)
	ui.FillRect(buf, originX, originY, r, cell.BlankCell(bg))

	x, y := originX+r.X, originY+r.Y
	if s.visible == 0 {
		noJobs.Paint(buf, originX, originY, r, s.tokens, bg, s.phone)
		return
	}
	if s.phone {
		s.paintPhone(buf, x, y, ctx.Frame, bg)
		return
	}
	header := s.selectionHeader()
	head, title := header.Split(ui.Rect{W: s.titleWidth(), H: 1}, 10)
	header.Paint(buf, x, y, head, s.tokens)
	cols := s.columns
	switch {
	case len(s.page.Children()) > 0:
		region := fmt.Sprintf("%d-%d of %d", s.first+1, s.first+len(s.statuses), len(s.rows))
		buf.WriteString(x+title.X, y, rendering.TruncateLine(region, title.W), muted, bg, 0)
	default:
		s.paintHeader(buf, x, y, cols, muted, bg, head.Empty())
	}

	for i, status := range s.statuses {
		job := s.rows[s.first+i]
		checked := s.marks.Has(jobKey(job))
		rowBG := bg
		if checked {
			rowBG = s.tokens.Color(ui.ColorSelection)
			ui.FillTableRow(buf, ui.Rect{X: x, Y: y + s.rowStart + i, W: r.W, H: 1}, rowBG)
		}
		s.paintRow(buf, x, y+s.rowStart+i, cols, job, status.text, ctx.Frame, rowBG)
		s.jobGutters(r.W).Paint(buf, s.tokens, x, y+s.rowStart+i, r.W, checked, false, rowBG)
		if hasBar(job) {
			if bar := s.rules[jobKey(job)]; bar != nil {
				bar.Paint(buf, x, y, ctx)
			}
		}
	}
	ui.RoundTableRows(buf, ui.Rect{X: x, Y: y + s.rowStart, W: r.W, H: len(s.statuses)}, bg, s.tokens)
}

// columnLayout describes the resolved tabular geometry for the current size.
type columnLayout struct {
	commandX, commandW, statusX, statusW     int
	barX, barW, glyphW                       int
	ownerX, ownerW                           int
	handleX, handleW, durationX, durationW   int
	outputX, outputW, terminateX, terminateW int
}

const (
	// barWidth is a progress bar's full length; shorter bars down to
	// barMinWidth still read as progress.
	barWidth, barMinWidth = 18, 6
	// jobFloor keeps a recognizable job name when space is short.
	jobFloor = 16
	// jobRoom is the job name that is whole before the handle takes room.
	jobRoom = 24
	// jobShort is the job name that a tight row keeps beside its time.
	jobShort = 8
	// detailFloor is the error or phase detail a status earns before the
	// optional handle column is shown.
	detailFloor = 32
)

// columnWidths sizes every column from all visible rows together, so each
// column has one width and one position for the whole table. Output and Stop
// end at the right margin. Space goes, in order, to a short job name and each
// row's state, the elapsed time, a recognizable job name, some status detail,
// the handle, and then to the job name and status up to their full text. The job
// column takes what is left, so no space is wasted beside the table. The time
// is whole or absent, never cut. PID and exit evidence belong to the expanded
// result.
func (s *Screen) columnWidths(total int, jobs []Job) columnLayout {
	gap := ui.TableMinGap
	var c columnLayout
	g := s.jobGutters(total)
	right := total
	reserve := func(w int) (int, int) {
		w = min(max(0, right), w)
		right -= w
		x := right
		right -= gap
		return x, w
	}
	var stop, tasks bool
	jobNat, leadMax, taskLead, statusNat := len("Job"), 0, 0, 0
	ownerW, handleW, timeW := 0, len("Handle"), len("Time")
	for i, job := range jobs {
		stop = stop || job.Status == "running"
		jobNat = max(jobNat, rendering.VisibleWidth(rendering.SanitizeForTerminal(job.Command)))
		if s.ID() == workspaceID && job.OwnerName != "" {
			ownerW = max(ownerW, len("Agent"), rendering.VisibleWidth(rendering.SanitizeForTerminal(job.OwnerName)))
		}
		status := s.statuses[i]
		leadMax = max(leadMax, status.leadWidth)
		statusNat = max(statusNat, rendering.VisibleWidth(status.text))
		if hasBar(job) {
			tasks = true
			taskLead = max(taskLead, status.leadWidth)
		}
		if job.Status != "running" {
			glyph, _, _ := s.statusGlyph(job, 0)
			c.glyphW = max(c.glyphW, rendering.VisibleWidth(glyph))
		}
		handleW = max(handleW, rendering.VisibleWidth(job.Handle))
		timeW = max(timeW, rendering.VisibleWidth(s.durationLabel(job)))
	}
	if stop {
		c.glyphW = max(c.glyphW, ui.ActivityArcWidth(), rendering.VisibleWidth(ui.ActivityDot(0)))
	}
	glyphSlot := c.glyphW + 1
	leadMax = max(len("Status"), leadMax+glyphSlot)
	statusNat = max(leadMax, statusNat+glyphSlot)
	if tasks {
		taskLead += glyphSlot
		statusNat = max(statusNat, taskLead+1+barWidth)
	}
	compact := total < 40 || total < 72 && s.tokens.NerdFont()
	outputButtonW := ui.RowActionWidth(s.tokens, ui.TerminalIcon, outputLabel)
	if stop {
		w := ui.RowActionWidth(s.tokens, ui.StopIcon, terminateLabel)
		if total < 72 {
			w = rendering.VisibleWidth(s.tokens.Glyphs().Close) + 4
		}
		if compact {
			w = 3
		}
		c.terminateX, c.terminateW = reserve(w)
	}
	if compact {
		c.outputX, c.outputW = reserve(3)
	} else if right >= outputButtonW || !stop {
		c.outputX, c.outputW = reserve(outputButtonW)
	}
	c.commandX = min(g.Left, max(0, right))
	// right is now the end of the free region. Job and Status share it once
	// the gap between them is paid.
	flex := right - c.commandX - gap
	jobMin := min(jobNat, jobFloor)
	statusFloor := min(statusNat, leadMax+detailFloor)
	// Never let an owner prefix hide the command. Reserve a separate
	// column only when the command and its state will still fit.
	if width := min(ownerW, flex-jobMin-leadMax-gap); width >= len("Agent") {
		c.ownerW = width
		flex -= width + gap
	}
	// A running time gets room for its first hour when that is spare, so that
	// Output and Stop do not move while it counts.
	if hour := max(timeW, len("59m 59s")); stop && flex-(hour+gap) >= jobMin+leadMax {
		timeW = hour
	}
	if flex-(timeW+gap) >= min(jobNat, jobShort)+leadMax {
		c.durationX, c.durationW = reserve(timeW)
		flex -= timeW + gap
	}
	if flex-(handleW+gap) >= min(jobNat, jobRoom)+statusFloor {
		c.handleX, c.handleW = reserve(handleW)
		flex -= handleW + gap
	}
	flex = max(0, flex)
	switch {
	case flex < jobMin+leadMax:
		// Too narrow for both: keep a short job name, then the state.
		c.commandW = min(jobNat, max(min(jobNat, jobShort), flex-leadMax))
		c.statusW = max(0, flex-c.commandW)
	case flex >= jobNat+statusNat:
		c.commandW, c.statusW = jobNat, statusNat
	default:
		widths, floors := [2]int{jobNat, statusNat}, [2]int{jobMin, leadMax}
		ui.FitTableWidths(widths[:], floors[:], flex)
		c.commandW, c.statusW = widths[0], widths[1]
	}
	c.commandW = min(max(c.commandW, flex-c.statusW), max(0, flex))
	c.statusX = c.commandX + c.commandW + gap
	next := c.statusX + c.statusW + gap
	if c.ownerW > 0 {
		c.ownerX = next
		next += c.ownerW + gap
	}
	if c.handleW > 0 {
		c.handleX = next
		next += c.handleW + gap
	}
	if c.durationW > 0 {
		c.durationX = next
		next += c.durationW + gap
	}
	if c.outputW > 0 {
		c.outputX = min(c.outputX, next)
		next = c.outputX + c.outputW + gap
	}
	if c.terminateW > 0 {
		c.terminateX = min(c.terminateX, next)
	}
	if tasks && c.statusW >= taskLead+1+barMinWidth {
		c.barX = c.statusX + taskLead + 1
		c.barW = min(barWidth, c.statusW-taskLead-1)
	}
	return c
}

// paintHeader names the columns. The number of checked jobs takes the place of
// the first name.
func (s *Screen) paintHeader(buf *surface.CellBuffer, x, y int, c columnLayout, muted, bg cell.Color, job bool) {
	if !job {
		c.commandW = 0
	}
	for _, h := range [...]struct {
		label string
		x, w  int
	}{{"Job", c.commandX, c.commandW}, {"Status", c.statusX, c.statusW}, {"Agent", c.ownerX, c.ownerW}, {"Handle", c.handleX, c.handleW}, {"Time", c.durationX, c.durationW}} {
		s.paintCell(buf, x+h.x, y, h.w, h.label, muted, bg, cell.AttrBold, ui.TableAlignLeft)
	}
}

type rowStatus struct {
	text      string
	leadWidth int // state/phase width, without the glyph or failure detail
}

// describeStatus derives stable text when layout processes a new snapshot. The
// shared clock changes only the glyph. Output retains the full error evidence.
func describeStatus(job Job) rowStatus {
	var state, detail string
	switch job.Status {
	case "running":
		state = "Running"
		if job.Progress.Phase != "" {
			state = job.Progress.Phase
		}
		if hasBar(job) {
			state = fmt.Sprintf("%3d%% · %s", job.Progress.Percent(), state)
		}
		if job.Stopping {
			state = "Stopping"
		}
	case "completed":
		state = "Completed"
	case "killed":
		state = "Stopped"
	case "failed":
		state = "Failed"
		summary, _, _ := strings.Cut(strings.TrimSpace(job.Error), "\n")
		if summary = strings.TrimSpace(summary); summary != "" {
			first, size := utf8.DecodeRuneInString(summary)
			detail = string(unicode.ToUpper(first)) + summary[size:]
		}
	default:
		state = "Unknown"
	}
	state = rendering.SanitizeForTerminal(state)
	status := rowStatus{text: state, leadWidth: rendering.VisibleWidth(state)}
	if detail != "" {
		status.text += " · " + rendering.SanitizeForTerminal(detail)
	}
	return status
}

func (s *Screen) paintRow(buf *surface.CellBuffer, x, y int, c columnLayout, job Job, status string, frame int, bg cell.Color) {
	muted := s.tokens.Color(ui.ColorMuted)
	glyph, ink, attr := s.statusGlyph(job, frame)
	w := c.statusW
	if c.barW > 0 && hasBar(job) {
		w = c.barX - c.statusX - 1
	}
	glyphSlot := c.glyphW + 1
	s.paintCell(buf, x+c.statusX, y, min(w, c.glyphW), glyph, ink, bg, attr, ui.TableAlignLeft)
	s.paintCell(buf, x+c.statusX+glyphSlot, y, w-glyphSlot, status, ink, bg, attr, ui.TableAlignLeft)
	if c.ownerW > 0 {
		s.paintCell(buf, x+c.ownerX, y, c.ownerW, rendering.SanitizeForTerminal(job.OwnerName), muted, bg, 0, ui.TableAlignLeft)
	}
	if c.handleW > 0 {
		s.paintCell(buf, x+c.handleX, y, c.handleW, job.Handle, muted, bg, 0, ui.TableAlignLeft)
	}
	if c.durationW > 0 {
		s.paintCell(buf, x+c.durationX, y, c.durationW, s.durationLabel(job), muted, bg, 0, ui.TableAlignLeft)
	}
}

func (s *Screen) durationLabel(job Job) string {
	duration := job.Duration
	if job.Status == "running" && !job.StartedAt.IsZero() {
		duration = s.lastNow.Sub(job.StartedAt)
	}
	if duration <= 0 {
		return "0s"
	}
	return rendering.FormatThinkingDuration(duration)
}

func (s *Screen) statusGlyph(job Job, frame int) (string, cell.Color, cell.Attrs) {
	switch job.Status {
	case "running":
		if showsArc(job) {
			return ui.ActivityArc(frame), s.tokens.Color(ui.ColorAccent2), cell.AttrBold
		}
		return ui.ActivityDot(frame), s.tokens.Color(ui.ColorAccent2), cell.AttrBold
	case "completed":
		return ui.SuccessIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorSuccess), cell.AttrBold
	case "failed", "killed":
		if s.isCorrected(job) {
			return ui.ErrorIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorMuted), 0
		}
		if job.Status == "failed" {
			return ui.ErrorIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorError), cell.AttrBold
		}
		return ui.WarningIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorWarning), cell.AttrBold
	default:
		return "?", s.tokens.Color(ui.ColorMuted), 0
	}
}

func (s *Screen) paintCell(buf *surface.CellBuffer, x, y, width int, text string, fg, bg cell.Color, attr cell.Attrs, align ui.TableColumnAlign) {
	if width <= 0 {
		return
	}
	text = rendering.TruncateLine(text, width)
	tw := min(rendering.VisibleWidth(text), width)
	var cx int
	switch align {
	case ui.TableAlignRight:
		cx = width - tw
	case ui.TableAlignCenter:
		cx = (width - tw) / 2
	}
	if cx < 0 {
		cx = 0
	}
	buf.WriteString(x+cx, y, text, fg, bg, attr)
}

// MenuRequest identifies the table as well as the row. The same execution
// can be visible and selected differently in two tables at once.
type MenuRequest struct {
	Target *Screen
	Job    Job
}

func (s *Screen) menuAction(job Job) *ui.Action {
	return &ui.Action{ID: ActionRowMenu, Payload: MenuRequest{Target: s, Job: job}}
}

type TerminateRequest struct {
	Target *Screen
	Job    Job
}

// RevealRequest asks the host to show the command's originating call.
type RevealRequest struct {
	Target *Screen
	Job    Job
}

// OutputRequest asks the host to open the command's live output window.
type OutputRequest struct {
	Target *Screen
	Job    Job
}

// titleWidth is the room of the number of checked jobs: the first column, or
// the row beside the page buttons, which has no column names.
func (s *Screen) titleWidth() int {
	if pages := len(s.page.Children()); pages > 0 {
		return max(0, s.Bounds().W-4*pages)
	}
	return s.columns.commandX + s.columns.commandW
}

func (s *Screen) changePage(delta int) ui.EventResult {
	next := s.first + delta*s.capacity
	if next < 0 || next >= len(s.rows) || next == s.first {
		return ui.EventResult{Handled: true}
	}
	s.first = next
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Action: &ui.Action{ID: "ui.focus", Payload: s.ID()}}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ActionRowMenu:
		if job, ok := action.Payload.(Job); ok {
			return ui.EventResult{Handled: true, Action: s.menuAction(job)}
		}
	case "jobs.next":
		return s.changePage(1)
	case "jobs.previous":
		return s.changePage(-1)
	}
	if move, ok := action.Payload.(focusMove); ok && action.ID == actionFocusMove {
		return s.moveFocus(move)
	}
	control, ok := s.controls[ui.ComponentID(action.ID)]
	if !ok {
		return ui.EventResult{Action: &action}
	}
	job := s.buttonJobs[control.ID()]
	switch control.kind {
	case controlReveal:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionReveal, Payload: RevealRequest{Target: s, Job: job}}}
	case controlOutput:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionOutput, Payload: OutputRequest{Target: s, Job: job}}}
	case controlTerminate:
		if job.Status == "running" && !job.Stopping {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionTerminate, Payload: TerminateRequest{Target: s, Job: job}}}
		}
	}
	return ui.EventResult{Handled: true}
}

// moveFocus walks the row/column control grid: Left/Right within a row,
// Up/Down to the nearest control in the same column, Tab in reading order.
func (s *Screen) moveFocus(move focusMove) ui.EventResult {
	from := -1
	for index, child := range s.children {
		if child.ID() == move.from {
			from = index
			break
		}
	}
	if from < 0 || len(s.children) == 0 {
		return ui.EventResult{Handled: true}
	}
	current := s.children[from].(*rowControl)
	target := -1
	if (move.kind == moveDown && current.row == len(s.statuses)-1 || move.kind == moveNext && from == len(s.children)-1) && s.first+s.capacity < len(s.rows) {
		return s.changePage(1)
	}
	if (move.kind == moveUp && current.row == 0 || move.kind == movePrevious && from == 0) && s.first > 0 {
		return s.changePage(-1)
	}
	switch move.kind {
	case moveNext, movePrevious:
		step := 1
		if move.kind == movePrevious {
			step = -1
		}
		target = (from + step + len(s.children)) % len(s.children)
	case moveLeft, moveRight:
		step := 1
		if move.kind == moveLeft {
			step = -1
		}
		if next := from + step; next >= 0 && next < len(s.children) && s.children[next].(*rowControl).row == current.row {
			target = next
		}
	case moveUp, moveDown:
		row := current.row + 1
		if move.kind == moveUp {
			row = current.row - 1
		}
		best := -1
		for index, child := range s.children {
			control := child.(*rowControl)
			if control.row != row {
				continue
			}
			if best < 0 || abs(control.column-current.column) < abs(s.children[best].(*rowControl).column-current.column) {
				best = index
			}
		}
		target = best
	}
	if target < 0 {
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.children[target].ID()}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Handle routes selection and job actions without opening output on a mark.
func (s *Screen) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if s.phone {
		if result, done := s.handlePhone(ctx, event); done {
			return result
		}
	}
	if event.Kind == ui.EventMouseWheel {
		if delta := event.WheelDelta(); delta != 0 {
			page := s.wheel.Notches(event)
			if page == 0 {
				return ui.EventResult{Handled: true} // the finger has not moved a page yet
			}
			return s.changePage(page)
		}
	}
	if event.IsKey() {
		switch event.Key.Code {
		case tea.KeyPgUp:
			return s.changePage(-1)
		case tea.KeyPgDown:
			return s.changePage(1)
		}
	}
	if event.Kind == ui.EventMouseClick {
		header := s.selectionHeader()
		head, _ := header.Split(ui.Rect{W: s.titleWidth(), H: 1}, 10)
		if result := header.Handle(ctx, event, head); result.Handled {
			return result
		}
		if res, ok := s.jobGroup(-1).Handle(ctx, event); ok {
			if res.Action != nil {
				res.Action = s.menuAction(res.Action.Payload.(Job))
			}
			return res
		}
		// Command, Output and Stop own their own hits. Tapping the status
		// opens actions without adding a fourth control next to Stop.
		if event.MouseClick.Button == tea.MouseLeft && ctx.LocalX >= s.columns.statusX && ctx.LocalX < s.columns.statusX+s.columns.statusW {
			if job, ok := s.JobAtRow(ctx.LocalY); ok {
				return ui.EventResult{Handled: true, Action: s.menuAction(job)}
			}
		}
	}
	if !event.IsKey() {
		return ui.EventResult{}
	}
	if event.Key.Code == tea.KeyEsc {
		if s.marks.Count() > 0 {
			s.marks.Clear()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		}
		if s.ID() == workspaceID {
			return ui.EventResult{} // The host owns Escape outside the chat deck.
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionBlur, Payload: s}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if len(s.children) == 0 || s.ID() == workspaceID && event.Key.Code == tea.KeyTab && (!ctx.Focused || event.Key.Mod.Contains(tea.ModShift)) {
		return ui.EventResult{}
	}
	if event.Key.Code == tea.KeyUp || event.Key.Code == tea.KeyDown || event.Key.Code == tea.KeyTab {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.children[0].ID()}}
	}
	return ui.EventResult{}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Background jobs", Value: fmt.Sprintf("%d visible", s.visible)}
}

func (s *Screen) rebuild(now time.Time) {
	s.rows = s.visibleJobs(now)
	s.visible = len(s.rows)
	if s.visible == 0 {
		s.first = 0
		s.marks.Clear()
	}
	s.lastNow = now
	s.attention, s.running = false, 0
	s.nextExpiry = time.Time{}
	s.corrected = map[string]time.Time{}
	for _, job := range s.rows {
		if key := commandKey(job); (job.Status == "running" || job.Status == "completed") && job.StartedAt.After(s.corrected[key]) {
			s.corrected[key] = job.StartedAt
		}
	}
	for _, job := range s.rows {
		if job.Status == "running" {
			s.running++
		} else if !job.EndedAt.IsZero() {
			expires := job.EndedAt.Add(completedRetention)
			if s.nextExpiry.IsZero() || expires.Before(s.nextExpiry) {
				s.nextExpiry = expires
			}
		}
		if (job.Status == "failed" || job.Status == "killed") && !s.isCorrected(job) {
			s.attention = true
		}
	}
}

func commandKey(job Job) string { return job.OwnerID + "\x00" + job.Command }

// isCorrected reports a job that ended badly before its owner ran the same
// command again without a failure. Its row stays, but needs nobody.
func (s *Screen) isCorrected(job Job) bool {
	return job.Command != "" && !job.EndedAt.IsZero() && !s.corrected[commandKey(job)].Before(job.EndedAt)
}

// Expired reports whether the finished row has passed its display period.
// The command and its output are retained independently by the command owner.
func Expired(status string, endedAt, now time.Time) bool {
	return status != "running" && !endedAt.IsZero() && now.Sub(endedAt) > completedRetention
}

func (s *Screen) visibleJobs(now time.Time) []Job {
	visible := make([]Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		if Expired(job.Status, job.EndedAt, now) {
			continue
		}
		visible = append(visible, job)
	}
	sort.Slice(visible, func(i, j int) bool {
		// Never move another job under the pointer just because one finished.
		if visible[i].StartedAt.Equal(visible[j].StartedAt) {
			if visible[i].Handle == visible[j].Handle {
				return jobKey(visible[i]) < jobKey(visible[j])
			}
			return visible[i].Handle < visible[j].Handle
		}
		return visible[i].StartedAt.Before(visible[j].StartedAt)
	})
	return visible
}

var _ ui.Component = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)

const actionFocusMove = "backgroundjobs.focus.move"

type moveKind uint8

const (
	moveNext moveKind = iota
	movePrevious
	moveLeft
	moveRight
	moveUp
	moveDown
)

type focusMove struct {
	from ui.ComponentID
	kind moveKind
}

const (
	controlReveal = iota
	controlOutput
	controlTerminate
)

func controlName(kind int) string {
	switch kind {
	case controlReveal:
		return "command"
	case controlOutput:
		return "output"
	default:
		return "terminate"
	}
}

// rowControl is one native control in a job row: the command link, Output or
// Terminate. It adds grid navigation and the row's command identity to the
// shared Button/ActionLink behavior.
type rowControl struct {
	owner *Screen
	ui.Component
	kind   int
	row    int
	column int
	job    Job
	button *ui.Button
	link   *ui.ActionLink
}

func newRowControl(id ui.ComponentID, kind int) *rowControl {
	control := &rowControl{kind: kind}
	if kind == controlReveal {
		control.link = ui.NewActionLink(id, "", string(id))
		control.link.SetVariant(ui.VariantSecondary)
		control.Component = control.link
		return control
	}
	control.button = ui.NewButton(id, "", string(id))
	control.button.SetRegularWeight(true)
	control.button.SetVariant(ui.VariantSecondary)
	control.button.SetRowAction(ui.TerminalIcon)
	if kind == controlTerminate {
		control.button.SetRowAction(ui.StopIcon)
		control.button.SetVariant(ui.VariantDanger)
	}
	control.Component = control.button
	return control
}

func (c *rowControl) setLabel(label string) {
	if c.link != nil {
		c.link.SetLabel(label)
	} else {
		c.button.SetLabel(label)
	}
}

func (c *rowControl) setTokens(tokens *ui.TokenSet) {
	bg := tokens.Color(ui.ColorBg)
	if c.owner.marks.Has(jobKey(c.job)) {
		bg = tokens.Color(ui.ColorSelection)
	}
	c.base().SetTokens(tokens)
	c.base().SetSurfaceBackground(bg)
}

// Paint shows the row of the command that has the keys as selected, from edge
// to edge as in every other list.
func (c *rowControl) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	tokens := c.owner.tokens
	fill := tokens.Color(ui.ColorSelection)
	if c.row == c.owner.lit {
		c.base().SetSurfaceBackground(fill)
		defer c.setTokens(tokens)
	}
	c.Component.Paint(buf, ox, oy, ctx)
	if c.link != nil && ctx.Focused && !c.owner.phone {
		c.owner.lit = c.row
		behind, r := tokens.Color(ui.ColorBg), c.owner.Bounds()
		y := oy + c.Bounds().Y
		for x := ox - 1; x <= ox+r.W; x++ {
			if at := buf.Get(x, y); at.BG.Equal(behind) {
				at.BG = fill
				buf.Set(x, y, at)
			}
		}
		ui.RoundTableRows(buf, ui.Rect{X: ox, Y: y, W: r.W, H: 1}, behind, tokens)
	}
}

// WheelTarget keeps the list reachable over command links and buttons.
func (c *rowControl) WheelTarget() ui.ComponentID { return c.owner.ID() }

func (c *rowControl) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	// Stop stays a button of its own while rows are checked.
	if c.owner != nil && (event.IsKey() || event.Kind == ui.EventMouseClick && (event.MouseClick.Mod != 0 || c.kind != controlTerminate && c.owner.marks.Count() > 0)) {
		local := ctx
		local.LocalY = c.row + c.owner.rowStart
		local.LocalX += c.Bounds().X
		if res, ok := c.owner.jobGroup(c.row).Handle(local, event); ok {
			return res
		}
	}
	if event.IsKey() {
		kind, ok := moveKind(0), true
		switch event.Key.Code {
		case tea.KeyUp:
			kind = moveUp
		case tea.KeyDown:
			kind = moveDown
		case tea.KeyLeft:
			kind = moveLeft
		case tea.KeyRight:
			kind = moveRight
		case tea.KeyTab:
			kind = moveNext
			if event.Key.Mod.Contains(tea.ModShift) {
				kind = movePrevious
			}
		default:
			ok = false
		}
		if ok {
			if c.owner.ID() == workspaceID && (kind == movePrevious && c == c.owner.children[0] && c.owner.first == 0 ||
				kind == moveNext && c == c.owner.children[len(c.owner.children)-1] && c.owner.first+c.owner.capacity >= len(c.owner.rows)) {
				return ui.EventResult{} // Continue to the Workspace tab strip.
			}
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: actionFocusMove, Payload: focusMove{from: c.ID(), kind: kind}}}
		}
	}
	return c.Component.Handle(ctx, event)
}

func (c *rowControl) base() *ui.Button {
	if c.link != nil {
		return &c.link.Button
	}
	return c.button
}

// ControlActions and HandleControl keep the shared semantic-control contract
// of the wrapped Button/ActionLink.
func (c *rowControl) ControlActions() []control.Descriptor { return c.base().ControlActions() }
func (c *rowControl) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	return c.base().HandleControl(ctx, op)
}

// Tooltip identifies the command behind compact row actions.
func (c *rowControl) Tooltip() (string, ui.Rect, bool) {
	r := c.Bounds()
	tip := c.Semantics().Label
	if c.kind == controlReveal {
		tip = c.job.Command
	}
	if c.owner.ID() == workspaceID && c.job.OwnerName != "" {
		tip = c.job.OwnerName + " · " + tip
	}
	return tip, ui.Rect{W: r.W, H: r.H}, !r.Empty()
}

func (c *rowControl) Semantics() ui.Semantics {
	semantics := c.Component.Semantics()
	switch c.kind {
	case controlReveal:
		semantics.Label = "Show " + c.job.Handle + " in the conversation"
		semantics.Description = c.job.Command
	case controlOutput:
		semantics.Label = "Show output of " + c.job.Handle
		semantics.Description = "Opens the live output of this background command"
	default:
		semantics.Label = terminateLabel + " " + c.job.Handle
		semantics.Description = "Stops only this background command"
		if c.job.Stopping {
			semantics.Label = "Stopping " + c.job.Handle
			semantics.Description = "Crude waits until the command has ended"
		}
	}
	return semantics
}

// JobAtRow resolves a painted job in the viewport without selecting another job.
func (s *Screen) JobAtRow(y int) (Job, bool) {
	i := (y - s.rowStart) / max(1, s.pitch)
	if y < s.rowStart || i >= len(s.statuses) || s.first+i >= len(s.rows) {
		return Job{}, false
	}
	return s.rows[s.first+i], true
}

func jobKey(job Job) string {
	return fmt.Sprintf("%q/%q/%q/%q/%d/%d", job.SessionID, job.OwnerID, job.TaskID, job.Handle, job.PID, job.StartedAt.UnixNano())
}
func (s *Screen) jobGutters(width int) ui.RowGutters {
	return ui.RowChecksBesideText.Gutters(s.tokens, width, &s.marks, false)
}

func (s *Screen) selectionHeader() ui.SelectionHeader {
	return ui.SelectionHeader{Marks: &s.marks, Total: len(s.rows), SelectAll: s.markAll, Tokens: s.tokens}
}

func (s *Screen) markAll() {
	group := s.jobGroup(-1)
	s.marks.SelectAll(len(group.Rows), group.Key)
}

// MenuAnchor locates the original job, not a later process with its handle.
func (s *Screen) MenuAnchor(job Job) ui.Rect {
	for i, current := range s.jobGroup(-1).Rows {
		if i >= s.first && i < s.first+len(s.statuses) && jobKey(job) == jobKey(current) {
			return ui.Rect{X: s.columns.statusX, Y: s.rowStart + (i-s.first)*max(1, s.pitch), W: 1, H: 1}
		}
	}
	return ui.Rect{}
}

func (s *Screen) jobGroup(index int) ui.RowGroup[Job] {
	rows := s.rows
	if index >= 0 {
		index += s.first
	}
	w := s.Bounds().W
	return ui.RowGroup[Job]{Marks: &s.marks, Rows: rows, Key: func(i int) string { return jobKey(rows[i]) }, Index: index, Width: w, Gutters: s.jobGutters(w), At: func(y int) int {
		if y < s.rowStart || y >= s.rowStart+len(s.statuses) {
			return -1
		}
		return s.first + y - s.rowStart
	}, Select: func(int) bool { return false }, Action: ActionRowMenu}
}

// ActionJobs resolves the original command identities, including start time.
func (s *Screen) ActionJobs(job Job) ([]Job, []ui.ContextMenuItem) {
	id := jobKey(job)
	g := s.jobGroup(-1)
	var jobs []Job
	for i, j := range g.Rows {
		if g.Key(i) == id || s.marks.Has(id) && s.marks.Has(g.Key(i)) {
			jobs = append(jobs, j)
		}
	}
	return jobs, s.marks.Menu(id, s.markAll)
}
