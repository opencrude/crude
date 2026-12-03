package gitpanel

import (
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// History filter controls and form actions.
const (
	HistoryFilterFormID ui.ComponentID = "gitpanel/history-filter-form"
	historyFilterBarID  ui.ComponentID = "gitpanel/history-filter-actions"

	ActionHistoryFiltersApply = "gitpanel.history-filters.apply"
	ActionHistoryFiltersClear = "gitpanel.history-filters.clear"
	ActionHistoryFiltersClose = "gitpanel.history-filters.close"
)

// HistoryFilters pairs the shared form and decision bar for a History query.
type HistoryFilters struct {
	ui.Base
	form  *ui.Form
	bar   *ui.ActionBar
	error *ui.Label
	focus func(ui.ComponentID) bool
}

// NewHistoryFilters builds a dialog body for editing several filters together.
func NewHistoryFilters(th *theme.Theme, model *ui.FormModel, canClear bool) *HistoryFilters {
	tokens := ui.NewTokenSet(th)
	form := ui.NewForm(HistoryFilterFormID, model, "", "", tokens)
	form.SetHideDescriptions(true)
	form.SetFillWidth(true)
	form.SetChordAction(ui.CommitChord, ActionHistoryFiltersApply)
	bar := ui.NewActionBar(historyFilterBarID, tokens)
	bar.SetAlignEnd(false)
	bar.SetShowRule(true)
	bar.SetCancelAction(ActionHistoryFiltersClose)
	bar.SetExitActions("form.enter.first", "form.enter.last")
	bar.SetButtons(
		ui.ActionBarButton{ID: "gitpanel/history-filter-apply", Label: "Apply", Action: ActionHistoryFiltersApply, Enabled: true, Variant: ui.VariantPrimary},
		ui.ActionBarButton{ID: "gitpanel/history-filter-clear", Label: "Clear filters", Action: ActionHistoryFiltersClear, Enabled: canClear, Variant: ui.VariantSecondary},
		ui.ActionBarButton{ID: "gitpanel/history-filter-cancel", Label: "Cancel", Action: ActionHistoryFiltersClose, Enabled: true, Variant: ui.VariantSecondary},
	)
	err := ui.NewLabel("gitpanel/history-filter-error", "", th)
	err.SetColorRole(ui.ColorError)
	return &HistoryFilters{Base: ui.NewBase("gitpanel/history-filter-body"), form: form, bar: bar, error: err}
}

// SetError keeps the draft open with the reason it cannot be applied.
func (d *HistoryFilters) SetError(message string) { d.error.SetText(message) }

// SetFocusHandler installs the dialog host's focus request.
func (d *HistoryFilters) SetFocusHandler(focus func(ui.ComponentID) bool) { d.focus = focus }

// Children returns the form, validation message and decision bar.
func (d *HistoryFilters) Children() []ui.Component {
	return []ui.Component{d.form, d.error, d.bar}
}

// Measure takes the space available inside the dialog.
func (d *HistoryFilters) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout keeps the action bar visible when the form must scroll.
func (d *HistoryFilters) Layout(ctx ui.LayoutContext, r ui.Rect) {
	d.SetBounds(r)
	footerH := min(2, r.H)
	formH := max(0, r.H-footerH-1)
	d.form.Layout(ctx, ui.Rect{W: r.W, H: formH})
	d.error.Layout(ctx, ui.Rect{Y: formH, W: r.W, H: min(1, r.H-footerH)})
	d.bar.Layout(ctx, ui.Rect{Y: r.H - footerH, W: r.W, H: footerH})
}

// Paint leaves the background to the frame and the content to the controls.
func (d *HistoryFilters) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

// HandleAction moves focus between the form and the decision bar.
func (d *HistoryFilters) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "form.cancel":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionHistoryFiltersClose}}
	case "form.exit.forward", "form.exit.backward":
		if d.focus != nil {
			d.focus(d.bar.ID())
		}
		if action.ID == "form.exit.backward" {
			d.bar.FocusLast()
		} else {
			d.bar.FocusFirst()
		}
	case "form.enter.first", "form.enter.last":
		if d.focus != nil {
			d.focus(d.form.ID())
		}
		if action.ID == "form.enter.last" {
			d.form.FocusLast()
		} else {
			d.form.FocusFirst()
		}
	default:
		return ui.EventResult{Action: &action}
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}
