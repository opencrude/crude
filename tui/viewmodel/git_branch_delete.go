package viewmodel

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// gitReadMsg ends a read of Git that a person started from a menu. then runs
// on Update, and only while the shell still shows the repository of target.
type gitReadMsg struct {
	target gitRefTarget
	what   string // the title when the read failed
	then   func() tea.Cmd
	err    error
}

// readGit reads the repository of target off Update and goes on with what
// read returns. read may not use the state of the shell.
func (m *App) readGit(what string, target gitRefTarget, read func(context.Context, shellport.GitRefActions) (func() tea.Cmd, error)) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitReadMsg{target: target, what: what}
		var refs shellport.GitRefActions
		if refs, msg.err = target.resolve(); msg.err == nil {
			msg.then, msg.err = read(ctx, refs)
		}
		return msg
	})
}

func (m *App) applyGitRead(msg gitReadMsg) tea.Cmd {
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), msg.what, msg.err) || msg.then == nil {
		return nil
	}
	return msg.then()
}

// prepareGitQuestion asks a question whose facts Git has to read first.
func (m *App) prepareGitQuestion(what string, target gitRefTarget, read func(context.Context, shellport.GitRefActions) (gitQuestion, error)) tea.Cmd {
	return m.readGit(what, target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		question, err := read(ctx, refs)
		question.current = func() bool { return m.gitRefTargetCurrent(target) }
		return func() tea.Cmd { m.askGit(question); return nil }, err
	})
}

// gitDeletedBranchLimit is how many deleted branches the menus can restore.
const gitDeletedBranchLimit = 5

// deleteGitBranch shows what goes with a branch and then deletes it.
func (m *App) deleteGitBranch(target gitRefTarget, branch gitrepo.BranchSummary) tea.Cmd {
	return m.prepareGitQuestion("Could not delete the branch", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		reviewed, err := refs.PreviewBranchDelete(ctx, branch.Name)
		if err != nil {
			return gitQuestion{}, err
		}
		q := gitQuestion{title: "Delete branch", question: "Delete the branch " + branch.Name + "?", danger: true,
			facts: gitCommitFacts(reviewed.Lost), total: reviewed.LostCount,
			note: "Other branches have all of its commits."}
		if n := reviewed.LostCount; n > 0 {
			q.note = "No other branch has " + gitCommitsText(n) + "."
		}
		q.note += " You can restore the branch later from the branch menu in the header."
		q.answers = []gitAnswer{{label: "Delete branch", danger: true, run: func() tea.Cmd {
			err := m.runGitRefMutation(target, "Deleted branch "+branch.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
				return refs.DeleteBranch(ctx, reviewed)
			})
			if err != nil {
				m.gitRefused("Could not delete the branch", err)
				return nil
			}
			m.git.keepDeletedBranch(target.root, reviewed)
			return nil
		}}}
		return q, nil
	})
}

