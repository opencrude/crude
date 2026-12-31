package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// ---- a patch of the checked files -------------------------------------------

type gitPatchReadMsg struct {
	owner uint64
	patch []byte
	err   error
}

// gitPatchItems copy or save the files that a menu acts on as one patch. The
// paths of a patch start at its repository, so it cannot hold two of them.
func (m *App) gitPatchItems(row gitpanel.ChangeRow) []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || row.Stale || row.Change.Area == gitrepo.AreaConflict || len(row.Sets) == 0 {
		return nil
	}
	if len(row.Sets) > 1 {
		return []ui.ContextMenuItem{{Label: "Copy as patch", Detail: "One repository only", Disabled: true}}
	}
	root, changes := row.Sets[0].Root, row.Sets[0].Changes
	if root == "" {
		root = m.git.panel.Snapshot().RepositoryRoot
	}
	owner := m.workspaces.switchGen.Load()
	name := gitPatchFile(path.Base(changes[0].Path))
	if len(changes) > 1 {
		name = gitPatchFile("changes")
	}
	return []ui.ContextMenuItem{
		{Label: "Copy as patch", Action: func() {
			m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
				ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
				defer cancel()
				msg := gitPatchReadMsg{owner: owner}
				service, err := port.ResolveGitRepository(root)
				if err == nil {
					if review, ok := service.(shellport.GitChangeReview); ok {
						msg.patch, err = review.SelectedPatch(ctx, changes)
					} else {
						err = errors.New("update Crude on the remote computer to make this patch")
					}
				}
				msg.err = err
				return msg
			}))
		}},
		{Label: "Save as patch…", Action: func() {
			m.openActionPrompt(ui.TextPromptGeneric, "Save", "Save as patch", "Enter a new file path relative to the workspace.", name, func(value string) error {
				if owner != m.workspaces.switchGen.Load() {
					return errors.New("the workspace changed. Close this window")
				}
				if err := checkGitHostPath(value); err != nil {
					return err
				}
				m.runDetachedAsyncCmd(m.sourceControlMutation("Saved the patch as "+value, nil, func(ctx context.Context, _ shellport.GitService) error {
					service, err := resolveGitWorktreeActions(gitRefTarget{owner: owner, root: root, port: port})
					if err != nil {
						return err
					}
					return service.ExportSelectedPatchFile(ctx, changes, value)
				}))
				return nil
			})
		}},
	}
}

func (m *App) applyGitPatchRead(msg gitPatchReadMsg) {
	if m.gitAnswer(msg.owner == m.workspaces.switchGen.Load(), "Could not make the patch", msg.err) {
		m.copyToClipboard(string(msg.patch))
	}
}

// ---- a commit against the files on disk -------------------------------------

func (m *App) compareGitCommitWithDisk(snapshot gitrepo.Snapshot, commit gitrepo.CommitSummary) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitChangeReview)
	if !ok {
		return nil
	}
	return m.readGitVersions(snapshot, gitRefCommitDetail(commit.Hash), "Files on disk", func(ctx context.Context) (gitrepo.BranchComparison, error) {
		return service.CompareWorkingTree(ctx, commit.Hash)
	})
}

// ---- a tag on a remote ------------------------------------------------------

// chooseGitTagRemote reads the remotes and acts on the only one, or on the one
// that the person chooses.
func (m *App) chooseGitTagRemote(target gitRefTarget, title string, act func(remote string) tea.Cmd) tea.Cmd {
	return m.readGit("Could not read the remotes", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		service, ok := refs.(shellport.GitRemoteSelection)
		if !ok {
			return nil, errors.New("this repository cannot change tags on a remote")
		}
		remotes, err := service.Remotes(ctx)
		return func() tea.Cmd {
			if len(remotes) == 1 {
				return act(remotes[0].Name)
			}
			items := make([]ui.ContextMenuItem, 0, len(remotes))
			for _, remote := range remotes {
				items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: remote.PushURL, Action: func() { m.runDetachedAsyncCmd(act(remote.Name)) }})
			}
			if len(items) == 0 {
				items = append(items, ui.ContextMenuItem{Label: "No remotes", Disabled: true})
			}
			m.openGitMenu(title, items)
			return nil
		}, err
	})
}

func (m *App) deleteGitRemoteTag(target gitRefTarget, tag gitrepo.Tag) tea.Cmd {
	return m.chooseGitTagRemote(target, "Delete "+tag.Name+" from", func(remote string) tea.Cmd {
		return m.prepareGitQuestion("Could not delete the tag", target, func(ctx context.Context, refs shellport.GitRefActions) (gitQuestion, error) {
			service, ok := refs.(shellport.GitRemoteTags)
			if !ok {
				return gitQuestion{}, errors.New("this repository cannot change tags on a remote")
			}
			reviewed, err := service.PreviewRemoteTagDelete(ctx, remote, tag.Name)
			return gitQuestion{
				title: "Delete remote tag", question: "Delete the tag " + tag.Name + " from " + remote + "?", danger: true,
				facts: []string{gitRefCommitDetail(reviewed.Hash) + " on " + reviewed.PushURL}, note: "Your own copy of the tag stays.",
				answers: []gitAnswer{{label: "Delete remote tag", danger: true, run: func() tea.Cmd {
					return m.runGitRemote("Delete tag", "Deleted the tag "+tag.Name+" from "+remote, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
						return gitrepo.SyncResult{}, service.DeleteRemoteTag(ctx, reviewed)
					})
				}}},
			}, err
		})
	})
}

