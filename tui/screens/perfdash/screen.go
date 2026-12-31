package perfdash

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID    ui.ComponentID = "perfdash"
	TabsID      ui.ComponentID = "perfdash/tabs"
	BodyID      ui.ComponentID = "perfdash/body"
	ScrollbarID ui.ComponentID = "perfdash/scrollbar"
	WindowID    ui.ComponentID = "perfdash/window"
	PauseID     ui.ComponentID = "perfdash/pause"
	SaveID      ui.ComponentID = "perfdash/save"
)

// Actions. ActionRefresh and ActionSave bubble to the viewmodel.
const (
	// ActionMute prefixes the stable kind of the finding to mute or unmute.
	ActionMute    = "perfdash.mute/"
	ActionSection = "perfdash.section"
	ActionWindow  = "perfdash.window"
	ActionPause   = "perfdash.pause"
	// ActionSave asks the owner to save a report file. Its payload is the
	// displayed perfdata.Data; the owner adds the saved history.
	ActionSave = "perfdash.save"
	// ActionRefresh asks the owner to fetch fresh snapshots now.
	ActionRefresh = "perfdash.refresh"
)

// windows are the selectable history spans in seconds.
var windows = []int{60, 120, 300}

type Screen struct {
	ui.Base
	tokens    *ui.TokenSet
	tabs      *ui.Tabs
	body      *body
	scrollbar *ui.ScrollbarControl
	window    *ui.Button
	pause     *ui.Button
	save      *ui.Button

	section         string
	windowIndex     int
	paused          bool
	data            Data
	hasData         bool
	findings        []perfdata.Finding
	dockHeaderInset int
	buttonsOnStrip  bool
	mutedUntil      func(string) time.Time
	focused         func() ui.ComponentID
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, section: SectionOverview, windowIndex: 1}
	s.tabs = ui.NewTabs(TabsID, tokens)
	s.tabs.SetChrome(ui.TabsShell)
	s.tabs.SetRuleFullBleed(true)
	s.syncTabs()
	s.body = newBody(s)
	s.scrollbar = ui.NewScrollbarControl(ScrollbarID, s.body.scroll, tokens)
	s.scrollbar.SetSurfaceBackground(ui.ColorBg)
	s.window = s.newButton(WindowID, "", ActionWindow)
	s.pause = s.newButton(PauseID, "Pause", ActionPause)
	s.save = s.newButton(SaveID, saveLabel, ActionSave)
	s.syncButtons()
	return s
}

const saveLabel = "Save report"

func (s *Screen) newButton(id ui.ComponentID, label, action string) *ui.Button {
	button := ui.NewButton(id, label, action)
	button.SetTokens(s.tokens)
	button.SetVariant(ui.VariantSecondary)
	button.SetSurfaceBackground(s.tokens.Color(ui.ColorBg))
	return button
}

func (s *Screen) syncTabs() {
	items := make([]ui.TabItem, 0, len(sectionLabels))
	for _, section := range sectionLabels {
		label, icon, ink := section.label, "", cell.Color{}
		if section.id == SectionOverview && len(s.findings) > 0 {
			sev, _ := Verdict(s.findings)
			switch sev {
			case SeverityCrit:
				icon, ink = ui.WarningIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorError)
			case SeverityUnknown:
				if s.tokens.NerdFont() {
					icon, ink = ui.PerformanceIcon.Nerd, s.tokens.Color(ui.ColorMuted)
				} else {
					label += " · measuring"
				}
			default:
				icon, ink = ui.WarningIcon.ForFont(s.tokens.NerdFont()), s.tokens.Color(ui.ColorWarning)
			}
		}
		if section.id == SectionEvents && s.hasData {
			if n := len(s.data.events()); n > 0 {
				label = fmt.Sprintf("%s %d", label, n)
			}
		}
		items = append(items, ui.TabItem{ID: section.id, Label: label, Icon: icon, IconColor: ink})
	}
	s.tabs.SetItems(items, s.section)
}

func (s *Screen) syncButtons() {
	if minutes := windows[s.windowIndex] / 60; minutes == 1 {
		s.window.SetLabel("Last minute")
	} else {
		s.window.SetLabel(fmt.Sprintf("Last %d minutes", minutes))
	}
	if s.paused {
		s.pause.SetLabel("Resume")
	} else {
		s.pause.SetLabel("Pause")
	}
}

// SetData installs a refresh. A paused dashboard keeps its frozen data.
func (s *Screen) SetData(d Data) {
	if s.paused {
		return
	}
	s.data, s.hasData = d, true
	s.findings = Diagnose(d)
	s.syncTabs()
	s.body.rebuild()
}

