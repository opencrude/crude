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

// textRows are the rows of text that large buttons leave.
const textRows = 5

// DetailID identifies the focusable text inside the reader.
const DetailID ui.ComponentID = "operation-issue/detail/text"

type ActionMsg struct {
	Screen *Screen
	Action string
}

type Screen struct {
	ui.Base
	issue       statuscenter.OperationIssue
	head        *ui.DialogHead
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
	s.head = ui.NewDialogHead("operation-issue/title", ui.ConfirmPromptWarning.Icon(tokens.NerdFont()), ui.ColorWarning, issue.Title, tokens)
	s.reader = ui.NewTextReader("operation-issue/detail", tokens)
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.actions.SetCancelAction("close")
	s.actions.SetWrap(true)
	s.actions.SetAlignEnd(true)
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

// Children leaves out an empty message body.
func (s *Screen) Children() []ui.Component {
	if s.reader.TextArea().Value() == "" && strings.TrimSpace(s.issue.Detail) == "" {
		return []ui.Component{s.head, s.actions}
	}
	return []ui.Component{s.head, s.reader, s.actions}
}

// actionRows gives a finger large buttons beside at least a few rows of text.
// Longer text scrolls.
func (s *Screen) actionRows(ctx ui.LayoutContext, width, room int) int {
	if !ctx.Touch {
		return s.actions.HeightAt(ctx, width, room)
	}
	return s.actions.TouchHeightBeside(width, min(textRows, s.reader.TextArea().VisualLineCount(max(1, width)))+1, room)
}

// Measure fits the message and its actions, for a phone sheet that is as tall
// as its content.
func (s *Screen) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := s.head.Measure(ctx, cs).H + s.actionRows(ctx, cs.MaxW, cs.MaxH) + 1
	if s.reader.TextArea().Value() != "" {
		h += s.reader.TextArea().VisualLineCount(max(1, cs.MaxW-s.head.Inset(ctx, cs.MaxW)))
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	actionsH := min(r.H, s.actionRows(ctx, r.W, r.H))
	head := min(s.head.Measure(ctx, ui.Loose(r.W, max(0, r.H-actionsH))).H, r.H)
	s.head.Layout(ctx, ui.Rect{W: r.W, H: head})
	if inset := s.head.Inset(ctx, r.W); s.reader.TextArea().Value() != "" {
		s.reader.Layout(ctx, ui.Rect{X: inset, Y: head, W: r.W - inset, H: max(0, r.H-head-actionsH-1)})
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
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: "details"} }}
	}
	if action.ID == "repair" || action.ID == "close" {
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Screen: s, Action: action.ID} }}
	}
	return ui.EventResult{}
}
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleDialog, Label: s.issue.Title}
}
