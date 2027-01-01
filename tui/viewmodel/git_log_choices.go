package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The fields beside the History search each open a menu of one filter. The
// dialog of all filters edits the same query (git_log_filters.go).

// gitLogAuthorsMsg brings the people of a repository for the Author menu.
type gitLogAuthorsMsg struct {
	owner   gitLogOwner
	authors []gitrepo.LogAuthor
	err     error
}

// gitLogPathChoices is the most open files that the Path menu offers.
const gitLogPathChoices = 8

// showGitLogQuery puts the query in the search and in the filter fields.
func (m *App) showGitLogQuery() {
	query := m.git.log.query
	m.git.panel.SetHistorySearch(query.Search, gitLogFilterCount(query))
	m.git.panel.SetHistoryChoices(gitpanel.HistoryChoices{
		Branch: m.git.log.branchText(), Pull: m.git.log.pullText(time.Now()), Author: m.git.log.authorText(), Date: gitLogDatesText(query, time.Now()), Path: query.Path,
	})
	title := m.git.log.rangeName
	if pull := m.git.log.shownPull(); title != "" {
		title = gitCountNoun(pull.Commits, "commit") + " · " + title
	}
	m.git.panel.SetPull(m.git.log.shownPull(), title)
}

// changeGitLogQuery applies one filter to the history that the menu was
// opened for.
func (m *App) changeGitLogQuery(owner gitLogOwner, change func(*gitrepo.LogQuery)) {
	if !m.gitLogVisible() || owner != m.git.log.owner || owner != m.currentGitLogOwner() {
		return
	}
	next := m.git.log.query
	change(&next)
	if next == m.git.log.query {
		return
	}
	m.git.log.query = next
	m.runDetachedAsyncCmd(m.readGitLog(false))
	m.hostFor(gitpanel.HistoryID).MarkLayout()
}

func (m *App) openGitLogChoice(action string) tea.Cmd {
	owner := m.git.log.owner
	if !m.gitLogVisible() || owner.root == "" || owner != m.currentGitLogOwner() {
		return nil
	}
	switch action {
	case gitpanel.ActionHistoryBranch:
		m.openGitLogMenu(gitpanel.HistoryBranchID, m.gitLogBranchMenu(owner))
	case gitpanel.ActionHistoryPull:
		return m.readGitPulls(owner)
	case gitpanel.ActionHistoryDate:
		m.openGitLogMenu(gitpanel.HistoryDateID, m.gitLogDateMenu(owner))
	case gitpanel.ActionHistoryPath:
		m.openGitLogMenu(gitpanel.HistoryPathID, m.gitLogPathMenu(owner))
	case gitpanel.ActionHistoryAuthor:
		if m.git.log.authors != nil {
			m.openGitLogMenu(gitpanel.HistoryAuthorID, m.gitLogAuthorMenu(owner))
			return nil
		}
		return m.readGitLogAuthors(owner)
	}
	return nil
}

// openGitLogMenu opens a menu under the field that it belongs to.
func (m *App) openGitLogMenu(field ui.ComponentID, menu *ui.ContextMenuState) {
	at, _ := m.screenRectOf(field)
	m.openMenuFor(at, menu)
}

func (m *App) readGitLogAuthors(owner gitLogOwner) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitCommitDetails)
	if !ok {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitLogAuthorsMsg{owner: owner}
		msg.authors, msg.err = service.LogAuthors(ctx)
		return msg
	})
}

func (m *App) applyGitLogAuthors(msg gitLogAuthorsMsg) {
	current := m.gitLogVisible() && msg.owner == m.git.log.owner && msg.owner == m.currentGitLogOwner()
	if !m.gitAnswer(current, "Could not list the authors", msg.err) {
		return
	}
	m.git.log.authors = msg.authors
	m.openGitLogMenu(gitpanel.HistoryAuthorID, m.gitLogAuthorMenu(msg.owner))
}

// ---- branch -----------------------------------------------------------------

func gitLogBranchText(query gitrepo.LogQuery) string {
	switch {
	case query.AllRefs:
		return "All"
	case query.ExcludeCommit != "":
		return gitLogLabel(query)
	case len(query.Ref) == 40 || len(query.Ref) == 64:
		return gitRefCommitDetail(query.Ref)
	}
	return query.Ref
}

