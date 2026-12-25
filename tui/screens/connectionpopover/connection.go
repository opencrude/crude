// Package connectionpopover renders the shell-to-core link's live details.
package connectionpopover

import (
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

const ScreenID ui.ComponentID = "connection-health/body"
const DetailID ui.ComponentID = "connection-health/detail"
const ActionsID ui.ComponentID = "connection-health/actions"

// UpdateID is the update button at the bottom left. It checks for, installs
// or restarts into a Crude update, as the core's update state allows.
const UpdateID ui.ComponentID = "connection-health/update"

// ActionRunOn lets the person choose where a browser runs Crude.
const ActionRunOn = "run-on"

// ActionReportBug opens Report a bug. The popover closes when the pointer
// leaves it or on Esc, so it needs no Close button.
const ActionReportBug = "report-bug"

type Projection struct {
	Connection string
	State      string
	StateRole  ui.SemanticColor
	Detail     string // transport, timings, builds and guidance after State
	// UpdateLabel names the update button; empty hides it. UpdateAction is
	// the coreprotocol update method that the button runs.
	UpdateLabel   string
	UpdateAction  string
	UpdateEnabled bool
	// RunOn names the choice of where a browser runs Crude; empty hides it.
	RunOn string
	// UpdateHint is shown opposite the actions when no update button is needed.
	UpdateHint string
}

type ActionMsg struct {
	Screen *Screen
	Action string
}

type Screen struct {
	ui.Base
	projection Projection
	detail     *detailArea
	actions    *ui.ActionBar
	nerd       bool
}

func New(th *theme.Theme, p Projection) *Screen {
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID)}
	s.detail = &detailArea{TextArea: ui.NewTextArea(DetailID, tokens, true), owner: s}
	s.detail.SetReadOnly(true)
	s.detail.SetLinks(true)
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.actions.SetWrap(true)
	s.nerd = tokens.NerdFont()
	s.setButtons(Projection{})
	s.actions.SetShowRule(true)
	s.actions.SetSurfaceBackground(ui.ColorPopupBg)
	s.actions.SetCancelAction("close")
	s.SetProjection(p)
	s.SetTokens(tokens)
	return s
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.detail.SetTokens(tokens)
	s.actions.SetTokens(tokens)
	if nerd := tokens.NerdFont(); nerd != s.nerd {
		s.nerd = nerd
		s.setButtons(s.projection)
	}
}

// setButtons places the update step, when there is one, at the left, and
// Connections and Report a bug at the right.
func (s *Screen) setButtons(p Projection) {
	buttons := make([]ui.ActionBarButton, 0, 3)
	leading := 0
	if p.UpdateLabel != "" {
		buttons = append(buttons, ui.ActionBarButton{ID: UpdateID, Label: p.UpdateLabel, Action: p.UpdateAction, Enabled: p.UpdateEnabled, Variant: ui.VariantPrimary})
		leading = 1
	}
	if p.RunOn != "" {
		buttons = append(buttons, ui.ActionBarButton{Label: "Run on: " + p.RunOn, Action: ActionRunOn, Enabled: true, Variant: ui.VariantSecondary})
	}
	buttons = append(buttons,
		ui.ActionBarButton{Label: "Connections", Action: "connections", Enabled: true, Variant: ui.VariantSecondary},
		ui.ActionBarButton{Label: ui.BugIcon.Prefix(s.nerd, "Report a bug"), Action: ActionReportBug, Enabled: true, Variant: ui.VariantSecondary})
	s.actions.SetButtons(buttons...)
	s.actions.SetLeadingCount(leading)
}

// HasActiveSelection reports whether the reader still owns a selected range.
func (s *Screen) HasActiveSelection() bool { return s.detail.HasActiveSelection() }

func (s *Screen) SetProjection(p Projection) bool {
	if s.projection == p {
		return false
	}
	if p.UpdateLabel != s.projection.UpdateLabel || p.UpdateAction != s.projection.UpdateAction || p.UpdateEnabled != s.projection.UpdateEnabled || p.RunOn != s.projection.RunOn {
		s.setButtons(p)
	}
	s.actions.SetHint(p.UpdateHint)
	s.setDetail(p)
	s.projection = p
	return true
}

