package viewmodel

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

type gitRefTarget struct {
	owner, repositoryGen uint64
	root                 string
	port                 shellport.GitRepositories
}

type gitRefListKind uint8

const (
	gitTagList gitRefListKind = iota
	gitStashList
)

type gitRefListMsg struct {
	target  gitRefTarget
	kind    gitRefListKind
	tags    []gitrepo.Tag
	stashes []gitrepo.Stash
	err     error
}

func (m *App) gitRefMenuItems() []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.git.panel == nil {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitRefActions); !ok {
		return nil
	}
	root := m.git.panel.Snapshot().RepositoryRoot
	if root == "" {
		return nil
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: root, port: port}
	return []ui.ContextMenuItem{
		{Label: "Manage branches…", Action: func() { m.openGitRefBranches(target) }},
		{Label: "Check out revision…", Action: func() { m.promptRevisionCheckout(target) }},
		{Label: "Manage local tags…", Action: func() { m.runDetachedAsyncCmd(m.readGitRefList(target, gitTagList)) }},
		{Label: "Manage stashes…", Action: func() { m.runDetachedAsyncCmd(m.readGitRefList(target, gitStashList)) }},
	}
}

func (m *App) gitRefTargetCurrent(target gitRefTarget) bool {
	return m.gitPushCurrent(target.owner, target.root) && target.repositoryGen == m.git.repositoryGen
}

// Even the default Git service can discover a different root on use. Bind ref
// actions to the exact worktree so discovery cannot redirect a menu action.
func (target gitRefTarget) resolve() (shellport.GitRefActions, error) {
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return nil, err
	}
	refs, ok := service.(shellport.GitRefActions)
	if !ok {
		return nil, errors.New("Git ref actions are unavailable for this repository")
	}
	return refs, nil
}

func (m *App) openGitRefBranches(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	snapshot := m.git.panel.Snapshot()
	items := []ui.ContextMenuItem{m.gitCreateRefItem(target, snapshot.Head, "Create branch…", false, false)}
	for _, branch := range m.git.branchFavorites.order(target.root, snapshot.Branches) {
		if branch.Remote {
			continue
		}
		detail := ""
		if branch.Current {
			detail = "Current branch"
		}
		items = append(items, ui.ContextMenuItem{Label: branch.Name, Detail: m.git.branchFavorites.detail(target.root, branch, detail), Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			m.openGitMenu("Branch: "+branch.Name, append([]ui.ContextMenuItem{
				{Label: "Switch to this branch", Disabled: branch.Current, Action: func() {
					if m.gitRefTargetCurrent(target) {
						m.startGitCheckout(branch)
					}
				}},
			}, m.gitBranchManageItems(target, branch)...))
		}})
	}
	m.openContextMenuState(m.gitMenuAnchor(), &ui.ContextMenuState{Title: "Local branches", SearchPlaceholder: "Find a local branch", Sections: []ui.ContextMenuSection{{SectionLabel: "Local branches", Searchable: true, Items: items[1:]}, {Items: items[:1]}}})
}

// gitBranchManageItems change one local branch. The row menu on the Branches
// tab and Manage branches offer the same ones.
func (m *App) gitBranchManageItems(target gitRefTarget, branch gitrepo.BranchSummary) []ui.ContextMenuItem {
	current := ""
	if branch.Current {
		current = "Current branch" // why Delete cannot act
	}
	return []ui.ContextMenuItem{
		m.gitBranchFavoriteItem(target, branch),
		{Label: "Rename branch…", Action: func() {
			m.promptGitRefName(target, "Rename branch: "+branch.Name, "Enter the new branch name.", branch.Name, func(name string) error {
				if name == branch.Name {
					return errors.New("enter a different branch name")
				}
				return m.runGitRefMutation(target, "Renamed branch to "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
					return refs.RenameBranch(ctx, branch.Name, name)
				})
			})
		}},
		{Label: "Delete branch…", Detail: current, Danger: true, Disabled: branch.Current, Action: func() {
			m.confirmGitRefRemoval(target, "Delete branch", "Delete the branch "+branch.Name+"?", nil, "Git deletes it only when another branch has its commits.", "Deleted branch "+branch.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
				return refs.DeleteBranch(ctx, branch.Name)
			})
		}},
	}
}

func (m *App) readGitRefList(target gitRefTarget, kind gitRefListKind) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitRefListMsg{target: target, kind: kind}
		var refs shellport.GitRefActions
		refs, msg.err = target.resolve()
		if msg.err == nil {
			if kind == gitTagList {
				msg.tags, msg.err = refs.Tags(ctx)
			} else {
				msg.stashes, msg.err = refs.Stashes(ctx)
			}
		}
		return msg
	})
}

func (m *App) applyGitRefList(msg gitRefListMsg) {
	what := "Could not open the stashes"
	if msg.kind == gitTagList {
		what = "Could not open the tags"
	}
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), what, msg.err) {
		return
	}
	if msg.kind == gitTagList {
		m.openGitRefTags(msg.target, msg.tags)
	} else {
		m.openGitRefStashes(msg.target, msg.stashes)
	}
}

