// Package operationissue renders actionable operational failures without
// replacing the underlying launcher, editor, or saved conversation.
package operationissue

import (
	"strings"

	tea "charm.land/bubbletea/v2"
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
	issue   statuscenter.OperationIssue
	reader  *ui.TextReader
	actions *ui.ActionBar
}

// New builds the screen for one operation issue with its repair label.
func New(th *theme.Theme, issue statuscenter.OperationIssue, repairLabel string) *Screen {
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), issue: issue}
	s.reader = ui.NewTextReader("operation-issue/detail", tokens)
	var parts []string
	for _, part := range []string{issue.Summary, issue.Guidance, issue.Detail} {
		if strings.TrimSpace(part) != "" {
			parts = append(parts, part)
		}
	}
	if issue.Path != "" {
		parts = append(parts, "Location: "+issue.Path)
	}
	s.reader.TextArea().SetValue(strings.Join(parts, "\n\n"))
	s.reader.TextArea().SetCursorFlat(0)
	// A repair button appears only when there is a real next step.
	var buttons []ui.ActionBarButton
	if repairLabel != "" {
		buttons = append(buttons, ui.ActionBarButton{Label: repairLabel, Action: "repair", Enabled: true, Variant: ui.VariantPrimary})
	}
	buttons = append(buttons, ui.ActionBarButton{Label: "Close", Action: "close", Enabled: true, Variant: ui.VariantSecondary})
	s.actions = ui.NewActionBar(ActionsID, tokens, buttons...)
	s.actions.SetCancelAction("close")
	s.actions.FocusLast()
	return s
}

// Issue returns the operation issue that the screen shows.
func (s *Screen) Issue() statuscenter.OperationIssue { return s.issue }

// PreferredHeight keeps ordinary failures compact; long evidence remains
// complete in the retained scrollable detail area on constrained terminals.
func (s *Screen) PreferredHeight(contentWidth int) int {
	if s.reader.TextArea().Value() == "" {
		return 4
	}
	return 4 + s.reader.TextArea().VisualLineCount(max(1, contentWidth))
}

// Children leaves out an empty message body.
func (s *Screen) Children() []ui.Component {
	if s.reader.TextArea().Value() == "" {
		return []ui.Component{s.actions}
	}
	return []ui.Component{s.reader, s.actions}
}
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if s.reader.TextArea().Value() != "" {
		s.reader.Layout(ctx, ui.Rect{W: r.W, H: max(0, r.H-2)})
	}
	s.actions.Layout(ctx, ui.Rect{Y: max(0, r.H-1), W: r.W, H: min(1, r.H)})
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
	if action.ID == "repair" || action.ID == "close" {
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: action.ID} }}
	}
	return ui.EventResult{}
}
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: s.issue.Title}
}
