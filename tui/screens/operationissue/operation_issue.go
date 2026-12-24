// Package operationissue renders actionable operational failures without
// replacing the underlying launcher, editor, or saved conversation.
package operationissue

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

const ScreenID ui.ComponentID = "operation-issue/body"
const ActionsID ui.ComponentID = "operation-issue/actions"

// DetailID identifies the focusable text inside the reader.
const DetailID ui.ComponentID = "operation-issue/detail/text"

type ActionMsg struct {
	Screen *Screen
	Action string
}

type Screen struct {
	ui.Base
	issue       statuscenter.OperationIssue
	reader      *ui.TextReader
	actions     *ui.ActionBar
	repairLabel string
	paths       *rendering.ProjectPaths
	showDetails bool
}

// New builds the screen for one operation issue with its repair label.
func New(th *theme.Theme, issue statuscenter.OperationIssue, repairLabel string, paths *rendering.ProjectPaths) *Screen {
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), issue: issue, repairLabel: repairLabel, paths: paths}
	s.reader = ui.NewTextReader("operation-issue/detail", tokens)
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.actions.SetCancelAction("close")
	s.actions.SetWrap(true)
	s.updateReader()
	s.updateActions()
	s.actions.FocusLast()
	return s
}

func (s *Screen) updateReader() {
	issue := s.issue
	var parts []string
	for _, part := range []string{issue.Summary, issue.Guidance} {
		if strings.TrimSpace(part) != "" {
			parts = append(parts, part)
		}
	}
	if issue.Path != "" {
		parts = append(parts, "Location: "+issue.Path)
	}
	if s.showDetails {
		parts = append(parts, issue.Detail)
	} else if len(parts) == 0 && strings.TrimSpace(issue.Detail) != "" {
		parts = append(parts, "Select Details to see the error.")
	}
	s.reader.TextArea().SetLinkedValue(strings.Join(parts, "\n\n"), s.paths)
	s.reader.TextArea().SetCursorFlat(0)
}

func (s *Screen) updateActions() {
	// A repair button appears only when there is a real next step.
	var buttons []ui.ActionBarButton
	if strings.TrimSpace(s.issue.Detail) != "" {
		label := "Details"
		if s.showDetails {
			label = "Hide details"
		}
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(ActionsID, "details"), Label: label, Action: "details", Enabled: true, Variant: ui.VariantSecondary})
	}
	if s.repairLabel != "" {
		buttons = append(buttons, ui.ActionBarButton{Label: s.repairLabel, Action: "repair", Enabled: true, Variant: ui.VariantPrimary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: "Close", Action: "close", Enabled: true, Variant: ui.VariantSecondary})
	s.actions.SetButtons(buttons...)
}

// Issue returns the operation issue that the screen shows.
func (s *Screen) Issue() statuscenter.OperationIssue { return s.issue }

// PreferredHeight keeps ordinary failures compact; long evidence remains
// complete in the retained scrollable detail area on constrained terminals.
func (s *Screen) PreferredHeight(contentWidth int) int {
	chrome := 3 + s.actions.PreferredHeightAtWidth(contentWidth)
	if s.reader.TextArea().Value() == "" {
		return chrome
	}
	return chrome + s.reader.TextArea().VisualLineCount(max(1, contentWidth))
}

// Children leaves out an empty message body.
func (s *Screen) Children() []ui.Component {
	if s.reader.TextArea().Value() == "" && strings.TrimSpace(s.issue.Detail) == "" {
		return []ui.Component{s.actions}
	}
	return []ui.Component{s.reader, s.actions}
}
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	actionsH := min(r.H, s.actions.PreferredHeightAtWidth(r.W))
	if s.reader.TextArea().Value() != "" {
		s.reader.Layout(ctx, ui.Rect{W: r.W, H: max(0, r.H-actionsH-1)})
	} else {
		s.reader.Layout(ctx, ui.Rect{})
	}
	s.actions.Layout(ctx, ui.Rect{Y: r.H - actionsH, W: r.W, H: actionsH})
}
func (s *Screen) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() {
		if event.Key.Code == tea.KeyEsc {
			return s.HandleAction(ctx, ui.Action{ID: "close"})
		}
		return s.actions.Handle(ctx, event)
	}
	return ui.EventResult{}
}
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID == "details" && strings.TrimSpace(s.issue.Detail) != "" {
		s.showDetails = !s.showDetails
		s.updateReader()
		s.updateActions()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	if action.ID == "repair" || action.ID == "close" {
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: action.ID} }}
	}
	return ui.EventResult{}
}
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: s.issue.Title}
}
