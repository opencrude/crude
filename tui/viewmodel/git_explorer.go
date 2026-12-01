package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
	"crude/workspace"
)

// gitChangesUnder returns the repository-relative scope for an absolute
// workspace path and every listed change at or below it. A path outside the
// repository has no scope.
func (m *App) gitChangesUnder(path string) (string, []workspace.GitChange, bool) {
	if m.gitPanel == nil {
		return "", nil, false
	}
	snapshot := m.gitPanel.Snapshot()
	if snapshot.RepositoryRoot == "" {
		return "", nil, false
	}
	if path == "" {
		path = m.ws.RootPath()
	}
	rel, ok := gitPathScope(snapshot.RepositoryRoot, path)
	if !ok {
		return "", nil, false
	}
	return rel, gitChangesInScope(snapshot.Changes, rel), true
}

func gitPathScope(root, path string) (string, bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	rel = filepath.ToSlash(rel)
	return rel, true
}

func gitChangesInScope(list []workspace.GitChange, scope string) []workspace.GitChange {
	if scope == "" {
		return list
	}
	var changes []workspace.GitChange
	for _, change := range list {
		if change.Path == scope || strings.HasPrefix(change.Path, scope+"/") {
			changes = append(changes, change)
		}
	}
	return changes
}

// resolveExplorerGit finds the innermost known worktree containing the target.
// Discovery and exact resolution belong to the workspace host, not the shell.
func resolveExplorerGit(ctx context.Context, repos shellport.GitFileRepository, path string) (root, scope string, err error) {
	root, err = repos.GitRepositoryForPath(ctx, path)
	if err != nil {
		return "", "", err
	}
	scope, ok := gitPathScope(root, path)
	if !ok {
		return "", "", errors.New("No Git repository contains this path.")
	}
	return root, scope, nil
}

func (m *App) cancelExplorerGitReview() {
	m.gitExplorerReviewGen++
	if m.gitExplorerReviewCancel != nil {
		m.gitExplorerReviewCancel()
		m.gitExplorerReviewCancel = nil
	}
}

// explorerGitAction resolves ownership before a menu callback can open a review
// or use the panel's snapshot to perform a write. expectedRoot is empty for a
// review (no panel dependency), or the menu's captured panel root for a write.
func (m *App) explorerGitAction(path string, isDir bool, expectedRoot string, changes []workspace.GitChange, write func()) tea.Cmd {
	resolver, ok := m.ws.(shellport.GitFileRepository)
	if !ok {
		return nil
	}
	port, canBind := m.ws.(shellport.GitRepositories)
	if write == nil && !canBind {
		return nil
	}
	m.ws.EnsureGit()
	m.cancelExplorerGitReview()
	owner, sequence := m.workspaceSwitchGen.Load(), m.gitExplorerReviewGen
	ctx, cancel := m.sourceControlContext()
	m.gitExplorerReviewCancel = cancel
	return m.comparisonCommand(cancel, func() tea.Msg {
		defer cancel()
		root, scope, err := resolveExplorerGit(ctx, resolver, path)
		msg := gitReviewLoadedMsg{workspace: owner, sequence: sequence, root: root, scope: scope, revealFile: !isDir, err: err, expectedRoot: expectedRoot, write: write}
		if err == nil && write == nil {
			msg.service, msg.err = port.ResolveGitRepository(root)
			if msg.err == nil && msg.service == nil {
				msg.err = errors.New("Git repository is unavailable.")
			}
		}
		if err == nil && write != nil && root == expectedRoot {
			for _, change := range changes {
				candidate, err := resolver.GitRepositoryForPath(ctx, filepath.Join(expectedRoot, filepath.FromSlash(change.Path)))
				if err != nil {
					msg.err = err
					break
				}
				if candidate != expectedRoot {
					msg.root = candidate // suppress the complete selected-set mutation
					break
				}
			}
		}
		return msg
	})
}

