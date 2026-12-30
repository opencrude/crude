package settingspages

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

// ActionScope asks the shell to show Settings in another scope. The payload
// is the setting.Scope to show.
const ActionScope = "settings.scope"

// ScopeSwitch is the one Application/Workspace switch of Settings. It sits in
// the Settings sidebar under the search; every open Settings page shows the
// scope it selects.
type ScopeSwitch struct {
	ui.Base
	application        *scopeChoice
	workspace          *scopeChoice
	workspaceAvailable bool
	focused            bool // painted state; the parent paints before its children
	track              bool // one row: the switch paints both choices
	tokens             *ui.TokenSet
}

// NewScopeSwitch builds the switch. Sync sets its state.
func NewScopeSwitch(id ui.ComponentID, tokens *ui.TokenSet) *ScopeSwitch {
	s := &ScopeSwitch{Base: ui.NewBase(id), tokens: tokens}
	s.application = newScopeChoice(s, ui.NewID(id, "application"), "Application", setting.ScopeApplication, tokens)
	s.workspace = newScopeChoice(s, ui.NewID(id, "workspace"), "Workspace", setting.ScopeWorkspace, tokens)
	return s
}

// Sync shows scope as selected. Workspace is unavailable before a workspace
// is attached.
func (s *ScopeSwitch) Sync(scope setting.Scope, workspaceAvailable bool) {
	workspace := scope == setting.ScopeWorkspace
	s.application.SetChecked(!workspace)
	s.workspace.SetChecked(workspace)
	s.workspace.SetDisabled(!workspaceAvailable)
	s.workspaceAvailable = workspaceAvailable
}

// Scope reports the selected scope.
func (s *ScopeSwitch) Scope() setting.Scope {
	if s.workspace.Checked() {
		return setting.ScopeWorkspace
	}
	return setting.ScopeApplication
}

// SetTokens follows the shell theme.
func (s *ScopeSwitch) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.application.SetTokens(tokens)
	s.workspace.SetTokens(tokens)
}

// Measure is one row.
func (s *ScopeSwitch) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: 1})
}

// Layout places the two choices side by side. In a narrow sidebar, shorten
// Application to App and give Workspace enough cells to stay readable.
func (s *ScopeSwitch) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if r.W <= 0 || r.H <= 0 {
		s.application.Layout(ctx, ui.Rect{})
		s.workspace.Layout(ctx, ui.Rect{})
		return
	}
	s.track = !ctx.Touch || r.H < ui.PhoneTargetRows
	app, workspace := "Application", "Workspace"
	if ctx.Touch && r.H >= ui.PhoneTargetRows {
		// A finger gets two touch controls a column apart.
		left := (r.W - 1) / 2
		s.application.SetLabel(app)
		s.workspace.SetLabel(workspace)
		// A phone shows the switch on the page, not inside a search box.
		s.application.SetSurfaceBackground(ui.ColorBg)
		s.workspace.SetSurfaceBackground(ui.ColorBg)
		s.application.Layout(ctx, ui.Rect{W: left, H: r.H})
		s.workspace.Layout(ctx, ui.Rect{X: left + 1, W: max(0, r.W-left-1), H: r.H})
		return
	}
	// Equal halves, or the longer name takes what it needs of the shorter one.
	left := r.W / 2
	if need := rendering.VisibleWidth(app) + 2; left < need && r.W-need >= rendering.VisibleWidth(workspace)+2 {
		left = need
	} else if left < need {
		app = "App"
		left = max(min(5, r.W), min(left, r.W-rendering.VisibleWidth(workspace)-2))
	}
	s.application.SetLabel(app)
	s.workspace.SetLabel(workspace)
	s.application.Layout(ctx, ui.Rect{W: left, H: 1})
	s.workspace.Layout(ctx, ui.Rect{X: left, W: r.W - left, H: 1})
}

// Paint draws both choices as one track, as a form draws a few choices. Large
// controls for a finger paint themselves.
func (s *ScopeSwitch) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.focused = ctx.Focused
	r := s.Bounds()
	if !s.track || r.Empty() {
		return
	}
	selected := 0
	if s.workspace.Checked() {
		selected = 1
	}
	ui.PaintSegments(buf, ox+r.X, oy+r.Y, []string{s.application.Label(), s.workspace.Label()}, []int{s.application.Bounds().W, s.workspace.Bounds().W}, selected, ctx.Focused,
		func(i int) bool { return i == 1 && !s.workspaceAvailable }, s.tokens, s.tokens.Color(ui.ColorBg))
}

// Children are the two choices.
func (s *ScopeSwitch) Children() []ui.Component {
	return []ui.Component{s.application, s.workspace}
}

// Handle lets the arrows choose a scope; Enter and Space change it.
func (s *ScopeSwitch) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	var next setting.Scope
	switch evt.Key.Code {
	case tea.KeyLeft:
		next = setting.ScopeApplication
	case tea.KeyRight:
		next = setting.ScopeWorkspace
	case tea.KeyEnter, tea.KeySpace:
		next = setting.ScopeWorkspace
		if s.Scope() == setting.ScopeWorkspace {
			next = setting.ScopeApplication
		}
	default:
		return ui.EventResult{}
	}
	if next == setting.ScopeWorkspace && !s.workspaceAvailable {
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionScope, Payload: next}, Invalidate: ui.InvalidatePaint}
}

// Semantics names the switch and its value.
func (s *ScopeSwitch) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Settings scope", Value: string(s.Scope())}
}

// scopeChoice is one side of the switch. A click selects its scope; focus
// belongs to the switch, so the arrows keep working after a click. The
// selected side shows the switch's keyboard focus.
type scopeChoice struct {
	*ui.ToggleButton
	owner *ScopeSwitch
	scope setting.Scope
}

func newScopeChoice(owner *ScopeSwitch, id ui.ComponentID, label string, scope setting.Scope, tokens *ui.TokenSet) *scopeChoice {
	choice := &scopeChoice{ToggleButton: ui.NewToggleButton(id, label, ActionScope, tokens), owner: owner, scope: scope}
	choice.SetSwitchChrome(true)
	choice.SetSegment()
	// The unselected side shares the box fill of the search above it.
	choice.SetSurfaceBackground(ui.ColorSubPaneBg)
	return choice
}

func (c *scopeChoice) PointerFocusTarget() ui.ComponentID { return c.owner.ID() }

func (c *scopeChoice) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if c.owner.track {
		return
	}
	ctx.Focused = c.owner.focused && c.Checked()
	c.ToggleButton.Paint(buf, ox, oy, ctx)
}

func (c *scopeChoice) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	result := c.ToggleButton.Handle(ctx, evt)
	if result.Action != nil {
		result.Action.Payload = c.scope
	}
	return result
}

func (c *scopeChoice) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := c.ToggleButton.HandleControl(ctx, op)
	if result.Action != nil {
		result.Action.Payload = c.scope
	}
	return result, err
}
