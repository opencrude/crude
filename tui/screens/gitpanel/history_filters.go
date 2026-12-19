package gitpanel

import (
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

// NewHistoryFilters builds the form dialog body for editing several History
// filters together.
func NewHistoryFilters(th *theme.Theme, model *ui.FormModel, canClear bool) *ui.FormDialog {
	return ui.NewFormDialog(th, ui.FormDialogSpec{
		ID: "gitpanel/history-filter-body", FormID: HistoryFilterFormID, BarID: historyFilterBarID, ErrorID: "gitpanel/history-filter-error",
		Model: model, Commit: ActionHistoryFiltersApply, Cancel: ActionHistoryFiltersClose, HideDescriptions: true,
		Buttons: []ui.ActionBarButton{
			{ID: "gitpanel/history-filter-apply", Label: "Apply", Action: ActionHistoryFiltersApply, Enabled: true, Variant: ui.VariantPrimary},
			{ID: "gitpanel/history-filter-clear", Label: "Clear filters", Action: ActionHistoryFiltersClear, Enabled: canClear, Variant: ui.VariantSecondary},
			{ID: "gitpanel/history-filter-cancel", Label: "Cancel", Action: ActionHistoryFiltersClose, Enabled: true, Variant: ui.VariantSecondary},
		},
	})
}