func (m *App) openGitRefTags(target gitRefTarget, tags []gitrepo.Tag) {
	head := m.git.panel.Snapshot().Head
	items := []ui.ContextMenuItem{m.gitCreateRefItem(target, head, "Create tag…", true, false), m.gitCreateRefItem(target, head, "Create tag with a message…", true, true)}
	if len(tags) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No tags", Disabled: true})
	}
	for _, tag := range tags {
		items = append(items, ui.ContextMenuItem{Label: tag.Name, Detail: gitRefCommitDetail(tag.Target), Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			m.openGitMenu("Tag: "+tag.Name, []ui.ContextMenuItem{
				{Label: "Check out tag…", Action: func() { m.runDetachedAsyncCmd(m.readRevisionCheckout(target, tag.Hash)) }},
				{Label: "Push tag…", Action: func() { m.runDetachedAsyncCmd(m.readGitTagRemotes(target, tag)) }},
				{Label: "Delete tag…", Danger: true, Action: func() { m.deleteGitLocalTag(target, tag) }},
			})
		}})
	}
	m.openGitMenu("Tags", items)
}

func (m *App) deleteGitLocalTag(target gitRefTarget, tag gitrepo.Tag) {
	m.confirmGitRefRemoval(target, "Delete tag", "Delete the tag "+tag.Name+" here?", nil, "A remote that has the tag keeps it.", "Deleted tag "+tag.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
		current, err := refs.Tags(ctx)
		if err != nil {
			return err
		}
		if slices.Contains(current, tag) {
			return refs.DeleteTag(ctx, tag.Name)
		}
		return errors.New("the tag changed. Open Manage local tags and select it again")
	})
}

func (m *App) openGitRefStashes(target gitRefTarget, stashes []gitrepo.Stash) {
	items := []ui.ContextMenuItem{
		{Label: "Stash tracked changes…", Action: func() { m.promptGitRefStash(target, "Stash tracked changes", gitrepo.StashCreateOptions{}) }},
		{Label: "Stash changes and untracked files…", Action: func() {
			m.promptGitRefStash(target, "Stash changes and untracked files", gitrepo.StashCreateOptions{IncludeUntracked: true})
		}},
	}
	items = append(items, ui.ContextMenuItem{Label: "Stash and keep staged changes…", Action: func() {
		m.promptGitRefStash(target, "Stash and keep staged changes", gitrepo.StashCreateOptions{KeepIndex: true})
	}}, ui.ContextMenuItem{Label: "Stash selected files…", Action: func() { m.chooseGitStashFiles(target) }})
	if len(stashes) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No stashes", Disabled: true})
	}
	for _, stash := range stashes {
		label, from := gitStashName(stash.Subject)
		items = append(items, ui.ContextMenuItem{Label: label, Detail: from, SearchText: stash.Selector + " " + stash.Subject, Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			selection := gitrepo.StashSelection{Selector: stash.Selector, Hash: stash.Hash, Token: stash.Token}
			apply := func(restoreIndex bool) {
				if err := m.runGitRefMutation(target, "Applied the stash", func(ctx context.Context, refs shellport.GitRefActions) error {
					return refs.ApplyStash(ctx, selection, restoreIndex)
				}); err != nil {
					m.gitRefused("Could not apply the stash", err)
				}
			}
			m.openGitMenu(label, []ui.ContextMenuItem{
				{Label: "Restore on new branch…", Action: func() {
					m.promptGitRefName(target, "Restore on new branch", "Enter a new branch name. Git restores staged and working changes and keeps the stash.", "", func(name string) error {
						return m.runGitRefMutation(target, "Restored stash on "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
							return refs.ApplyStashOnBranch(ctx, selection, name)
						})
					})
				}},
				{Label: "Apply and keep stash", Action: func() { apply(false) }},
				{Label: "Apply and restore staged changes", Action: func() { apply(true) }},
				{Label: "Delete stash…", Danger: true, Disabled: selection.Token == "", Action: func() {
					m.confirmGitRefRemoval(target, "Delete stash", "Delete this stash?", []string{strings.TrimSpace(label + "  " + from)}, "Its changes are gone then. Restore it first to keep them.", "Deleted a stash", func(ctx context.Context, refs shellport.GitRefActions) error {
						return refs.DropStash(ctx, selection)
					})
				}},
			})
		}})
	}
	m.openGitMenu("Stashes", items)
}

func (m *App) promptGitRefStash(target gitRefTarget, title string, options gitrepo.StashCreateOptions) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, title, "Enter a message, or leave it blank.", "", func(value string) error {
		// Git can return success when there is nothing to stash. Refresh the
		// status without claiming that a new stash exists.
		return m.runGitRefMutation(target, "", func(ctx context.Context, refs shellport.GitRefActions) error {
			options.Message = value
			return refs.CreateStash(ctx, options)
		})
	})
}