// ---- conflicts with one possible answer -------------------------------------

type gitSimpleConflictsMsg struct {
	dialog  *gitMergeDialog
	view    gitrepo.SimpleConflicts
	applied bool
	// snapshot is the state after the files were written.
	snapshot gitrepo.Snapshot
	err      error
}

// gitSimpleConflicts reads what Crude can resolve without a decision, or, with
// a review, writes exactly that.
func (m *App) gitSimpleConflicts(dialog *gitMergeDialog, reviewed *gitrepo.SimpleConflicts) tea.Cmd {
	owner, ok := m.ws.(shellport.GitSimpleConflicts)
	if !ok || !m.liveGitMerge(dialog) {
		return nil
	}
	if reviewed != nil {
		root := m.git.panel.Snapshot().RepositoryRoot
		var changes []gitrepo.Change
		for _, file := range reviewed.Files {
			changes = append(changes, gitrepo.Change{Path: file.Path, AbsolutePath: filepath.Join(root, filepath.FromSlash(file.Path))})
		}
		if name := m.gitDirtyEditor(changes); name != "" {
			dialog.resolver.SetError(fmt.Errorf("%s has unsaved changes. Save the file or close it first", name))
			m.git.markMergeDirty()
			return nil
		}
	}
	label := "Reading the conflicts"
	if reviewed != nil {
		label = "Resolving simple conflicts"
	}
	dialog.resolver.SetBusy(label)
	m.git.markMergeDirty()
	service, root := m.gitPanelService(), m.git.repository
	return func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		msg := gitSimpleConflictsMsg{dialog: dialog, applied: reviewed != nil}
		if reviewed == nil {
			msg.view, msg.err = owner.PreviewSimpleConflictsAt(ctx, root)
			return msg
		}
		if msg.view, msg.err = owner.ApplySimpleConflictsAt(ctx, root, *reviewed); msg.err == nil {
			msg.snapshot, msg.err = service.Snapshot(ctx)
		}
		return msg
	}
}

func (m *App) applyGitSimpleConflicts(msg gitSimpleConflictsMsg) tea.Cmd {
	if !m.liveGitMerge(msg.dialog) {
		return nil
	}
	resolver := msg.dialog.resolver
	resolver.SetBusy("")
	defer m.git.markMergeDirty()
	if msg.err != nil {
		resolver.SetError(msg.err)
		return nil
	}
	resolved, remaining := 0, 0
	var facts []string
	for _, file := range msg.view.Files {
		resolved += file.Resolved
		remaining += file.Remaining
		if file.Resolved > 0 {
			fact := gitCountNoun(file.Resolved, "conflict")
			if file.Remaining > 0 {
				fact += fmt.Sprintf(", %d left", file.Remaining)
			}
			facts = append(facts, gitRefStashSubject(file.Path)+"  "+fact)
		}
	}
	if msg.applied {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("Resolved " + gitCountNoun(resolved, "conflict") + " · recoverable in Local History")
		}
		// The file on show has other bytes now, or no conflict.
		loaded, _ := resolver.File()
		commands := []tea.Cmd{m.syncGitMergeDialog(msg.snapshot)}
		if file, ok := resolver.File(); ok && resolver.Loading() == "" && file.Path == loaded.Path {
			commands = append(commands, m.loadGitConflict(msg.dialog, file.Path))
		}
		m.presentGitSnapshot(msg.snapshot)
		if m.Tree != nil && m.Tree.Model != nil {
			commands = append(commands, m.Tree.Model.RefreshGitStatus())
		}
		return tea.Batch(commands...)
	}
	if resolved == 0 {
		resolver.SetError(errors.New("every conflict here needs your decision"))
		return nil
	}
	note := "The two sides changed different text, so both edits stay."
	if remaining > 0 {
		note += " You decide " + gitCountNoun(remaining, "other conflict") + "."
	}
	view := msg.view
	m.askGit(gitQuestion{
		title: "Resolve simple conflicts", question: "Resolve " + gitCountNoun(resolved, "simple conflict") + "?", facts: facts, note: note,
		current: func() bool { return m.liveGitMerge(msg.dialog) },
		answers: []gitAnswer{{label: "Resolve", run: func() tea.Cmd { return m.gitSimpleConflicts(msg.dialog, &view) }}},
	})
	return nil
}
