package gitpanel

import (
	"crude/tui/theme"
	"crude/tui/ui"
)

// History filter controls and form actions.
const (
	HistoryFilterFormID ui.ComponentID = "gitpanel/history-filter-form"
	historyFilterBarID  ui.ComponentID = "gitpanel/history-filter-actions"
	HistoryBranchID     ui.ComponentID = "gitpanel/history-branch"
	HistoryPullID       ui.ComponentID = "gitpanel/history-pull"
	HistoryAuthorID     ui.ComponentID = "gitpanel/history-author"
	HistoryDateID       ui.ComponentID = "gitpanel/history-date"
	HistoryPathID       ui.ComponentID = "gitpanel/history-path"

	ActionHistoryFiltersApply = "gitpanel.history-filters.apply"
	ActionHistoryFiltersClear = "gitpanel.history-filters.clear"
	ActionHistoryFiltersClose = "gitpanel.history-filters.close"
	// The fields beside the search open the menu of one filter each.
	ActionHistoryBranch = "gitpanel.history-branch"
	ActionHistoryPull   = "gitpanel.history-pull"
	ActionHistoryAuthor = "gitpanel.history-author"
	ActionHistoryDate   = "gitpanel.history-date"
	ActionHistoryPath   = "gitpanel.history-path"

	// clearFiltersRow is the way out of a log without commits.
	clearFiltersRow = "clear-filters"
	// historyChoiceWidth keeps one long value from hiding the other fields.
	historyChoiceWidth = 34
	minHistorySearch   = 24
)

// HistoryChoices are the values of the filters beside the search. An empty
// one filters nothing.
type HistoryChoices struct{ Branch, Pull, Author, Date, Path string }

func (panel *Panel) newHistoryChoices() {
	for _, field := range []struct {
		id            ui.ComponentID
		label, action string
	}{
		{HistoryBranchID, "Branch", ActionHistoryBranch},
		{HistoryPullID, "Pull", ActionHistoryPull},
		{HistoryAuthorID, "Author", ActionHistoryAuthor},
		{HistoryDateID, "Date", ActionHistoryDate},
		{HistoryPathID, "Path", ActionHistoryPath},
	} {
		button := ui.NewButton(field.id, field.label, field.action)
		button.SetChoice("")
		panel.logChoices = append(panel.logChoices, button)
	}
}

// SetHistoryChoices shows what each filter beside the search lets through.
func (panel *Panel) SetHistoryChoices(values HistoryChoices) {
	for i, value := range []string{values.Branch, values.Pull, values.Author, values.Date, values.Path} {
		panel.logChoices[i].SetChoice(value)
	}
}

// historyFilterRow is the search and its filters, in focus order.
func (panel *Panel) historyFilterRow() []ui.Component {
	row := []ui.Component{panel.logSearch}
	row = append(row, panel.logFilters)
	for _, choice := range panel.logChoices {
		row = append(row, choice)
	}
	return row
}

// historyFiltersWidth is what the search and all its filters need in one row.
func (panel *Panel) historyFiltersWidth(ctx ui.LayoutContext) int {
	need := minHistorySearch + panel.allFiltersWidth(ctx) + 6
	for _, choice := range panel.logChoices {
		need += choice.Measure(ctx, ui.Loose(historyChoiceWidth, 1)).W
	}
	return need
}

// allFiltersWidth leaves room for the count without moving the fields.
func (panel *Panel) allFiltersWidth(ctx ui.LayoutContext) int {
	own, icon := panel.logFilters.Measure(ctx, ui.Loose(historyChoiceWidth, 1)).W, ui.BareButtonWidth("Y 8")
	if own > icon {
		own++ // words in brackets have no margin of their own
	}
	return max(icon, own)
}

// layoutHistoryFilters places the search, the button of all filters and the
// filters that fit in row. It returns the columns that they use. The search
// takes the columns that are left, up to widest.
func (panel *Panel) layoutHistoryFilters(ctx ui.LayoutContext, row ui.Rect, widest int) int {
	if row.Empty() {
		return 0
	}
	own := panel.logFilters.Measure(ctx, ui.Loose(row.W, 1)).W
	all := panel.allFiltersWidth(ctx)
	search := row.W - all - 1
	if search < 15 {
		panel.logSearch.Layout(ctx, row)
		return row.W
	}
	var widths []int
	for _, choice := range panel.logChoices {
		w := choice.Measure(ctx, ui.Loose(historyChoiceWidth, 1)).W
		if search-w-1 < minHistorySearch {
			break
		}
		search -= w
		widths = append(widths, w)
	}
	if len(widths) > 0 {
		search--
	}
	search = min(search, widest)
	panel.logSearch.Layout(ctx, ui.Rect{X: row.X, Y: row.Y, W: search, H: 1})
	x := row.X + search + 1
	panel.logFilters.Layout(ctx, ui.Rect{X: x, Y: row.Y, W: own, H: 1})
	x += all
	for i, w := range widths {
		panel.logChoices[i].Layout(ctx, ui.Rect{X: x, Y: row.Y, W: w, H: 1})
		x += w
	}
	return x - row.X
}

// NewHistoryFilters builds the form dialog body for editing several History
// filters together.
func NewHistoryFilters(th *theme.Theme, model *ui.FormModel, canClear bool) *ui.FormDialog {
	return ui.NewFormDialog(th, ui.FormDialogSpec{
		ID: "gitpanel/history-filter-body", FormID: HistoryFilterFormID, BarID: historyFilterBarID, ErrorID: "gitpanel/history-filter-error",
		Title: "History filters", Model: model, Commit: ActionHistoryFiltersApply, Cancel: ActionHistoryFiltersClose, HideDescriptions: true,
		Buttons: []ui.ActionBarButton{
			{ID: "gitpanel/history-filter-apply", Label: "Apply", Action: ActionHistoryFiltersApply, Enabled: true, Variant: ui.VariantPrimary},
			{ID: "gitpanel/history-filter-clear", Label: "Clear filters", Action: ActionHistoryFiltersClear, Enabled: canClear, Variant: ui.VariantSecondary},
			{ID: "gitpanel/history-filter-cancel", Label: "Cancel", Action: ActionHistoryFiltersClose, Enabled: true, Variant: ui.VariantSecondary},
		},
	})
}
