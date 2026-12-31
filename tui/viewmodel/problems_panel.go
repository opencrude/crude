package viewmodel

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/problems"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/statuscenter"
)

// problemRef names one diagnostic in one exact result batch. Opening checks
// it against the current batch so a stale row never moves the caret.
type problemRef struct {
	factsID string
	index   int
}

// problemsModel is the Problems pane: every reported problem with a short
// note when its result is not current, and one language status with its next
// step. Grouping and order belong to the screen. Only files whose results or
// editors changed since the last model are rebuilt.
func (m *App) problemsModel() problems.Model {
	if m.problems.rows == nil {
		m.problems.rows = make(map[string][]problems.Problem, len(m.lsp.facts))
		for path := range m.lsp.facts {
			m.problems.changed(path)
		}
	}
	for path := range m.problems.dirty {
		if facts, ok := m.lsp.facts[path]; ok {
			m.problems.rows[path] = m.problemRows(path, facts)
		} else {
			delete(m.problems.rows, path)
		}
	}
	clear(m.problems.dirty)
	total := 0
	for _, rows := range m.problems.rows {
		total += len(rows)
	}
	list := make([]problems.Problem, 0, total)
	for _, rows := range m.problems.rows {
		list = append(list, rows...)
	}
	return m.problemsPresentation(list)
}

func (m *App) problemsPresentation(list []problems.Problem) problems.Model {
	insights := m.ws.LSPMgr().ProjectInsights()
	checked := insights.DiagnosticsObserved > insights.DiagnosticsStale || len(list) > 0
	if insights.Language.State != "" && insights.Language.State != insight.LanguageReady {
		checked = false // a previous/other check cannot certify the waiting file
	}
	// A workspace panel reports observed findings, never proof that every
	// project, target and file is clean.
	return problems.Model{Problems: list, Checked: checked, Incomplete: true, Status: m.problemsStatus(insights),
		Refresh: insights.Language.Action == insight.LanguageActionNone}
}

// problemRows lists one file's problems with their freshness. A file outside
// the workspace has none here; its own editor shows them.
func (m *App) problemRows(path string, facts insight.Diagnostics) []problems.Problem {
	if facts.Outside {
		return nil
	}
	freshness := m.problemFreshness(path, facts)
	note := problemNote(freshness)
	if note == "" && !m.canNavigateDiagnostic(path, facts) {
		note = problemNote(insight.FreshUnverified)
	}
	folder := ""
	if rel, err := filepath.Rel(m.ws.RootPath(), filepath.Dir(path)); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		folder = filepath.ToSlash(rel)
	}
	if freshness.Superseded() && len(facts.Diagnostics) > 0 {
		// Keep the file in place, not its obsolete messages, positions or count.
		worst := problems.Hint
		for _, d := range facts.Diagnostics {
			worst = min(worst, problemSeverity(d.Severity))
		}
		return []problems.Problem{{Path: path, Folder: folder, Severity: worst, Setup: facts.Setup,
			Freshness: freshness, Note: note}}
	}
	rows := make([]problems.Problem, 0, len(facts.Diagnostics))
	for index, diagnostic := range facts.Diagnostics {
		rows = append(rows, problems.Problem{
			Path: path, Folder: folder, Line: diagnostic.Line + 1, Col: diagnostic.Col + 1,
			Severity: problemSeverity(diagnostic.Severity), Message: diagnostic.Message,
			Source: diagnostic.Source, Code: diagnostic.Code, Evidence: facts.State, Binding: facts.Binding,
			Limited: facts.Limited, Freshness: freshness, Setup: facts.Setup, Note: note, Ref: problemRef{factsID: facts.ID, index: index},
		})
	}
	return rows
}

// problemFreshness is the manager's freshness, except that this shell sees
// an edit in its own editor before the server does: the result then describes
// older text and is being checked again.
func (m *App) problemFreshness(path string, facts insight.Diagnostics) insight.Freshness {
	freshness := facts.Freshness
	if !freshness.Superseded() && m.lsp.retiredBatch(path, facts.ID) {
		return insight.FreshRechecking
	}
	if freshness == "" {
		freshness = insight.FreshUnverified
	}
	if (freshness == insight.FreshCurrent || freshness == insight.FreshUnverified) && facts.HasExactSource() {
		if tab := m.EditorState.Tabs[path]; tab != nil && tab.Editor != nil && !tab.Editor.MatchesDiagnosticSource(facts) {
			return insight.FreshRechecking
		}
	}
	return freshness
}

