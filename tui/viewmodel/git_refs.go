package viewmodel

import (
	"context"
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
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
	tags    []workspace.GitTag
	stashes []workspace.GitStash
	err     error
}

func (m *App) gitRefMenuItems() []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.gitPanel == nil {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitRefActions); !ok {
		return nil
	}
	root := m.gitPanel.Snapshot().RepositoryRoot
	if root == "" {
		return nil
	}
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: root, port: port}
	return []ui.ContextMenuItem{
		{Label: "Manage branches…", Action: func() { m.openGitRefBranches(target) }},
		{Label: "Manage local tags…", Action: func() { m.runDetachedAsyncCmd(m.readGitRefList(target, gitTagList)) }},
		{Label: "Manage stashes…", Action: func() { m.runDetachedAsyncCmd(m.readGitRefList(target, gitStashList)) }},
	}
}

func (m *App) gitRefTargetCurrent(target gitRefTarget) bool {
	return m.gitPushCurrent(target.owner, target.root) && target.repositoryGen == m.gitRepositoryGen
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
	snapshot := m.gitPanel.Snapshot()
	items := []ui.ContextMenuItem{{Label: "Create branch…", Detail: gitRefCommitDetail(snapshot.Head), Disabled: snapshot.Head == "", Action: func() {
		m.promptGitRefName(target, "Create branch", "Enter a branch name. Git starts it at the shown commit.", "", func(name string) error {
			return m.runGitRefMutation(target, "Created branch "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
				return refs.CreateBranch(ctx, name, snapshot.Head)
			})
		})
	}}}
	for _, branch := range m.gitBranchFavorites.order(target.root, snapshot.Branches) {
		if branch.Remote {
			continue
		}
		detail := ""
		if branch.Current {
			detail = "Current branch"
		}
		items = append(items, ui.ContextMenuItem{Label: branch.Name, Detail: m.gitBranchFavorites.detail(target.root, branch, detail), Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			m.openGitPushMenu("Branch: "+branch.Name, []ui.ContextMenuItem{
				{Label: "Switch to this branch…", Disabled: branch.Current, Action: func() {
					if m.gitRefTargetCurrent(target) {
						m.startGitCheckout(branch)
					}
				}},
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
				{Label: "Delete branch…", Disabled: branch.Current, Action: func() {
					m.confirmGitRefRemoval(target, "Delete branch", "Git deletes only merged branches. Enter the exact branch name.", branch.Name, "Deleted branch "+branch.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
						return refs.DeleteBranch(ctx, branch.Name)
					})
				}},
			})
		}})
	}
	m.openContextMenuState(tea.Mouse{X: m.width/2 - 18, Y: m.shellTopRow()}, &ui.ContextMenuState{Title: "Local branches", SearchPlaceholder: "Find a local branch", Sections: []ui.ContextMenuSection{{SectionLabel: target.root, Searchable: true, Items: items[1:]}, {Items: append(items[:1:1], ui.ContextMenuItem{Label: "Cancel"})}}})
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
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	// Do not take focus from an overlay opened while the list was loading.
	if m.overlayHost.Top() != nil {
		return
	}
	if msg.kind == gitTagList {
		m.openGitRefTags(msg.target, msg.tags)
	} else {
		m.openGitRefStashes(msg.target, msg.stashes)
	}
}

func (m *App) openGitRefTags(target gitRefTarget, tags []workspace.GitTag) {
	head := m.gitPanel.Snapshot().Head
	items := []ui.ContextMenuItem{{Label: "Create local tag…", Detail: gitRefCommitDetail(head), Disabled: head == "", Action: func() {
		m.promptGitRefName(target, "Create local tag", "Enter a tag name for the shown commit.", "", func(name string) error {
			return m.runGitRefMutation(target, "Created local tag "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
				return refs.CreateTag(ctx, name, head, "")
			})
		})
	}}}
	if len(tags) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No local tags", Disabled: true})
	}
	for _, tag := range tags {
		items = append(items, ui.ContextMenuItem{Label: tag.Name, Detail: gitRefCommitDetail(tag.Target), Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			m.openGitPushMenu("Tag: "+tag.Name, []ui.ContextMenuItem{
				{Label: "Push tag…", Action: func() { m.runDetachedAsyncCmd(m.readGitTagRemotes(target, tag)) }},
				{Label: "Delete local tag…", Action: func() { m.deleteGitLocalTag(target, tag) }},
			})
		}})
	}
	m.openGitPushMenu("Local tags", items)
}