func (m *App) gitLogBranchMenu(owner gitLogOwner) *ui.ContextMenuState {
	query, snapshot := m.git.log.query, m.git.panel.Snapshot()
	choose := func(ref string, all bool) {
		m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Ref, q.AllRefs, q.ExcludeCommit = ref, all, "" })
	}
	menu := &ui.ContextMenuState{Title: "Branch", OneValue: true, SearchPlaceholder: "Find a branch"}
	menu.Sections = []ui.ContextMenuSection{{Searchable: true, Items: []ui.ContextMenuItem{
		{Label: "Current branch", Detail: snapshot.Branch, Checked: query.Ref == "" && !query.AllRefs, Action: func() { choose("", false) }},
		{Label: "All branches and tags", Checked: query.AllRefs, Action: func() { choose("", true) }},
	}}}
	menu.Sections = append(menu.Sections, m.branchSections(snapshot.Branches, true, func(branch gitrepo.BranchSummary) ui.ContextMenuItem {
		row := m.branchRow(branch, func(b gitrepo.BranchSummary) { choose(b.Name, false) })
		row.Checked = branch.Name == query.Ref
		return row
	})...)
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "Tag or commit…", Action: func() {
		m.openActionPrompt(ui.TextPromptGeneric, "Show", "History of a revision", "Enter a tag or commit.", "", func(value string) error {
			if value = strings.TrimSpace(value); value == "" {
				return errors.New("enter a tag or commit")
			}
			choose(value, false)
			return nil
		})
	}}}})
	return menu
}

// ---- author -----------------------------------------------------------------

// authorText is the name of the person that the author filter means.
func (state *gitLogState) authorText() string {
	for _, author := range state.authors {
		if author.Filter() == state.query.Author {
			return author.Name
		}
	}
	return strings.TrimSuffix(strings.TrimPrefix(state.query.Author, "<"), ">")
}

func (m *App) gitLogAuthorMenu(owner gitLogOwner) *ui.ContextMenuState {
	current := m.git.log.query.Author
	choose := func(author string) func() {
		return func() { m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Author = author }) }
	}
	first := []ui.ContextMenuItem{{Label: "Any author", Checked: current == "", Action: choose("")}}
	var people []ui.ContextMenuItem
	for _, author := range m.git.log.authors {
		item := ui.ContextMenuItem{ID: author.Filter(), Label: gitRefStashSubject(author.Name), Detail: gitCountNoun(author.Commits, "commit"),
			SearchText: author.Email, Checked: current == author.Filter(), Action: choose(author.Filter())}
		if author.Me {
			item.Label, item.SearchText = "Me", author.Name+" "+author.Email
			first = append(first, item)
			continue
		}
		people = append(people, item)
	}
	menu := &ui.ContextMenuState{Title: "Author", OneValue: true, SearchPlaceholder: "Find an author", Sections: []ui.ContextMenuSection{{Searchable: true, Items: first}}}
	if len(people) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "People", Searchable: true, Items: people})
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "Other name or email…", Action: func() {
		m.openActionPrompt(ui.TextPromptGeneric, "Show", "Commits of an author", "Enter a part of the name or email.", m.git.log.authorText(), func(value string) error {
			choose(strings.TrimSpace(value))()
			return nil
		})
	}}}})
	return menu
}

// ---- date -------------------------------------------------------------------

// gitLogPeriods are the choices of the Date menu, each a number of days back.
var gitLogPeriods = []struct {
	label string
	days  int
}{{"Today", 0}, {"Last 7 days", 7}, {"Last 30 days", 30}, {"Last 12 months", 365}}

// gitLogDay is the start of a day as the dialog of all filters writes it.
func gitLogDay(now time.Time, daysBack int) time.Time {
	year, month, day := now.Date()
	return time.Date(year, month, day-daysBack, 0, 0, 0, 0, time.UTC)
}

func gitLogDatesText(query gitrepo.LogQuery, now time.Time) string {
	day := func(at time.Time) string {
		if at.Year() == now.Year() {
			return at.Format("Jan 2")
		}
		return at.Format("Jan 2, 2006")
	}
	switch {
	case query.Since.IsZero() && query.Until.IsZero():
		return ""
	case query.Since.IsZero():
		return "to " + day(query.Until)
	case !query.Until.IsZero():
		return day(query.Since) + " – " + day(query.Until)
	}
	for _, period := range gitLogPeriods {
		if query.Since.Equal(gitLogDay(now, period.days)) {
			return period.label
		}
	}
	return "from " + day(query.Since)
}