// deleteGitBranches deletes several checked branches after one question.
func (m *App) deleteGitBranches(target gitRefTarget, branches []gitrepo.BranchSummary) tea.Cmd {
	if len(branches) == 1 {
		return m.deleteGitBranch(target, branches[0])
	}
	return m.prepareGitQuestion("Could not delete the branches", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		var reviewed []gitrepo.BranchDeletion
		var names []string
		lost := 0
		for _, branch := range branches {
			deletion, err := refs.PreviewBranchDelete(ctx, branch.Name)
			if err != nil {
				return gitQuestion{}, err
			}
			reviewed, names = append(reviewed, deletion), append(names, branch.Name)
			lost += deletion.LostCount
		}
		count := strconv.Itoa(len(branches)) + " branches"
		q := gitQuestion{title: "Delete branches", question: "Delete " + count + "?", danger: true, facts: names}
		if lost > 0 {
			q.note = "No other branch has " + countNoun(lost, "commit") + " of these branches. "
		}
		q.note += "You can restore the branches later from the branch menu in the header."
		q.answers = []gitAnswer{{label: "Delete " + count, danger: true, run: func() tea.Cmd {
			err := m.runGitRefMutation(target, "Deleted "+count, func(ctx context.Context, refs shellport.GitRefActions) error {
				for _, branch := range reviewed {
					// A branch before it in the list can have had the same
					// commits, so only its place must be as reviewed.
					now, err := refs.PreviewBranchDelete(ctx, branch.Name)
					if err != nil {
						return err
					}
					if now.Tip != branch.Tip {
						return gitrepo.ErrBranchDeletionStale
					}
					if err := refs.DeleteBranch(ctx, now); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				m.gitRefused("Could not delete the branches", err)
				return nil
			}
			for _, branch := range reviewed {
				m.git.keepDeletedBranch(target.root, branch)
			}
			return nil
		}}}
		return q, nil
	})
}

func (g *gitFeature) keepDeletedBranch(root string, branch gitrepo.BranchDeletion) {
	if g.deletedBranches == nil {
		g.deletedBranches = make(map[string][]gitrepo.BranchDeletion)
	}
	kept := append([]gitrepo.BranchDeletion{branch}, g.deletedBranches[root]...)
	g.deletedBranches[root] = kept[:min(len(kept), gitDeletedBranchLimit)]
}

// gitRestoreBranchItems bring back the branches that were deleted here, the
// last one first. A branch that exists again is not among them.
func (m *App) gitRestoreBranchItems(target gitRefTarget) []ui.ContextMenuItem {
	exists := map[string]bool{}
	for _, branch := range m.git.panel.Snapshot().Branches {
		exists[branch.Name] = true
	}
	var items []ui.ContextMenuItem
	for _, branch := range m.git.deletedBranches[target.root] {
		if exists[branch.Name] {
			continue
		}
		exists[branch.Name] = true
		items = append(items, m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Restore " + branch.Name, Detail: gitRefCommitDetail(branch.Tip), Action: func() {
			if err := m.runGitRefMutation(target, "Restored branch "+branch.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
				return refs.RestoreBranch(ctx, branch)
			}); err != nil {
				m.gitRefused("Could not restore the branch", err)
			}
		}}))
	}
	return items
}

// rebaseGitBranch replays the commits of the current branch on another one.
func (m *App) rebaseGitBranch(target gitRefTarget, snapshot gitrepo.Snapshot, onto gitrepo.BranchSummary) tea.Cmd {
	edits := len(snapshot.Changes) > 0
	return m.prepareGitQuestion("Could not rebase", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		history, ok := refs.(shellport.GitHistory)
		if !ok {
			return gitQuestion{}, gitrepo.ErrReviewStale
		}
		comparison, err := history.CompareBranches(ctx, gitrepo.BranchCompareQuery{Base: onto.Tip, Target: snapshot.Head, Limit: gitQuestionFacts})
		if err != nil {
			return gitQuestion{}, err
		}
		rebase := func(strategy gitrepo.PullStrategy) func() tea.Cmd {
			return func() tea.Cmd {
				return m.integrateGitBranch("Rebase", "Rebased "+snapshot.Branch+" onto "+onto.Name, snapshot, onto, strategy)
			}
		}
		q := gitQuestion{title: "Rebase " + snapshot.Branch, question: "Put " + gitCountNoun(comparison.Ahead, "commit") + " of " + snapshot.Branch + " on top of " + onto.Name + "?",
			facts: gitCommitFacts(comparison.TargetCommits), total: comparison.Ahead,
			note: "The commits get new IDs.", answers: []gitAnswer{{label: "Rebase", run: rebase(gitrepo.PullRebase)}}}
		if comparison.Ahead == 0 {
			q.question = "Move " + snapshot.Branch + " to " + onto.Name + "?"
			q.note = snapshot.Branch + " has no commits of its own."
		} else if snapshot.Upstream != "" {
			q.note += " If " + snapshot.Upstream + " already has them, you must replace that branch at the next push."
		}
		if edits {
			q.answers = []gitAnswer{{label: "Rebase and keep my edits", run: rebase(gitrepo.PullRebaseStash)}}
			q.note += " Git sets your local edits aside and puts them back at the end."
		}
		return q, nil
	})
}