// explorerGitSection is the Explorer context menu's Git group: review the
// changes of a file or folder, and stage, unstage or discard them in place.
func (m *App) explorerGitSection(path string, isDir bool) (ui.ContextMenuSection, bool) {
	target := path
	if target == "" {
		target = m.ws.RootPath()
	}
	if _, ok := gitPathScope(m.ws.RootPath(), target); !ok {
		return ui.ContextMenuSection{}, false
	}
	scope, changes, inPanel := m.gitChangesUnder(path)
	_, hasPathResolver := m.ws.(shellport.GitFileRepository)
	_, canBind := m.ws.(shellport.GitRepositories)
	canResolve := hasPathResolver && canBind
	if !inPanel && !canResolve {
		return ui.ContextMenuSection{}, false
	}
	owner := m.workspaceSwitchGen.Load()
	panelRoot := ""
	if inPanel {
		panelRoot = m.gitPanel.Snapshot().RepositoryRoot
	}
	files := make(map[string]bool)
	var unstaged, staged, discardable []workspace.GitChange
	for _, change := range changes {
		files[change.Path] = true
		switch change.Area {
		case workspace.GitAreaStaged:
			staged = append(staged, change)
		case workspace.GitAreaWorking:
			unstaged = append(unstaged, change)
			discardable = append(discardable, change)
		default:
			unstaged = append(unstaged, change)
		}
	}
	viewDetail := ""
	if !canResolve {
		viewDetail = "no changes"
	}
	if len(files) > 0 && !canResolve {
		viewDetail = gitCountNoun(len(files), "file")
	}
	reveal := ""
	if !isDir && len(changes) > 0 {
		reveal = gitdiff.ChangeKey(changes[0])
	}
	section := ui.ContextMenuSection{SectionLabel: "Git", Items: []ui.ContextMenuItem{
		{Label: "Show changes", Detail: viewDetail, Disabled: !canResolve && len(changes) == 0, Action: func() {
			if owner != m.workspaceSwitchGen.Load() {
				return
			}
			if canResolve {
				m.runDetachedAsyncCmd(m.explorerGitAction(target, isDir || path == "", "", nil, nil))
			} else if m.gitPanel.Snapshot().RepositoryRoot == panelRoot {
				m.startSourceControlMutation(m.openGitReview(scope, reveal))
			}
		}},
	}}
	if !inPanel || !hasPathResolver {
		return section, true
	}
	withPanelOwner := func(changes []workspace.GitChange, write func()) func() {
		return func() {
			if owner != m.workspaceSwitchGen.Load() || m.gitPanel == nil || m.gitPanel.Snapshot().RepositoryRoot != panelRoot {
				return
			}
			m.runDetachedAsyncCmd(m.explorerGitAction(target, isDir, panelRoot, changes, write))
		}
	}
	noun := "Changes"
	if isDir || path == "" {
		noun = fmt.Sprintf("%d Changes", len(unstaged))
	}
	section.Items = append(section.Items,
		ui.ContextMenuItem{Label: "Stage " + noun, Disabled: len(unstaged) == 0, Action: withPanelOwner(unstaged, func() {
			m.startSourceControlMutation(m.stageGitChanges(unstaged))
		})},
		ui.ContextMenuItem{Label: "Unstage", Disabled: len(staged) == 0, Action: withPanelOwner(staged, func() {
			m.startSourceControlMutation(m.unstageGitChanges(staged))
		})},
	)
	if !isDir && path != "" {
		section.Items = append(section.Items, ui.ContextMenuItem{Label: "Discard changes", Disabled: len(discardable) == 0, Action: withPanelOwner(discardable, func() {
			if len(discardable) > 0 {
				m.startDiscardGitChange(discardable[0])
			}
		})})
		section.Items = append(section.Items, ui.ContextMenuItem{Label: "Track file with Git LFS", Action: withPanelOwner(nil, func() {
			m.startSourceControlMutation(m.gitLargeFiles("track", scope))
		})})
	}
	return section, true
}