// problemNote is the short tag of a result that is not current.
func problemNote(freshness insight.Freshness) string {
	switch freshness {
	case insight.FreshRechecking:
		return "Rechecking"
	case insight.FreshUnverified:
		return "Not confirmed"
	case insight.FreshOutOfDate:
		return "Out of date"
	}
	return ""
}

// syncProblemsPanel shows changed results in a visible Problems pane on the
// same frame. A hidden pane rebuilds when it opens.
func (m *App) syncProblemsPanel() {
	if m.problems.screen == nil || m.terminals.dock == nil || !m.panelShown(termdock.PanelProblems) {
		return
	}
	version := m.ws.LSPMgr().Version()
	if m.problems.presented && m.problems.presentedVersion == version && len(m.problems.dirty) == 0 {
		return
	}
	old := m.problems.screen.Model()
	var next problems.Model
	if !m.problems.presented || len(m.problems.dirty) != 0 {
		next = m.problemsModel()
		m.problems.screen.SetModel(next)
	} else {
		next = m.problemsPresentation(old.Problems)
		m.problems.screen.SetCheckStatus(next.Status, next.Checked, next.Incomplete, next.Refresh)
	}
	m.problems.presented, m.problems.presentedVersion = true, version
	if m.rootHost != nil {
		if old.Refresh != next.Refresh || old.Status.ActionLabel != next.Status.ActionLabel || old.Status.Action != next.Status.Action {
			m.rootHost.MarkLayout()
		}
		m.rootHost.MarkComponentPaint(m.problems.screen.ID())
	}
}

// syncProblemsEdit marks the focused editor's rows as rechecking on the frame
// of the edit, before the core has heard of it.
func (m *App) syncProblemsEdit() {
	ed := m.EditorState.Editor
	if ed == nil || !ed.IsOpen() {
		m.problems.editedPath, m.problems.editedRevision = "", 0
		return
	}
	path, revision := ed.FilePath(), ed.Revision()
	if path == m.problems.editedPath && revision == m.problems.editedRevision {
		return
	}
	m.problems.editedPath, m.problems.editedRevision = path, revision
	if facts, listed := m.lsp.facts[path]; listed {
		m.projectTreeDiagnostic(path, facts)
		m.problems.changed(path)
		m.syncProblemsPanel()
	}
}

func problemSeverity(severity int) problems.Severity {
	switch severity {
	case insight.DiagError:
		return problems.Error
	case insight.DiagWarning:
		return problems.Warning
	case insight.DiagInfo:
		return problems.Information
	}
	return problems.Hint
}

// problemsStatus keeps ordinary server health out of the Problems header.
// A state that needs action retains the owner's message and repair control.
func (m *App) problemsStatus(insights insight.ProjectInsights) problems.Status {
	status := problems.Status{Action: "language:settings", ActionLabel: "Language settings"}
	switch insights.Language.Action {
	case insight.LanguageActionTrustFolder:
		status.Action = "language:trust"
	case insight.LanguageActionStartServers:
		status.Action = "lsp:start-all"
	case insight.LanguageActionStartServer:
		status.Action = "lsp:start-server:" + insights.Language.ServerID
	case insight.LanguageActionRestartServer:
		// One button restarts what failed: the named server, or every failed
		// one when there are several. Running servers keep their work.
		status.Action = "lsp:restart-failed"
		failed := 0
		for _, server := range m.ws.LSPMgr().ServerHealthSnapshots() {
			if failedServerNeedsRestart(server) {
				failed++
			}
		}
		if failed > 1 {
			insights.Language.ActionLabel = "Restart failed servers"
		}
	}
	if insights.Language.Action != insight.LanguageActionNone ||
		insights.Language.State == insight.LanguageWaiting ||
		len(insights.Analysis) == 0 && insights.Language.State != insight.LanguageReady &&
			insights.Language.State != insight.LanguageStarting && insights.Language.Message != "" {
		if insights.Language.Action == insight.LanguageActionNone {
			status.Action, status.ActionLabel = "", ""
		}
		if insights.Language.ActionLabel != "" {
			status.ActionLabel = insights.Language.ActionLabel
		}
		// The footer shows the short label; the full reason waits in its menu.
		status.Text, status.Detail, status.Attention = insights.Language.Label, insights.Language.Message, true
		if status.Text == "" {
			status.Text = insights.Language.Message
		}
		if status.Detail == status.Text {
			status.Detail = ""
		}
		return status
	}
	// Work in progress has no label of its own. Problems, the Files badges
	// and the Problems button change when a result changes, and a result
	// that a server will replace does not count. A "Checking" label that
	// came and went with every server request told the user nothing (Ivy,
	// v17-v19). The footer says how many servers run instead, which changes
	// only when one starts or stops. Agents still read each server's check
	// counts.
	status.Text = runningServersText(m.ws.LSPMgr().ServerHealthSnapshots())
	status.Progress = projectCheckCounts(insights, m.ws.RootPath())
	return status
}