func (m *App) promptGitRefName(target gitRefTarget, title, description, initial string, submit func(string) error) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, title, description, initial, func(value string) error {
		name := strings.TrimSpace(value)
		if name == "" {
			return errors.New("enter a name")
		}
		return submit(name)
	})
}

func (m *App) confirmGitRefRemoval(target gitRefTarget, title, question string, facts []string, note, notice string, run func(context.Context, shellport.GitRefActions) error) {
	m.askGit(gitQuestion{
		title: title, question: question, facts: facts, note: note, danger: true, current: func() bool { return m.gitRefTargetCurrent(target) },
		answers: []gitAnswer{{label: title, danger: true, run: func() tea.Cmd {
			if err := m.runGitRefMutation(target, notice, run); err != nil {
				m.gitRefused(title+" did not run", err)
			}
			return nil
		}}},
	})
}

func (m *App) runGitRefMutation(target gitRefTarget, notice string, run func(context.Context, shellport.GitRefActions) error) error {
	if !m.gitRefTargetCurrent(target) {
		return errors.New("the repository menu changed. Open Git repositories and try again")
	}
	if m.git.panel.Writing() || m.git.panel.RemoteBusy() != "" || m.git.readsInFlight != 0 {
		return errors.New("finish the current Git action and try again")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
		if target.owner != m.workspaces.switchGen.Load() {
			return context.Canceled
		}
		refs, err := target.resolve()
		if err != nil {
			return err
		}
		return run(ctx, refs)
	}))
	return nil
}

// gitErrorText is what the Git service or Git itself said, without the code
// that carried it between the core and this window.
func gitErrorText(err error) string {
	if err == nil {
		return ""
	}
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		return strings.TrimSpace(fault.Message)
	}
	return strings.TrimSpace(err.Error())
}

// gitReason is why Git refused, as one sentence or two. The Git service writes
// its errors for people, with the next step; Git's own output comes after a
// blank line and stays in the details.
func gitReason(err error) string {
	if reason := usertext.Reason(err); reason != "" {
		return reason
	}
	text, _, _ := strings.Cut(gitErrorText(err), "\n\n")
	return usertext.Sentence(strings.Join(strings.Fields(text), " "))
}

// gitRefused opens a window that names the action that did not run and says
// why. An action that a person started never ends without an answer.
func (m *App) gitRefused(what string, err error) {
	if err == nil {
		return
	}
	reason, detail := gitReason(err), gitErrorText(err)
	if usertext.Sentence(strings.Join(strings.Fields(detail), " ")) == reason {
		detail = ""
	}
	m.presentOperationIssueWithEvidence(statuscenter.OperationIssue{Title: what, Summary: reason}, detail)
}

// gitAnswer reports whether the result of a Git read can open its window. It
// reports a refusal, and a result that another dialog covers. Only a result
// for a repository that the person left ends in silence.
func (m *App) gitAnswer(current bool, what string, err error) bool {
	switch {
	case !current || m.overlayHost == nil:
		return false
	case err != nil:
		m.gitRefused(what, err)
		return false
	case m.dialogOpen():
		m.gitRefused(what, errors.New("another window opened before Git answered. Try again"))
		return false
	}
	return true
}

func gitRefCommitDetail(hash string) string {
	if hash == "" {
		return "No commits"
	}
	return hash[:min(len(hash), 12)]
}

// gitStashName reads the subject that Git gives a stash, "On main: message" or
// "WIP on main: 1a2b3c4 subject of the last commit", as a person does.
func gitStashName(subject string) (label, from string) {
	subject = gitRefStashSubject(subject)
	if rest, ok := strings.CutPrefix(subject, "On "); ok {
		if branch, message, ok := strings.Cut(rest, ": "); ok {
			return message, branch
		}
	}
	if rest, ok := strings.CutPrefix(subject, "WIP on "); ok {
		if branch, commit, ok := strings.Cut(rest, ": "); ok {
			_, commit, _ = strings.Cut(commit, " ")
			return "Changes after " + commit, branch
		}
	}
	return subject, ""
}

func gitRefStashSubject(subject string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, subject)
}

func (m *App) chooseGitStashFiles(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	snapshot := m.git.panel.Snapshot()
	seen := map[string]bool{}
	var files []gitrepo.Change
	for _, c := range snapshot.Changes {
		if c.Area != gitrepo.AreaConflict && c.Code != "R" && c.Code != "C" && !strings.HasSuffix(c.Path, "/") && !seen[c.Path] {
			files = append(files, c)
			seen[c.Path] = true
		}
	}
	m.openGitFileSelection(target, "Select files to stash", "No changed files to stash", files, func(selected []gitrepo.Change) {
		m.promptGitRefStash(target, "Stash selected files", gitrepo.StashCreateOptions{OnlySelected: true, Paths: gitChangePaths(selected), IncludeUntracked: true, Head: snapshot.Head, Branch: snapshot.Branch})
	})
}
