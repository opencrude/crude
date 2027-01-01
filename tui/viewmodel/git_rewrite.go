package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// The actions of this file give commits of the checked-out branch new IDs. Git
// reviews each one before the question, and keeps the old state in a branch.

// gitPort is the part of a Git service that an action needs. Another computer
// can run an older core without it.
func gitPort[T any](service any) (T, error) {
	port, ok := service.(T)
	if !ok {
		return port, errors.New("the Crude on that computer cannot do this. Update it first")
	}
	return port, nil
}

// gitCommitRowFacts are the first commits of a review, one on a row.
func gitCommitRowFacts(commits []gitrepo.RewriteCommit) []string {
	facts := make([]string, 0, min(len(commits), gitQuestionFacts))
	for _, commit := range commits[:min(len(commits), gitQuestionFacts)] {
		facts = append(facts, gitRefCommitDetail(commit.Hash)+"  "+gitRefStashSubject(commit.Subject))
	}
	return facts
}

// gitRewriteNote says what a rewrite means for the other people and for the
// old state. recovery is the branch that keeps it.
func gitRewriteNote(commits []gitrepo.RewriteCommit, recovery string) string {
	published, signed := 0, 0
	for _, commit := range commits {
		if commit.Signed {
			signed++
		}
		if commit.Published {
			published++
		}
	}
	note := ""
	switch {
	case published == 1:
		note = "One of these commits is already on a server. Check with your team before you replace published history. "
	case published > 1:
		note = gitCountNoun(published, "commit") + " are already on a server. Check with your team before you replace published history. "
	}
	if signed > 0 {
		note += "The new commits cannot keep the original signatures. "
	}
	if recovery != "" {
		note += "The branch " + recovery + " keeps the old state."
	}
	return strings.TrimSpace(note)
}

// rebaseDestination resolves the branch again at apply time. A force push
// or another shell moving it must invalidate the review, not use an old tip.
func rebaseDestination(b gitrepo.BranchSummary) string {
	if b.Remote {
		return "refs/remotes/" + b.Name
	}
	return "refs/heads/" + b.Name
}

// rebaseGitBranch replays the commits of the current branch on another one.
func (m *App) rebaseGitBranch(target gitRefTarget, snapshot gitrepo.Snapshot, onto gitrepo.BranchSummary) tea.Cmd {
	return m.askGitRebase(target, snapshot, gitrepo.BranchRebase{Onto: rebaseDestination(onto)}, onto.Name)
}

// askGitRebase reviews a rebase and asks. Without an upstream all commits that
// onto does not have move, and with one only the commits after it.
func (m *App) askGitRebase(target gitRefTarget, snapshot gitrepo.Snapshot, in gitrepo.BranchRebase, name string) tea.Cmd {
	in.AutoStash = len(snapshot.Changes) > 0
	return m.prepareGitQuestion("Could not rebase", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		port, err := gitPort[shellport.GitBranchRebase](refs)
		if err != nil {
			return gitQuestion{}, err
		}
		joined := in
		joined.RebaseMerges = true
		withMerges, err := port.PreviewBranchRebase(ctx, joined)
		if err != nil {
			return gitQuestion{}, err
		}
		flat, err := port.PreviewBranchRebase(ctx, in)
		if err != nil {
			return gitQuestion{}, err
		}
		if flat.Head != snapshot.Head || flat.Branch != snapshot.Branch || withMerges.Head != flat.Head || withMerges.Branch != flat.Branch || withMerges.Onto != flat.Onto || withMerges.Upstream != flat.Upstream {
			return gitQuestion{}, gitrepo.ErrReviewStale
		}
		merges := len(withMerges.Commits) - len(flat.Commits)
		apply := func(in gitrepo.BranchRebase, token string) func() tea.Cmd {
			return func() tea.Cmd {
				return m.runGitRemote("Rebase", "Rebased "+snapshot.Branch+" onto "+name, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
					// Use the exact repository that issued the review, not the
					// default service that can discover a different root.
					return port.ApplyBranchRebase(ctx, in, token)
				})
			}
		}
		q := gitQuestion{
			title:    "Rebase " + snapshot.Branch,
			question: "Put " + gitCountNoun(len(flat.Commits), "commit") + " of " + snapshot.Branch + " on top of " + name + "?",
			facts:    gitCommitRowFacts(flat.Commits), total: len(flat.Commits),
			note:    gitRewriteNote(withMerges.Commits, flat.RecoveryBranch),
			answers: []gitAnswer{{label: "Rebase", run: apply(in, flat.Token)}},
		}
		if len(withMerges.Commits) == 0 {
			q.question = "Move " + snapshot.Branch + " to " + name + "?"
			q.note = "Git will not replay any commits. " + q.note
		}
		if merges > 0 {
			q.note = "A rebase makes one line of commits and leaves out " + gitCountNoun(merges, "merge") + ", unless you keep them. " + q.note
			q.answers = append(q.answers, gitAnswer{label: "Keep the merges", run: apply(joined, withMerges.Token)})
		}
		if in.AutoStash {
			q.answers[0].label = "Rebase and keep my edits"
			q.note += " Git sets your local edits aside and puts them back at the end."
		}
		return q, nil
	})
}

