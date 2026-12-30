package viewmodel

import (
	"errors"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/usertext"
)

const gitLogFiltersOverlay ui.OverlayID = "git-history-filters"

type gitLogFilterDialog struct {
	*ui.FormDialog
	model *ui.FormModel
	owner gitLogOwner
	query gitrepo.LogQuery
}

// openGitLogFiltersAt opens the dialog of all filters, on one field or on the
// first.
func (m *App) openGitLogFiltersAt(field string) tea.Cmd {
	if !m.gitLogVisible() || m.currentGitLogOwner() != m.git.log.owner || m.git.log.owner.root == "" {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitHistory); !ok {
		return nil
	}
	query := m.git.log.query
	model := ui.NewFormModel()
	add := func(id, label, value, hint string) {
		model.AddField(&ui.FieldState{ID: id, Label: label, Value: ui.StringValue(value), Type: ui.FieldText, Placeholder: hint})
	}
	add("message", "Message contains", query.Message, "Any message")
	add("author", "Author", query.Author, "Any name or email")
	add("path", "File or folder", query.Path, "Path from repository root")
	add("ref", "Branch, tag or commit", query.Ref, "Current branch")
	add("since", "From date (UTC)", gitLogDateText(query.Since), "YYYY-MM-DD")
	add("until", "Through date (UTC)", gitLogDateText(query.Until), "YYYY-MM-DD")
	model.AddField(ui.BoolFieldState("all", "All branches and tags", query.AllRefs, ""))
	model.AddField(ui.BoolFieldState("first", "First parent only", query.FirstParent, ""))
	body := &gitLogFilterDialog{
		FormDialog: gitpanel.NewHistoryFilters(m.Theme, model, gitLogFilterCount(query) != 0),
		model:      model, owner: m.git.log.owner, query: query,
	}
	w, h := min(66, max(1, m.width-4)), min(13, max(1, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "git-history-filters/frame", ui.FrameDialog, "History filters", body, nil, false, w, h)
	body.SetFocusHandler(frame.Host().Focus)
	frame.Host().Focus(gitpanel.HistoryFilterFormID)
	if field != "" {
		body.FocusField(field)
	}
	window := wm.NewFloatingWindow(string(gitLogFiltersOverlay), "", frame, w, h, wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(window, m.width, m.height)
	m.overlayHost.Open(gitLogFiltersOverlay, window, ui.ModalDialogPolicy(), nil)
	return nil
}

func (d *gitLogFilterDialog) draft() (gitrepo.LogQuery, error) {
	value := func(id string) string { return strings.TrimSpace(d.model.Field(id).Value.String()) }
	next := gitrepo.LogQuery{
		Search: d.query.Search, Author: value("author"), Message: value("message"), Ref: value("ref"),
		AllRefs: ui.BoolFieldValue(d.model.Field("all")), FirstParent: ui.BoolFieldValue(d.model.Field("first")),
	}
	if next.Ref != "" && next.AllRefs {
		return next, usertext.InputError("Clear Branch, tag or commit to search all branches and tags.")
	}
	if next.Ref == d.query.Ref && !next.AllRefs {
		next.ExcludeCommit = d.query.ExcludeCommit
	}
	if err := setGitLogPath(&next, value("path")); err != nil {
		return next, err
	}
	if err := setGitLogDate(&next, value("since"), false); err != nil {
		return next, err
	}
	err := setGitLogDate(&next, value("until"), true)
	return next, err
}

func (m *App) applyGitLogFilters(action string) tea.Cmd {
	window := m.overlayHost.Window(gitLogFiltersOverlay)
	if window == nil {
		if action == gitpanel.ActionHistoryFiltersClear {
			// The way out of an empty list. What the person typed stays.
			m.changeGitLogQuery(m.git.log.owner, func(q *gitrepo.LogQuery) { *q = gitrepo.LogQuery{Search: q.Search} })
		}
		return nil
	}
	if action == gitpanel.ActionHistoryFiltersClose {
		m.overlayHost.Close(gitLogFiltersOverlay)
		return nil
	}
	frame := window.Content.(*ui.WindowFrameWidget)
	dialog := frame.Body().(*gitLogFilterDialog)
	if !m.gitLogVisible() || m.currentGitLogOwner() != dialog.owner || m.git.log.query != dialog.query {
		m.overlayHost.Close(gitLogFiltersOverlay)
		m.gitRefused("Could not filter the history", errors.New("history changed. Open Filters and try again"))
		return nil
	}
	next := gitrepo.LogQuery{Search: dialog.query.Search}
	if action == gitpanel.ActionHistoryFiltersApply {
		draft, err := dialog.draft()
		if err != nil {
			dialog.SetError(usertext.Reason(err))
			window.MarkContentDirty()
			return nil
		}
		next = draft
	}
	m.overlayHost.Close(gitLogFiltersOverlay)
	if next == m.git.log.query {
		return nil
	}
	m.git.log.query = next
	return m.readGitLog(false)
}