// runningServersText reports the same ready instances as Language Tools.
func runningServersText(servers []statuscenter.LSPServerHealth) string {
	running := statuscenter.RunningLSPCount(servers)
	switch running {
	case 0:
		return "No language servers running"
	case 1:
		return "1 language server running"
	}
	return strconv.Itoa(running) + " language servers running"
}

const problemsChecksAction = "problems-checks"

// problemFooterHold is how long a new bottom-left label must last before it
// shows. A label that another replaces sooner is noise: "csharp-ls 1/3"
// stood for 33 ms between two others.
const problemFooterHold = 500 * time.Millisecond

// problemFooterLabel is the label the footer shows and the one waiting to.
type problemFooterLabel struct {
	visible          bool
	shown, candidate problems.Status
	since            time.Time
}

// steadyProblemFooterStatus is problemFooterStatus without labels that last
// less than problemFooterHold. Opening Problems shows the current label at
// once; hiding it clears the label at once.
func (m *App) steadyProblemFooterStatus(now time.Time) problems.Status {
	l := &m.problems.footer
	if m.problems.screen == nil || !m.panelShown(termdock.PanelProblems) {
		*l = problemFooterLabel{}
		return problems.Status{}
	}
	current := m.problemFooterStatus()
	switch key := current.Text; {
	case !l.visible || key == l.shown.Text:
		*l = problemFooterLabel{visible: true, shown: current}
	case l.since.IsZero() || key != l.candidate.Text:
		l.candidate, l.since = current, now
	case now.Sub(l.since) >= problemFooterHold:
		*l = problemFooterLabel{visible: true, shown: current}
	}
	return l.shown
}

func (m *App) problemFooterStatus() problems.Status {
	if m.problems.screen == nil || !m.panelShown(termdock.PanelProblems) {
		return problems.Status{}
	}
	return m.problems.screen.Model().Status
}

func (m *App) openProblemChecks() {
	menu := m.problemChecksMenu()
	if menu == nil {
		return
	}
	if anchor, ok := m.footerSegmentRect(problemsChecksAction); ok {
		m.openMenuFor(anchor, menu)
	}
}

// problemChecksMenu is the detail behind the footer status: the full reason,
// each server's checks and the next action.
func (m *App) problemChecksMenu() *ui.ContextMenuState {
	status := m.problemFooterStatus()
	if status.Text == "" {
		return nil
	}
	insights := m.ws.LSPMgr().ProjectInsights()
	section := ui.ContextMenuSection{}
	if status.Detail != "" {
		section.Items = append(section.Items, ui.ContextMenuItem{Label: status.Detail, Disabled: true})
	}
	if insights.ProjectCheckWait != "" {
		section.Items = append(section.Items, ui.ContextMenuItem{Label: "Checks paused", Detail: insights.ProjectCheckWait, Disabled: true})
	}
	for _, row := range insights.Analysis {
		detail := row.Status
		if detail == "" {
			detail = fmt.Sprintf("%d of %d files checked", row.Checked, row.Total)
		}
		section.Items = append(section.Items, ui.ContextMenuItem{Label: row.Server, Detail: detail, Disabled: true})
	}
	return &ui.ContextMenuState{Title: "Project checks", Sections: []ui.ContextMenuSection{section, m.problemsStatusMenu(m.problems.screen.Model())}}
}