// chooseGitMoveOnto asks for the branch that takes the commits after one.
func (m *App) chooseGitMoveOnto(target gitRefTarget, snapshot gitrepo.Snapshot, commit gitrepo.CommitSummary) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	var items []ui.ContextMenuItem
	for _, branch := range m.git.branchFavorites.order(target.root, snapshot.Branches) {
		if branch.Current || branch.Tip == "" {
			continue
		}
		items = append(items, ui.ContextMenuItem{Label: branch.Name, Detail: m.git.branchFavorites.detail(target.root, branch, ""), Action: func() {
			m.runDetachedAsyncCmd(m.askGitRebase(target, snapshot, gitrepo.BranchRebase{Onto: rebaseDestination(branch), Upstream: commit.Hash}, branch.Name))
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No other branch", Disabled: true})
	}
	title := "Move the commits after " + gitRefCommitDetail(commit.Hash) + " to"
	m.openMenuFor(ui.Rect{}, &ui.ContextMenuState{Title: title, SearchPlaceholder: "Find a branch", Sections: []ui.ContextMenuSection{{SectionLabel: title, Searchable: true, Items: items}}})
}

// gitTakeOutItem offers to take files out of the commit on show. It is there
// for a commit of the checked-out branch, and never for a whole pull.
func (m *App) gitTakeOutItem(rows []ui.ListItem) (ui.ContextMenuItem, bool) {
	files, commit, ok := m.git.panel.CommitRowFiles(rows)
	snapshot := m.git.panel.Snapshot()
	port, known := m.ws.(shellport.GitRepositories)
	if !ok || !known || snapshot.Detached || snapshot.Branch == "" {
		return ui.ContextMenuItem{}, false
	}
	if _, can := m.gitPanelService().(shellport.GitCommitExtract); !can {
		return ui.ContextMenuItem{}, false
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: snapshot.RepositoryRoot, port: port}
	picked := make([]gitrepo.ExtractFile, len(files))
	for i, file := range files {
		picked[i] = gitrepo.ExtractFile{Path: file.Path, OriginalPath: file.OriginalPath}
	}
	return m.withMenuIcon(ui.CutIcon, ui.ContextMenuItem{Label: "Take out of this commit…", Action: func() {
		m.runDetachedAsyncCmd(m.askGitTakeOut(target, commit, picked))
	}}), true
}

// chooseGitChange takes one original change, not the surrounding context.
func (m *App) chooseGitChange(intent gitdiff.FileIntent) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	root := intent.Comparison.RepositoryRoot
	if !ok || !intent.Historical || intent.Commit.Hash == "" || len(intent.Changes) == 0 || root == "" || m.git.panel == nil || root != m.git.panel.Snapshot().RepositoryRoot {
		m.Feedback.NotifyError("Open this repository in Git first.")
		return nil
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: root, port: port}
	ask := func(h gitrepo.HunkRange) tea.Cmd {
		return m.askGitTakeOut(target, intent.Commit, []gitrepo.ExtractFile{{Path: intent.Comparison.Path, Ranges: []gitrepo.HunkRange{h}}})
	}
	if len(intent.Changes) == 1 {
		return ask(intent.Changes[0])
	}
	items := make([]ui.ContextMenuItem, 0, len(intent.Changes))
	for _, h := range intent.Changes {
		items = append(items, ui.ContextMenuItem{Label: gitChangeLines(h), Detail: fmt.Sprintf("+%d  −%d", h.NewEnd-h.NewStart, h.OldEnd-h.OldStart), Action: func() { m.runDetachedAsyncCmd(ask(h)) }})
	}
	m.openGitMenu("Take out a change", items)
	return nil
}

func gitChangeLines(h gitrepo.HunkRange) string {
	start, end, where := h.NewStart, h.NewEnd, ""
	if start == end {
		start, end, where = h.OldStart, h.OldEnd, " before deletion"
	}
	if start+1 == end {
		return fmt.Sprintf("Line %d%s", end, where)
	}
	return fmt.Sprintf("Lines %d–%d%s", start+1, end, where)
}

// askGitTakeOut asks what happens to changes that leave a commit.
func (m *App) askGitTakeOut(target gitRefTarget, commit gitrepo.CommitSummary, files []gitrepo.ExtractFile) tea.Cmd {
	const refused = "Could not change the commit"
	in := gitrepo.CommitExtract{Commit: commit.Hash, Mode: gitrepo.DropStaged, Files: files}
	return m.prepareGitQuestion(refused, target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		port, err := gitPort[shellport.GitCommitExtract](refs)
		if err != nil {
			return gitQuestion{}, err
		}
		preview, err := port.PreviewCommitExtract(ctx, in)
		if err != nil {
			return gitQuestion{}, err
		}
		if preview.HasMerges {
			return gitQuestion{}, errors.New("a merge comes after this commit. Crude can change only commits that stand in one line")
		}
		what, facts := gitTakeOutFacts(files)
		run := func(mode gitrepo.ExtractMode, message, done string) error {
			return m.runGitRefMutation(target, done, func(ctx context.Context, refs shellport.GitRefActions) error {
				port, err := gitPort[shellport.GitCommitExtract](refs)
				if err != nil {
					return err
				}
				in := in
				in.Mode, in.Message = mode, message
				current, err := port.PreviewCommitExtract(ctx, in)
				if err != nil {
					return err
				}
				if current.Review != preview.Review || current.Review == "" {
					return gitrepo.ErrReviewStale
				}
				_, err = port.ApplyCommitExtract(ctx, in, current.Token)
				return err
			})
		}
		answer := func(mode gitrepo.ExtractMode, done string) func() tea.Cmd {
			return func() tea.Cmd {
				if err := run(mode, "", done); err != nil {
					m.gitRefused(refused, err)
				}
				return nil
			}
		}
		subject := gitRefStashSubject(commit.Subject)
		note := gitRewriteNote(preview.Commits, preview.RecoveryBranch)
		if later := len(preview.Commits) - 1; later > 0 {
			note = gitCountNoun(later, "later commit") + " and this one get new IDs. " + note
		}
		return gitQuestion{
			title: "Take out of a commit", question: "What happens to " + what + " of “" + subject + "”?", facts: facts, total: len(files), note: note,
			answers: []gitAnswer{
				{label: "Make a new commit…", run: func() tea.Cmd {
					m.openActionPrompt(ui.TextPromptGeneric, "Create", "New commit", "Enter the message of the new commit. It comes directly after “"+subject+"”.", "", func(value string) error {
						message := strings.TrimSpace(value)
						if message == "" {
							return errors.New("enter a message")
						}
						return run(gitrepo.SplitAfter, message, "Made a new commit of "+what)
					})
					return nil
				}},
				{label: "Keep as my changes", run: answer(gitrepo.DropStaged, "Took "+what+" out of the commit. They are in Changes")},
				{label: "Remove from disk", danger: true, run: answer(gitrepo.DropFiles, "Removed "+what+" from the commit")},
			},
		}, nil
	})
}

// gitTakeOutFacts names what leaves a commit.
func gitTakeOutFacts(files []gitrepo.ExtractFile) (string, []string) {
	facts := make([]string, 0, min(len(files), gitQuestionFacts))
	for _, file := range files {
		if len(facts) == gitQuestionFacts {
			break
		}
		fact := file.Path
		if len(file.Ranges) == 1 {
			fact += "  ·  " + gitChangeLines(file.Ranges[0])
		}
		facts = append(facts, fact)
	}
	if len(files) == 1 && len(files[0].Ranges) > 0 {
		return gitCountNoun(len(files[0].Ranges), "change"), facts
	}
	return gitCountNoun(len(files), "file"), facts
}