// Paused reports whether refreshes are suspended.
func (s *Screen) Paused() bool { return s.paused }

// Query is the snapshot window and resolution the current layout can show.
func (s *Screen) Query() metrics.Query {
	return metrics.Query{Seconds: windows[s.windowIndex], Points: min(windows[s.windowIndex], s.body.chartPoints())}
}

// Section is the active tab.
func (s *Screen) Section() string { return s.section }

// Findings returns the current diagnosis, worst first.
func (s *Screen) Findings() []perfdata.Finding { return s.findings }

// SetSection activates a tab.
func (s *Screen) SetSection(section string) {
	for _, known := range sectionLabels {
		if known.id == section {
			s.section = section
			s.body.scroll.ScrollTo(0)
			s.syncTabs()
			s.body.rebuild()
			return
		}
	}
}

func (s *Screen) SetDockHeaderInset(width int) { s.dockHeaderInset = max(0, width) }

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.tabs.SetTokens(tokens)
	s.scrollbar.SetTokens(tokens)
	s.syncTabs()
	for i := range s.body.blocks {
		if btn := s.body.blocks[i].button; btn != nil {
			btn.SetTokens(tokens)
			btn.SetSurfaceBackground(tokens.Color(ui.ColorBg))
		}
	}
	for _, button := range []*ui.Button{s.window, s.pause, s.save} {
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th != nil {
		s.SetTokens(ui.NewTokenSet(th))
	}
}

func (s *Screen) PreferredFocus() ui.ComponentID { return BodyID }

func (s *Screen) Children() []ui.Component {
	kids := []ui.Component{s.tabs, s.body, s.scrollbar}
	if s.window.Bounds().W > 0 {
		kids = append(kids, s.window, s.pause, s.save)
	}
	return kids
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	width, height := max(0, r.W), max(0, r.H)
	s.tabs.SetRuleBleed(ctx.DockRule(width))
	stripW := max(0, width-s.dockHeaderInset)
	s.tabs.Layout(ctx, ui.Rect{X: 0, Y: 0, W: stripW, H: min(ui.StripHeight, height)})
	// Buttons sit after the tab labels when they fit, else on their own row.
	buttons := []*ui.Button{s.window, s.pause, s.save}
	if ctx.Phone() {
		for _, button := range buttons {
			button.Layout(ctx, ui.Rect{})
		}
		s.layoutPhone(ctx, width, height)
		return
	}
	buttonsW := len(buttons) - 1
	for _, button := range buttons {
		buttonsW += button.Measure(ctx, ui.Loose(width, 1)).W
	}
	top := min(ui.StripHeight, height)
	labelsEnd := s.tabs.LabelRowEnd()
	s.buttonsOnStrip = labelsEnd+2+buttonsW <= stripW
	bx, by := stripW-buttonsW, 0
	if !s.buttonsOnStrip {
		bx, by = 0, top
		if height-top < 4 || buttonsW > width {
			bx = -1 // too small: the keyboard shortcuts remain
		} else if top++; height-top >= 10 {
			top++ // a blank row before the values
		}
	}
	for _, button := range buttons {
		w := button.Measure(ctx, ui.Loose(width, 1)).W
		if bx < 0 {
			button.Layout(ctx, ui.Rect{})
			continue
		}
		button.Layout(ctx, ui.Rect{X: bx, Y: by, W: w, H: 1})
		bx += w + 1
	}
	bodyH := max(0, height-top)
	area := ui.Rect{Y: top, W: width, H: bodyH}
	// When the grid changes, measure the full row before deciding on a track.
	// Do not reflow twice on every frame of a scrolling dashboard.
	if old := s.body.Bounds(); old.W+s.scrollbar.Bounds().W != width || old.H != bodyH {
		s.body.Layout(ctx, area)
	}
	s.body.Layout(ctx, s.scrollbar.LayoutRight(ctx, area, 0))
}

// SetAlertState connects the shell's temporary mutes and the current focus owner.
func (s *Screen) SetAlertState(until func(string) time.Time, focused func() ui.ComponentID) {
	s.mutedUntil, s.focused = until, focused
}

// RefreshAlerts updates the controls without changing measurements or pause state.
func (s *Screen) RefreshAlerts() { s.body.rebuild() }

func (s *Screen) alertLabel(kind string) (string, time.Time) {
	if s.mutedUntil != nil {
		if until := s.mutedUntil(kind); !until.IsZero() {
			return "Unmute", until
		}
	}
	return "Mute for 1 hour", time.Time{}
}