func (m *App) deleteGitLocalTag(target gitRefTarget, tag workspace.GitTag) {
	m.confirmGitRefRemoval(target, "Delete local tag", "Enter the exact tag name. This does not delete a remote tag.", tag.Name, "Deleted local tag "+tag.Name, func(ctx context.Context, refs shellport.GitRefActions) error {
		current, err := refs.Tags(ctx)
		if err != nil {
			return err
		}
		for _, candidate := range current {
			if candidate == tag {
				return refs.DeleteTag(ctx, tag.Name)
			}
		}
		return errors.New("the tag changed. Open Manage local tags and select it again")
	})
}

func (m *App) openGitRefStashes(target gitRefTarget, stashes []workspace.GitStash) {
	items := []ui.ContextMenuItem{
		{Label: "Stash tracked changes…", Action: func() { m.promptGitRefStash(target, false) }},
		{Label: "Stash changes and untracked files…", Action: func() { m.promptGitRefStash(target, true) }},
	}
	if len(stashes) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No stashes", Disabled: true})
	}
	for _, stash := range stashes {
		items = append(items, ui.ContextMenuItem{Label: stash.Selector, Detail: gitRefStashSubject(stash.Subject), Action: func() {
			if !m.gitRefTargetCurrent(target) {
				return
			}
			selection := workspace.GitStashSelection{Selector: stash.Selector, Hash: stash.Hash, Token: stash.Token}
			apply := func(restoreIndex bool) {
				if err := m.runGitRefMutation(target, "Applied "+stash.Selector, func(ctx context.Context, refs shellport.GitRefActions) error {
					return refs.ApplyStash(ctx, selection, restoreIndex)
				}); err != nil {
					m.reportGitRefError(err)
				}
			}
			m.openGitPushMenu("Stash: "+stash.Selector, []ui.ContextMenuItem{
				{Label: "Apply and keep stash", Action: func() { apply(false) }},
				{Label: "Apply and restore staged changes", Action: func() { apply(true) }},
				{Label: "Drop stash…", Disabled: selection.Token == "", Action: func() {
					m.confirmGitRefRemoval(target, "Drop stash", "Enter the exact stash name to remove it without applying it.", stash.Selector, "Dropped "+stash.Selector, func(ctx context.Context, refs shellport.GitRefActions) error {
						return refs.DropStash(ctx, selection)
					})
				}},
			})
		}})
	}
	m.openGitPushMenu("Stashes", items)
}

func (m *App) promptGitRefStash(target gitRefTarget, includeUntracked bool) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	title := "Stash tracked changes"
	if includeUntracked {
		title = "Stash changes and untracked files"
	}
	m.openTextPrompt(ui.TextPromptGeneric, title, "Enter a message, or leave it blank.", "", func(value string) error {
		// Git can return success when there is nothing to stash. Refresh the
		// status without claiming that a new stash exists.
		return m.runGitRefMutation(target, "", func(ctx context.Context, refs shellport.GitRefActions) error {
			return refs.CreateStash(ctx, workspace.GitStashCreateOptions{Message: value, IncludeUntracked: includeUntracked})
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

func (m *App) confirmGitRefRemoval(target gitRefTarget, title, description, exact, notice string, run func(context.Context, shellport.GitRefActions) error) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, title+": "+exact, description, "", func(value string) error {
		if value != exact {
			return errors.New("enter the exact name shown in the title")
		}
		return m.runGitRefMutation(target, notice, run)
	})
}

func (m *App) runGitRefMutation(target gitRefTarget, notice string, run func(context.Context, shellport.GitRefActions) error) error {
	if !m.gitRefTargetCurrent(target) {
		return errors.New("the repository menu changed. Open Git repositories and try again")
	}
	if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" || m.gitReadsInFlight != 0 {
		return errors.New("finish the current Git action and try again")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
		if target.owner != m.workspaceSwitchGen.Load() {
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

func (m *App) reportGitRefError(err error) {
	if m.Feedback != nil {
		m.Feedback.NotifyError(err.Error())
	}
}

func gitRefCommitDetail(hash string) string {
	if hash == "" {
		return "No commits"
	}
	return hash[:min(len(hash), 12)]
}

func gitRefStashSubject(subject string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, subject)
}
