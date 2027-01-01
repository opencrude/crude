package viewmodel

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/gitrepo"
)

// A pull shows in History as its commits, and beside them the files that all of
// them changed. The Pull field lists the last pulls and the work that waits on
// the server. A new pull shows at once while History is open.

// gitPullLabel names the operation that can bring a pull.
const gitPullLabel = "Pull"

// gitShowPullAction opens the pull that a notice is about.
const gitShowPullAction = "git:show-pull"

type gitPullsMsg struct {
	owner gitLogOwner
	pulls []gitrepo.Pull
	err   error
}

// shownPull is the pull that the log shows, or a zero one.
func (state *gitLogState) shownPull() gitrepo.Pull {
	if state.pull.Tip == "" || state.query.Ref != state.pull.Tip || state.query.ExcludeCommit != state.pull.Base {
		return gitrepo.Pull{}
	}
	return state.pull
}

// branchText leaves the range of a pull to the Pull field. Another range has its
// name here.
func (state *gitLogState) branchText() string {
	if state.shownPull().Tip != "" {
		return state.rangeName
	}
	return gitLogBranchText(state.query)
}

func (state *gitLogState) pullText(now time.Time) string {
	pull := state.shownPull()
	if pull.Tip == "" || state.rangeName != "" {
		return ""
	}
	return gitPullTime(pull, now)
}

// gitPullTime names a pull by its time, as a person remembers it.
func gitPullTime(pull gitrepo.Pull, now time.Time) string {
	if pull.Waiting {
		return "Not pulled yet"
	}
	at, now := pull.When.Local(), now.Local()
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	switch clock := at.Format("15:04"); {
	case day(at).Equal(day(now)):
		return "Today " + clock
	case day(at).Equal(day(now).AddDate(0, 0, -1)):
		return "Yesterday " + clock
	case at.Year() == now.Year():
		return at.Format("Jan 2 15:04")
	}
	return at.Format("Jan 2, 2006")
}

// readGitPulls reads the pulls for the menu. They change with each pull and
// fetch, so nothing keeps them.
func (m *App) readGitPulls(owner gitLogOwner) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitPulls)
	if !ok {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitPullsMsg{owner: owner}
		msg.pulls, msg.err = service.Pulls(ctx)
		return msg
	})
}

func (m *App) applyGitPulls(msg gitPullsMsg) {
	current := m.gitLogVisible() && msg.owner == m.git.log.owner && msg.owner == m.currentGitLogOwner()
	if m.gitAnswer(current, "Could not list the pulls", msg.err) {
		m.openGitLogMenu(gitpanel.HistoryPullID, m.gitPullMenu(msg.owner, msg.pulls, time.Now()))
	}
}

func (m *App) gitPullMenu(owner gitLogOwner, pulls []gitrepo.Pull, now time.Time) *ui.ContextMenuState {
	shown := m.git.log.shownPull()
	item := func(pull gitrepo.Pull) ui.ContextMenuItem {
		detail := gitCountNoun(pull.Commits, "commit")
		if pull.From != "" && pull.From != owner.upstream {
			detail += "  " + gitRefStashSubject(pull.From)
		}
		return ui.ContextMenuItem{Label: gitPullTime(pull, now), Detail: detail, Checked: pull.Tip == shown.Tip && pull.Base == shown.Base, Action: func() {
			m.git.log.pull, m.git.log.rangeName = pull, ""
			m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Ref, q.AllRefs, q.ExcludeCommit = pull.Tip, false, pull.Base })
		}}
	}
	first := []ui.ContextMenuItem{{Label: "All commits", Checked: shown.Tip == "", Action: func() {
		if shown.Tip != "" {
			m.changeGitLogQuery(owner, func(q *gitrepo.LogQuery) { q.Ref, q.AllRefs, q.ExcludeCommit = "", false, "" })
		}
	}}}
	if shown.Tip != "" && shown.Base != "" && !shown.Waiting && m.git.log.rangeName == "" {
		if target, ok := m.gitRefTargetNow(); ok {
			first = append(first, ui.ContextMenuItem{Label: "Explain this pull…", Mark: m.menuMark(ui.ErrandIcon), Action: func() {
				if m.gitRefTargetCurrent(target) {
					m.askGitHelp(target, workspace.GitHelpRequest{Base: shown.Base, Commit: shown.Tip}, nil)
				}
			}})
		}
	}
	var done []ui.ContextMenuItem
	for _, pull := range pulls {
		if pull.Waiting {
			first = append(first, item(pull))
			continue
		}
		done = append(done, item(pull))
	}
	if len(done) == 0 {
		done = append(done, ui.ContextMenuItem{Label: "No pull on this branch yet", Disabled: true})
	}
	return &ui.ContextMenuState{Title: "Pull", OneValue: true, Sections: []ui.ContextMenuSection{{Items: first}, {SectionLabel: "Pulls", Items: done}}}
}