// PhoneMenu implements ui.PhoneMenu.
func (s *Screen) PhoneMenu() []ui.ActionBarButton {
	next := windows[(s.windowIndex+1)%len(windows)] / 60
	span := fmt.Sprintf("Show the last %d minutes", next)
	if next == 1 {
		span = "Show the last minute"
	}
	commands := []ui.ActionBarButton{
		{Label: span, Action: ActionWindow, Enabled: true},
		{Label: s.pause.Label(), Action: ActionPause, Enabled: true},
		{Label: saveLabel, Action: ActionSave, Enabled: true},
	}
	for _, f := range s.findings {
		if label, until := s.alertLabel(f.Kind); f.Kind != "" && (f.Severity == SeverityCrit || !until.IsZero()) {
			commands = append(commands, ui.ActionBarButton{Label: label + ": " + f.Title, Action: ActionMute + f.Kind, Enabled: true})
		}
	}
	return commands
}

// layoutPhone gives the page the rows below the tabs. The dashboard's
// commands are in the app bar's menu.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, width, height int) {
	s.buttonsOnStrip = false
	top := min(height, ui.StripHeight+1)
	area := ui.Rect{Y: top, W: width, H: max(0, height-top)}
	s.body.Layout(ctx, area)
	bar := ui.Rect{}
	if s.scrollbar.NeededForViewport(area.H) {
		bar = ui.Rect{X: width - 1, Y: top, W: 1, H: area.H}
	}
	s.scrollbar.Layout(ctx, bar)
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	ui.FillRect(buf, ox, oy, s.Bounds(), cell.BlankCell(s.tokens.Color(ui.ColorBg)))
}

func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch {
	case evt.Key.Code == tea.KeyTab:
		id := ui.ComponentID(BodyID)
		if s.focused != nil {
			current := s.focused()
			next := current == BodyID
			for i := range s.body.blocks {
				if evt.Key.Mod.Contains(tea.ModShift) {
					i = len(s.body.blocks) - i - 1
				}
				blk := &s.body.blocks[i]
				if blk.button == nil {
					continue
				}
				if next {
					s.body.scroll.EnsureVisible(blk.y)
					s.body.scroll.EnsureVisible(blk.y + blk.h - 1)
					id = blk.button.ID()
					break
				}
				next = blk.button.ID() == current
			}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout, Action: &ui.Action{ID: "ui.focus", Payload: id}}
	case evt.Key.Text == "p":
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: ActionPause})
	case evt.Key.Text == "w":
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: ActionWindow})
	case evt.Key.Text == "s":
		return s.HandleAction(ui.EventContext{}, ui.Action{ID: ActionSave})
	case evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight:
		delta := 1
		if evt.Key.Code == tea.KeyLeft {
			delta = -1
		}
		for i, section := range sectionLabels {
			if section.id == s.section {
				next := sectionLabels[(i+delta+len(sectionLabels))%len(sectionLabels)].id
				return s.HandleAction(ui.EventContext{}, ui.Action{ID: ActionSection, Payload: next})
			}
		}
	}
	return ui.EventResult{}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "tabs.activate", ActionSection:
		section, _ := action.Payload.(string)
		if section == "cards" {
			return ui.EventResult{Handled: true}
		}
		s.SetSection(section)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "tabs.enter":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: BodyID}}
	case ActionWindow:
		s.windowIndex = (s.windowIndex + 1) % len(windows)
		s.syncButtons()
		if s.paused {
			s.paused = false
			s.syncButtons()
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionRefresh}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case ActionPause:
		s.paused = !s.paused
		s.syncButtons()
		result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
		if !s.paused {
			result.Action = &ui.Action{ID: ActionRefresh}
		}
		return result
	case ActionSave:
		var data *perfdata.Data
		if s.hasData {
			d := perfdata.Data(s.data)
			data = &d
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionSave, Payload: data}}
	}
	return ui.EventResult{Action: &action}
}

// statusLine is the verdict row's right-aligned freshness note.
func (s *Screen) statusLine() string {
	if s.paused {
		return "Paused at " + s.data.Fetched.Format("15:04:05")
	}
	return "" // the button says which time the page covers
}

// Report renders the live diagnosis and measurements as the shareable
// Markdown report, without the saved history that Save report adds.
func (s *Screen) Report() string {
	if !s.hasData {
		return "Crude performance: no measurements yet."
	}
	var b strings.Builder
	d := perfdata.Data(s.data)
	_ = perfdata.WriteReport(&b, perfdata.Report{Created: d.Fetched, Host: perfdata.CurrentHost(nil), Live: &d})
	return b.String()
}

// ClearHover drops a stale hover readout.
func (s *Screen) ClearHover() bool { return s.body.clearHover() }
