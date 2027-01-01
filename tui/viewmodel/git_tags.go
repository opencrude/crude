package viewmodel

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func (m *App) openTagMenu(title string, items []ui.ContextMenuItem) {
	m.openMenuFor(ui.Rect{}, &ui.ContextMenuState{Title: title, SearchPlaceholder: "Find a tag", Sections: []ui.ContextMenuSection{{SectionLabel: title, Searchable: true, Items: items}}})
}

func (m *App) readServerTags(target gitRefTarget, remote string) tea.Cmd {
	return m.readGit("Could not read the tags on "+remote, target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		port, err := gitPort[shellport.GitTagRecovery](refs)
		if err != nil {
			return nil, err
		}
		tags, err := port.RemoteTags(ctx, remote)
		if err != nil {
			return nil, err
		}
		items := make([]ui.ContextMenuItem, 0, len(tags))
		for _, tag := range tags {
			items = append(items, ui.ContextMenuItem{Label: tag.Name, Detail: gitRefCommitDetail(tag.Target), Action: func() {
				m.openGitMenu(tag.Name+" on "+remote, []ui.ContextMenuItem{
					{Label: "Copy commit hash", Action: func() { m.copyToClipboard(tag.Target) }},
					{Label: "Delete on " + remote + "…", Danger: true, Action: func() { m.runDetachedAsyncCmd(m.reviewServerTagDelete(target, remote, tag, true)) }},
				})
			}})
		}
		if len(items) == 0 {
			items = append(items, ui.ContextMenuItem{Label: "No tags on " + remote, Disabled: true})
		}
		return func() tea.Cmd { m.openTagMenu("Tags on "+remote, items); return nil }, nil
	})
}

func (m *App) deleteGitRemoteTag(target gitRefTarget, tag gitrepo.Tag) tea.Cmd {
	return m.chooseGitTagRemote(target, "Delete "+tag.Name+" from", func(remote string) tea.Cmd { return m.reviewServerTagDelete(target, remote, tag, false) })
}

func (m *App) reviewServerTagDelete(target gitRefTarget, remote string, tag gitrepo.Tag, listed bool) tea.Cmd {
	return m.prepareGitQuestion("Could not delete the tag", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
		service, err := gitPort[shellport.GitRemoteTags](refs)
		if err != nil {
			return gitQuestion{}, err
		}
		reviewed, err := service.PreviewRemoteTagDelete(ctx, remote, tag.Name)
		if err != nil {
			return gitQuestion{}, err
		}
		if listed && tag.Hash != reviewed.Hash {
			return gitQuestion{}, gitrepo.ErrTagStale
		}
		note := "This does not change local tags. You can restore the tag from Tags in this window."
		if !listed && reviewed.Hash != tag.Hash {
			note = "Your local tag points to a different object. " + note
		}
		return gitQuestion{title: "Delete remote tag", question: "Delete the tag " + tag.Name + " from " + remote + "?", danger: true,
			facts: []string{gitRefCommitDetail(reviewed.Hash) + " on " + reviewed.PushURL}, note: note,
			answers: []gitAnswer{{label: "Delete remote tag", danger: true, run: func() tea.Cmd {
				return m.changeTag(target, "Delete tag", "Deleted the tag "+tag.Name+" from "+remote, false, func(ctx context.Context, port shellport.GitTagRecovery) (gitrepo.DeletedTag, error) {
					return port.DeleteRemoteTagRecoverable(ctx, reviewed)
				})
			}}}}, nil
	})
}

func (m *App) deleteGitLocalTag(target gitRefTarget, tag gitrepo.Tag) {
	m.askGit(gitQuestion{title: "Delete tag", question: "Delete the tag " + tag.Name + " here?", danger: true, current: func() bool { return m.gitRefTargetCurrent(target) },
		facts: []string{gitRefCommitDetail(tag.Target)}, note: "Tags on the server stay. You can restore the tag from Tags in this window.",
		answers: []gitAnswer{{label: "Delete tag", danger: true, run: func() tea.Cmd {
			m.runDetachedAsyncCmd(m.changeTag(target, "Delete tag", "Deleted tag "+tag.Name, false, func(ctx context.Context, port shellport.GitTagRecovery) (gitrepo.DeletedTag, error) {
				return port.DeleteLocalTagReviewed(ctx, tag)
			}))
			return nil
		}}}})
}

type gitTagChange struct {
	root     string
	tag      gitrepo.DeletedTag
	restored bool
}

// changeTag carries the exact recovery ref back with the mutation outcome.
// A failed delete, cancellation or late reply cannot offer a false restore.
func (m *App) changeTag(target gitRefTarget, action, done string, restore bool, run func(context.Context, shellport.GitTagRecovery) (gitrepo.DeletedTag, error)) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	change := gitTagChange{root: target.root, restored: restore}
	cmd := m.runGitRemote(action, done, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
		refs, err := target.resolve()
		if err != nil {
			return gitrepo.SyncResult{}, err
		}
		port, err := gitPort[shellport.GitTagRecovery](refs)
		if err != nil {
			return gitrepo.SyncResult{}, err
		}
		change.tag, err = run(ctx, port)
		return gitrepo.SyncResult{}, err
	})
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if result, ok := msg.(sourceControlResultMsg); ok && result.completed && change.tag.RecoveryRef != "" {
			result.tagChange = &change
			return result
		}
		return msg
	}
}

func (g *gitFeature) recordTagChange(change gitTagChange) {
	if g.deletedTags == nil {
		g.deletedTags = make(map[string][]gitrepo.DeletedTag)
	}
	kept := slices.DeleteFunc(g.deletedTags[change.root], func(tag gitrepo.DeletedTag) bool {
		return tag.Name == change.tag.Name && tag.Remote == change.tag.Remote
	})
	if !change.restored {
		kept = append([]gitrepo.DeletedTag{change.tag}, kept...)
	}
	g.deletedTags[change.root] = kept[:min(20, len(kept))]
}

func (m *App) restoreTagItems(target gitRefTarget) []ui.ContextMenuItem {
	var items []ui.ContextMenuItem
	for _, tag := range m.git.deletedTags[target.root] {
		where := " here"
		if tag.Remote != "" {
			where = " on " + tag.Remote
		}
		items = append(items, m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Restore " + tag.Name + where + "…", Detail: gitRefCommitDetail(tag.Hash), Action: func() {
			m.askGit(gitQuestion{title: "Restore tag", question: "Restore " + tag.Name + where + "?", current: func() bool { return m.gitRefTargetCurrent(target) }, facts: []string{gitRefCommitDetail(tag.Hash), tag.PushURL}, note: "Git will not replace an existing tag.", answers: []gitAnswer{{label: "Restore tag", run: func() tea.Cmd {
				return m.changeTag(target, "Restore tag", "Restored "+tag.Name+where, true, func(ctx context.Context, port shellport.GitTagRecovery) (gitrepo.DeletedTag, error) {
					return tag, port.RestoreDeletedTag(ctx, tag)
				})
			}}}})
		}}))
	}
	return items
}