// showGitPull shows one pull in History.
func (m *App) showGitPull(pull gitrepo.Pull) tea.Cmd { return m.showGitRange(pull, "") }

// showGitRange shows the commits that Tip has after Base in History, and beside
// them the files that all of them changed. name is empty for a pull.
func (m *App) showGitRange(pull gitrepo.Pull, name string) tea.Cmd {
	m.git.cancelLog()
	m.git.log = gitLogState{owner: m.currentGitLogOwner(), sequence: m.git.log.sequence + 1, authors: m.git.log.authors, pull: pull, rangeName: name,
		query: gitrepo.LogQuery{Ref: pull.Tip, ExcludeCommit: pull.Base}}
	m.showGitLogQuery()
	return tea.Batch(m.openGitPanel(gitpanel.ModeHistory), m.syncGitLog())
}

// readGitPullResult finds what a pull brought, for its notice and for History.
// Without an answer the notice only says that the pull worked.
func readGitPullResult(ctx context.Context, service shellport.GitService, before string, after gitrepo.Snapshot, done string) (gitrepo.Pull, string) {
	if before != "" && before == after.Head {
		return gitrepo.Pull{}, "Already up to date"
	}
	reader, ok := service.(shellport.GitPulls)
	if !ok {
		return gitrepo.Pull{}, done
	}
	pulls, err := reader.Pulls(ctx)
	if err != nil {
		return gitrepo.Pull{}, done
	}
	for _, pull := range pulls {
		if pull.Waiting {
			continue
		}
		notice := "Pulled " + gitCountNoun(pull.Commits, "commit")
		if view, err := reader.RangeOverview(ctx, pull.Base, pull.Tip); err == nil {
			notice += fmt.Sprintf(" with %s", gitCountNoun(len(view.Files)+view.Hidden, "changed file"))
		}
		return pull, notice
	}
	return gitrepo.Pull{}, done
}

// notifyGitPull says what came and offers to show it.
func (m *App) notifyGitPull(msg sourceControlResultMsg) {
	m.git.lastPull = gitLastPull{workspace: m.workspaces.switchGen.Load(), root: msg.snapshot.RepositoryRoot, pull: msg.pull}
	m.ws.Status().Notify(statuscenter.NotificationRecord{
		DedupKey: "git-pull:" + msg.pull.Tip, Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: msg.snapshot.RepositoryRoot},
		Severity: statuscenter.SeverityInfo, Source: "feedback", Summary: msg.notice, Read: true, Transient: true,
		Actions: []statuscenter.Action{{ID: gitShowPullAction, Label: "Show the changes", Enabled: true}},
	})
}

// gitLastPull is the pull that the button of the last notice shows.
type gitLastPull struct {
	workspace uint64
	root      string
	pull      gitrepo.Pull
}

func (m *App) showLastGitPull(owner statuscenter.ResourceRef) tea.Cmd {
	last := m.git.lastPull
	if last.pull.Tip == "" || last.workspace != m.workspaces.switchGen.Load() || last.root != owner.ID || last.root != m.git.panel.Snapshot().RepositoryRoot {
		// Another repository is open now. History lists its pulls.
		return m.openGitPanel(gitpanel.ModeHistory)
	}
	return m.showGitPull(last.pull)
}

// gitUnsyncedMsg brings how the branch and the one on the server differ.
type gitUnsyncedMsg struct {
	owner      gitLogOwner
	incoming   bool
	comparison gitrepo.BranchComparison
	err        error
}

// showGitUnsynced shows the commits that are not pulled yet, or the ones that
// are not pushed yet, with the files of all of them.
func (m *App) showGitUnsynced(incoming bool) tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	owner := m.currentGitLogOwner()
	service, ok := m.gitPanelService().(shellport.GitHistory)
	if !ok || owner.tracking == "" || owner.head == "" {
		return m.openGitPanel(gitpanel.ModeHistory)
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitUnsyncedMsg{owner: owner, incoming: incoming}
		msg.comparison, msg.err = service.CompareBranches(ctx, gitrepo.BranchCompareQuery{Base: owner.tracking, Target: owner.head})
		return msg
	})
}

func (m *App) applyGitUnsynced(msg gitUnsyncedMsg) tea.Cmd {
	if !m.gitAnswer(m.git.panel != nil && msg.owner == m.currentGitLogOwner(), "Could not read the commits", msg.err) {
		return nil
	}
	pull, name := gitrepo.Pull{Tip: msg.comparison.TargetHash, Commits: msg.comparison.Ahead}, "To push"
	if msg.incoming {
		pull, name = gitrepo.Pull{Tip: msg.comparison.BaseHash, Commits: msg.comparison.Behind, From: msg.owner.upstream, Waiting: true}, ""
	}
	if pull.Commits == 0 || len(msg.comparison.MergeBases) != 1 {
		return m.openGitPanel(gitpanel.ModeHistory)
	}
	pull.Base = msg.comparison.MergeBases[0]
	return m.showGitRange(pull, name)
}