// projectCheckCounts lists the checks Crude schedules, not inferred
// coverage, as "server checked/total" for agents and the checks menu.
func projectCheckCounts(insights insight.ProjectInsights, root string) []string {
	counts := map[string]int{}
	for _, r := range insights.Analysis {
		counts[r.Server]++
	}
	var parts []string
	for _, r := range insights.Analysis {
		if r.Checked == 0 {
			continue
		}
		name := r.Server
		if counts[name] > 1 {
			if rel, err := filepath.Rel(root, r.Root); err == nil {
				name += " (" + filepath.ToSlash(rel) + ")"
			}
		}
		parts = append(parts, fmt.Sprintf("%s %d/%d", name, r.Checked, r.Total))
	}
	return parts
}

func plural(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}

// refreshProblems asks the language servers for fresh results without
// restarting the ones that work. Results show as rechecking until replaced.
func (m *App) refreshProblems() tea.Cmd {
	if m.ws.LSPMgr() == nil {
		return nil
	}
	m.ws.LSPMgr().Recheck()
	m.Feedback.NotifyInfo("Checking again. Problems update as each server answers.")
	m.drainLSPDiagnostics()
	m.syncWorkspacePanels()
	return nil
}

// openProblem goes to the problem only when its result batch is still the
// current one.
func (m *App) openProblem(msg problems.OpenMsg) {
	ref, ok := msg.Problem.Ref.(problemRef)
	facts, found := m.ws.LSPMgr().FileDiagnostics(msg.Problem.Path)
	if !ok || !found || facts.ID != ref.factsID || m.problemFreshness(msg.Problem.Path, facts).Superseded() || !m.canNavigateDiagnostic(msg.Problem.Path, facts) || ref.index < 0 || ref.index >= len(facts.Diagnostics) {
		m.Feedback.NotifyInfo("This problem changed. Problems now shows the current results.")
		m.syncWorkspacePanels()
		return
	}
	m.jumpToDiagnostic(msg.Problem.Path, facts.Diagnostics[ref.index])
}

// problemsMenuAt is the right-click menu of the Problems pane under the
// pointer. The row under the pointer joins the selection first, as in every
// list.
func (m *App) problemsMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if m.problems.screen == nil || m.rootHost == nil {
		return nil
	}
	rect, ok := m.mountedRowRect(m.problems.screen)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	screen := m.problems.screen
	problem, copyText, onProblem := screen.ContextRow(mouse.X-rect.X, mouse.Y-rect.Y)
	canOpen := onProblem && problem.Note == ""
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	menu := &ui.ContextMenuState{Title: "Problems", Sections: []ui.ContextMenuSection{
		{Items: []ui.ContextMenuItem{
			{Label: "Go to problem", Mark: m.menuMark(ui.GoToIcon), Detail: "Enter", Disabled: !canOpen, Action: func() {
				if m.ws == owner && generation == m.workspaces.switchGen.Load() {
					m.openProblem(problems.OpenMsg{Problem: problem})
				}
			}},
			{Label: "Copy", Mark: m.menuMark(ui.CopyIcon), Detail: "Ctrl+C", Disabled: copyText == "", Action: func() { m.copyToClipboard(copyText) }},
			{Label: "Copy all", Mark: m.menuMark(ui.CopyIcon), Disabled: screen.AllText() == "", Action: func() { m.copyToClipboard(screen.AllText()) }},
		}},
	}}
	if onProblem && problem.Path != "" {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: m.placeItems(problem.Path, false)})
	}
	menu.Sections = append(menu.Sections, m.problemsStatusMenu(screen.Model()))
	return menu
}

// problemsStatusMenu holds the header links: Refresh and the status action.
func (m *App) problemsStatusMenu(model problems.Model) ui.ContextMenuSection {
	var items []ui.ContextMenuItem
	if model.Refresh {
		items = append(items, ui.ContextMenuItem{Label: "Refresh", Detail: "Check again", Action: func() {
			m.runDetachedAsyncCmd(m.refreshProblems())
		}}, ui.ContextMenuItem{Label: "Restart language servers", Action: func() {
			m.runDetachedAsyncCmd(m.handleStatusOverviewNavigate(statusoverview.NavigateMsg{Action: "lsp:restart-all"}))
		}})
	}
	if model.Status.ActionLabel != "" {
		items = append(items, ui.ContextMenuItem{Label: model.Status.ActionLabel, Action: func() {
			m.runDetachedAsyncCmd(m.handleStatusOverviewNavigate(statusoverview.NavigateMsg{Action: model.Status.Action}))
		}})
	}
	return ui.ContextMenuSection{Items: items}
}