func (m *App) gitLogDateMenu(owner gitLogOwner) *ui.ContextMenuState {
	now, query := time.Now(), m.git.log.query
	choose := func(since time.Time) func() {
		return func() {
			m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Since, q.Until = since, time.Time{} })
		}
	}
	items := []ui.ContextMenuItem{{Label: "Any date", Checked: query.Since.IsZero() && query.Until.IsZero(), Action: choose(time.Time{})}}
	known := items[0].Checked
	for _, period := range gitLogPeriods {
		since := gitLogDay(now, period.days)
		checked := query.Until.IsZero() && query.Since.Equal(since)
		known = known || checked
		items = append(items, ui.ContextMenuItem{Label: period.label, Checked: checked, Action: choose(since)})
	}
	other := ui.ContextMenuItem{Label: "Choose dates…", Action: func() { m.runDetachedAsyncCmd(m.openGitLogFiltersAt("since")) }}
	if !known {
		other.Checked, other.Detail = true, gitLogDatesText(query, now)
	}
	return &ui.ContextMenuState{Title: "Date", OneValue: true, Sections: []ui.ContextMenuSection{{Items: items}, {Items: []ui.ContextMenuItem{other}}}}
}

// ---- path -------------------------------------------------------------------

// gitLogPathMenu offers the files that are open, the active one first with its
// folder, as those are what a person asks about.
func (m *App) gitLogPathMenu(owner gitLogOwner) *ui.ContextMenuState {
	query := m.git.log.query
	choose := func(name string) func() {
		return func() { m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Path = name }) }
	}
	item := func(name string, folder bool) ui.ContextMenuItem {
		label, where := path.Base(name), path.Dir(name)
		if where == "." {
			where = ""
		}
		row := ui.ContextMenuItem{ID: name, Label: label, Detail: where, SearchText: name, Checked: name == query.Path, Action: choose(name)}
		if folder {
			row.Label = label + "/"
		} else {
			row.FilePath = name
		}
		return row
	}
	menu := &ui.ContextMenuState{Title: "Path", OneValue: true, Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Any file or folder", Checked: query.Path == "", Action: choose("")},
	}}}}
	names := m.gitLogOpenFiles(owner.root)
	var open []ui.ContextMenuItem
	for i, name := range names {
		open = append(open, item(name, false))
		if folder := path.Dir(name); i == 0 && folder != "." {
			open = append(open, item(folder, true))
		}
	}
	if len(open) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Open files", Items: open})
	}
	other := ui.ContextMenuItem{Label: "Other path…", Action: func() {
		m.openActionPrompt(ui.TextPromptGeneric, "Show", "History of a path", "Enter a file or folder from the repository root.", query.Path, func(value string) error {
			next := query
			if err := setGitLogPath(&next, strings.Trim(strings.ReplaceAll(strings.TrimSpace(value), "\\", "/"), "/")); err != nil {
				return err
			}
			choose(next.Path)()
			return nil
		})
	}}
	if query.Path != "" && !slices.ContainsFunc(open, func(row ui.ContextMenuItem) bool { return row.Checked }) {
		other.Checked, other.Detail = true, query.Path
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{other}})
	return menu
}

// gitLogOpenFiles lists the open files of a repository by their path in it,
// the active one first.
func (m *App) gitLogOpenFiles(root string) []string {
	var names []string
	add := func(file string) {
		if name, ok := gitPathScope(root, file); ok && name != "" && !slices.Contains(names, name) && len(names) < gitLogPathChoices {
			names = append(names, name)
		}
	}
	if ed := m.paletteEditor(); ed != nil {
		add(ed.FilePath())
	}
	if m.EditorState != nil {
		for _, tab := range m.EditorState.Tabs {
			if tab != nil && tab.Editor != nil && tab.Editor.IsOpen() {
				add(tab.Editor.FilePath())
			}
		}
	}
	return names
}

// showGitBranchHistory shows the commits of one branch in History.
func (m *App) showGitBranchHistory(target gitRefTarget, name string) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	m.git.cancelLog()
	m.git.log = gitLogState{owner: m.currentGitLogOwner(), sequence: m.git.log.sequence + 1, authors: m.git.log.authors, query: gitrepo.LogQuery{Ref: name}}
	m.runDetachedAsyncCmd(tea.Batch(m.openGitPanel(gitpanel.ModeHistory), m.syncGitLog()))
}

// gitCommitsText counts commits for a sentence: "this commit", "these 3 commits".
func gitCommitsText(n int) string {
	if n == 1 {
		return "this commit"
	}
	return fmt.Sprintf("these %d commits", n)
}