// setDetail keeps the status in the same readable, copyable text as the
// other facts. Only the State value has semantic ink.
func (s *Screen) setDetail(p Projection) {
	old := s.projection
	if p.Connection == old.Connection && p.State == old.State && p.StateRole == old.StateRole && p.Detail == old.Detail {
		return
	}
	prefix := "Connection   " + p.Connection + "\nState        "
	text := prefix + p.State + "\n" + p.Detail
	if s.detail.Value() != text {
		cursor, scroll := s.detail.CursorFlat(), s.detail.ScrollOffset()
		s.detail.SetValue(text)
		s.detail.SetCursorFlat(cursor)
		s.detail.SetScrollOffset(scroll)
	}
	start, count := utf8.RuneCountInString(prefix), utf8.RuneCountInString(p.State)
	colors := make(map[int]ui.SemanticColor, count)
	for i := range count {
		colors[start+i] = p.StateRole
	}
	s.detail.SetRuneColors(colors)
}

// PreferredSize includes the shared frame's six horizontal chrome columns and
// two border rows. Long evidence stays in the native scrollable reader. The
// card is as wide as its buttons need: a release build also has the update
// button, and a browser the choice of where Crude runs.
func (s *Screen) PreferredSize(maxW, maxH int) ui.Size {
	w := max(0, min(maxW, max(58, s.actions.OneRowWidth()+6)))
	bodyW := max(1, w-6)
	rows := len(rendering.WrapText(s.detail.Value(), bodyW))
	// Two borders and one gap between the reader and the action bar.
	height := rows + 3 + s.actions.PreferredHeightAtWidth(bodyW)
	return ui.Size{W: w, H: max(0, min(maxH, height))}
}

// Measure fits the details and the actions at the width of cs, for a phone
// sheet that is as tall as its content.
func (s *Screen) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	rows := len(rendering.WrapText(s.detail.Value(), max(1, cs.MaxW)))
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: rows + 1 + s.actions.HeightAt(ctx, cs.MaxW, cs.MaxH)})
}

func (s *Screen) Children() []ui.Component {
	return []ui.Component{s.detail, s.actions}
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	barH := min(r.H, s.actions.Measure(ctx, ui.Constraints{MaxW: r.W, MaxH: r.H}).H)
	bodyH := max(0, r.H-barH)
	s.detail.Layout(ctx, ui.Rect{W: r.W, H: max(0, bodyH-1)})
	s.actions.Layout(ctx, ui.Rect{Y: bodyH, W: r.W, H: barH})
}

func (s *Screen) focusActions(backward bool) ui.EventResult {
	if backward {
		s.actions.FocusLast()
	} else {
		s.actions.FocusFirst()
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: ActionsID}}
}

func (s *Screen) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() {
		if e.Key.Code == tea.KeyEsc {
			return s.HandleAction(ctx, ui.Action{ID: "close"})
		}
		if e.Key.Code == tea.KeyTab {
			return s.focusActions(e.Key.Mod.Contains(tea.ModShift))
		}
		return s.actions.Handle(ctx, e)
	}
	return ui.EventResult{}
}

func (s *Screen) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	switch a.ID {
	case "close", "connections", ActionReportBug, ActionRunOn:
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: a.ID} }}
	case s.projection.UpdateAction:
		if a.ID == "" || !s.projection.UpdateEnabled {
			return ui.EventResult{Handled: true}
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: a.ID} }}
	case "actionbar.exit.backward", "actionbar.exit.forward":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: DetailID}}
	}
	return ui.EventResult{}
}

type detailArea struct {
	*ui.TextArea
	owner *Screen
}

// Tab from the reader enters the same action bar as pointer input.
func (d *detailArea) Handle(ctx ui.EventContext, e ui.Event) ui.EventResult {
	if e.IsKey() && e.Key.Code == tea.KeyTab && d.owner != nil {
		return d.owner.focusActions(e.Key.Mod.Contains(tea.ModShift))
	}
	return d.TextArea.Handle(ctx, e)
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Connection to core", Description: s.projection.State}
}
