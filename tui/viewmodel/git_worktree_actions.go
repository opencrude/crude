package viewmodel

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

type worktreeSetupError struct{ error }

func (e *worktreeSetupError) Unwrap() error { return e.error }

const gitPatchConfirmOverlay ui.OverlayID = "git-apply-patch"

type gitWorktreeActionKind uint8

const (
	gitWorktreeList gitWorktreeActionKind = iota
	gitPatchChecked
)

type gitWorktreeActionMsg struct {
	target    gitRefTarget
	kind      gitWorktreeActionKind
	worktrees []gitrepo.Worktree
	path      string
	digest    string
	text      string
	paths     []string
	err       error
}

func (m *App) gitWorktreeMenuItems() []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.git.panel == nil {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitWorktreeActions); !ok {
		return nil
	}
	root := m.git.panel.Snapshot().RepositoryRoot
	if root == "" {
		return nil
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: root, port: port}
	return []ui.ContextMenuItem{
		{Label: "Worktrees…", Action: func() {
			m.readGitWorktreeAction(gitWorktreeActionMsg{target: target, kind: gitWorktreeList})
		}},
		{Label: "Export patch…", Action: func() { m.openGitPatchExport(target) }},
		{Label: "Apply patch…", Action: func() {
			m.promptGitHostPath(target, "Check patch", "Enter the patch file path relative to the workspace.", "", func(path string) error {
				m.readGitWorktreeAction(gitWorktreeActionMsg{target: target, kind: gitPatchChecked, path: path})
				return nil
			})
		}},
		{Label: "Apply patch from clipboard…", Action: func() {
			m.enqueueClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncReadText, readResult: func(text string, err error) {
				if !m.gitAnswer(m.gitRefTargetCurrent(target), "Could not read the clipboard", err) {
					return
				}
				if text == "" || len(text) > 16<<20 {
					m.gitRefused("Could not apply the patch", errors.New("copy a nonempty Git patch of at most 16 MiB"))
					return
				}
				m.readGitWorktreeAction(gitWorktreeActionMsg{target: target, kind: gitPatchChecked, text: text})
			}})
		}},
	}
}

func resolveGitWorktreeActions(target gitRefTarget) (shellport.GitWorktreeActions, error) {
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return nil, err
	}
	actions, ok := service.(shellport.GitWorktreeActions)
	if !ok {
		return nil, errors.New("worktree and patch actions are unavailable for this repository")
	}
	return actions, nil
}

func (m *App) readGitWorktreeAction(msg gitWorktreeActionMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		service, err := resolveGitWorktreeActions(msg.target)
		if err != nil {
			msg.err = err
			return msg
		}
		switch msg.kind {
		case gitWorktreeList:
			msg.worktrees, msg.err = service.ListWorktrees(ctx)
		case gitPatchChecked:
			msg.digest, msg.paths, msg.err = service.CheckPatchSource(ctx, msg.path, msg.text)
		}
		return msg
	}))
}

func (m *App) applyGitWorktreeAction(msg gitWorktreeActionMsg) {
	what := "Could not open the worktrees"
	if msg.kind == gitPatchChecked {
		what = "Could not check the patch"
	}
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), what, msg.err) {
		return
	}
	switch msg.kind {
	case gitWorktreeList:
		m.openGitWorktreeList(msg)
	case gitPatchChecked:
		if len(msg.paths) > 1 {
			items := make([]ui.ContextMenuItem, 0, len(msg.paths)+1)
			for _, path := range msg.paths {
				items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(path), FilePath: path, Disabled: true})
			}
			items = append(items, ui.ContextMenuItem{Label: "Apply to " + gitCountNoun(len(msg.paths), "file") + "…", Action: func() { m.confirmGitPatchApply(msg) }})
			m.openGitMenu("Review patch", items)
		} else {
			m.confirmGitPatchApply(msg)
		}
	}
}

func (m *App) openGitWorktreeList(msg gitWorktreeActionMsg) {
	items := []ui.ContextMenuItem{{Label: "Create worktree…", Action: func() {
		if !m.gitRefTargetCurrent(msg.target) {
			return
		}
		m.newGitWorktree(msg.target)
	}}}
	for index, tree := range msg.worktrees {
		label := tree.Branch
		switch {
		case tree.Bare:
			label = "Bare repository"
		case tree.Detached:
			label = "Detached: " + gitRefCommitDetail(tree.Head)
		case label == "":
			label = gitRefCommitDetail(tree.Head)
		}
		if tree.Locked {
			label += " (locked)"
		}
		if tree.Prunable {
			label += " (missing)"
		}
		if index == 0 {
			items = append(items, ui.ContextMenuItem{Label: label, Detail: gitRefStashSubject(ui.ShortPath(tree.Path)), Disabled: true})
			continue
		}
		items = append(items, m.gitWorktreeManageRow(msg.target, tree, label))
	}
	if len(msg.worktrees) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No registered worktrees", Disabled: true})
	}
	m.openGitMenu("Git worktrees", items)
}

func (m *App) openGitPatchExport(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	item := func(label string, area gitrepo.ChangeArea) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Action: func() {
			m.promptGitHostPath(target, "Export patch", "Enter a new file path relative to the workspace.", "changes.patch", func(path string) error {
				return m.runGitWorktreeMutation(target, "Exported patch to "+path, func(ctx context.Context, service shellport.GitWorktreeActions) error {
					return service.ExportPatchFile(ctx, area, path)
				})
			})
		}}
	}
	m.openGitMenu("Export patch", []ui.ContextMenuItem{
		item("Staged changes", gitrepo.AreaStaged),
		item("Unstaged tracked changes", gitrepo.AreaWorking),
	})
}

func (m *App) promptGitHostPath(target gitRefTarget, title, prompt, initial string, submit func(string) error) {
	if !m.gitRefTargetCurrent(target) || m.overlayHost == nil {
		return
	}
	m.openActionPrompt(ui.TextPromptGeneric, "Continue", title, prompt, initial, func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return errors.New("the repository changed. Open Git repositories and try again")
		}
		if err := checkGitHostPath(value); err != nil {
			return err
		}
		return submit(value)
	})
}

func checkGitHostPath(value string) error {
	if strings.TrimSpace(value) == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return errors.New("enter a path relative to the workspace")
	}
	return nil
}

func (m *App) confirmGitPatchApply(msg gitWorktreeActionMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost == nil || msg.digest == "" || len(msg.paths) == 0 {
		return
	}
	name := gitCountNoun(len(msg.paths), "file")
	if len(msg.paths) == 1 {
		name = gitRefStashSubject(msg.paths[0])
	}
	source := msg.path
	if source == "" {
		source = "Clipboard"
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Apply patch", Question: "Apply this patch to the working files?",
		Detail: source + " → " + name + "\nLocal History keeps a safety copy. Git does not stage the changes.",
		Width:  min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Apply patch", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitPatchConfirmOverlay, frame, func(index int) tea.Cmd {
		if index == 0 {
			if err := m.runGitWorktreeMutation(msg.target, "Applied patch: "+name, func(ctx context.Context, service shellport.GitWorktreeActions) error {
				_, err := service.ApplyPatchSource(ctx, msg.path, msg.text, msg.digest)
				return err
			}); err != nil {
				m.gitRefused("Could not apply the patch", err)
			}
		}
		return nil
	})
}

func (m *App) runGitWorktreeMutation(target gitRefTarget, notice string, run func(context.Context, shellport.GitWorktreeActions) error) error {
	if !m.gitRefTargetCurrent(target) {
		return errors.New("the repository changed. Open Git repositories and try again")
	}
	if m.git.panel.Writing() || m.git.panel.RemoteBusy() != "" || m.git.readsInFlight != 0 {
		return errors.New("finish the current Git action and try again")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
		if target.owner != m.workspaces.switchGen.Load() {
			return context.Canceled
		}
		service, err := resolveGitWorktreeActions(target)
		if err != nil {
			return err
		}
		return run(ctx, service)
	}))
	return nil
}

func (m *App) newGitWorktree(target gitRefTarget) {
	model := ui.NewFormModel()
	model.AddField(ui.TextFieldState("branch", "New branch", "", ""))
	folder := ui.TextFieldState("folder", "New folder", "", "")
	folder.Placeholder = "folder or ../folder"
	model.AddField(folder)
	setup := ui.TextFieldState("setup", "Setup command", "", "")
	setup.Placeholder = "Optional"
	model.AddField(setup)
	model.AddField(ui.ReadOnlyFieldState("from", "From", gitRefCommitDetail(m.git.panel.Snapshot().Head), ""))
	m.openGitForm(gitFormSpec{title: "Create worktree", submit: "Review", model: model, run: func(form *ui.FormModel) error {
		name := strings.TrimSpace(form.Field("branch").Value.String())
		path := strings.TrimSpace(form.Field("folder").Value.String())
		if name == "" || path == "" {
			return errors.New("enter a branch name and a folder")
		}
		if !m.gitRefTargetCurrent(target) {
			return gitrepo.ErrReviewStale
		}
		input := strings.TrimSpace(form.Field("setup").Value.String())
		var args []string
		if input != "" {
			if !m.ws.AnalysisSettings().Trusted() {
				return errors.New("trust the workspace before running a setup command")
			}
			var err error
			args, err = gitCommitTestArgs(input)
			if err != nil {
				return err
			}
		}
		m.runDetachedAsyncCmd(m.reviewNewWorktree(target, name, path, input, args))
		return nil
	}})
}

func (m *App) reviewNewWorktree(target gitRefTarget, branch, path, input string, args []string) tea.Cmd {
	return m.readGit("Could not prepare the worktree", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		port, err := gitPort[shellport.GitWorktreeCreation](refs)
		if err != nil {
			return nil, err
		}
		p, err := port.PreviewWorktree(ctx, branch, path, args)
		if err != nil {
			return nil, err
		}
		return func() tea.Cmd {
			q := gitQuestion{title: "New worktree", question: "Create the branch " + branch + " in " + path + "?", current: func() bool { return m.gitRefTargetCurrent(target) }, facts: []string{"From " + gitRefCommitDetail(p.Head)}}
			if len(args) > 0 {
				q.facts = append(q.facts, "Run in the new worktree: "+input)
				q.note = "The program runs with your permissions in the new folder. It can run for up to 10 minutes."
				q.danger = true
			}
			create := func() tea.Cmd {
				return m.runGitRemote("Create worktree", "Created worktree "+path, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
					row, err := port.CreateWorktreeReviewed(ctx, branch, path, p.Token, args)
					if row.Path != "" && err != nil {
						return gitrepo.SyncResult{}, &worktreeSetupError{err}
					}
					return gitrepo.SyncResult{}, err
				})
			}
			q.answers = []gitAnswer{{label: "Create worktree", run: create}}
			if p.Count == 0 {
				m.askGit(q)
				return nil
			}
			if q.note != "" {
				q.note += " "
			}
			q.note += "Crude copies " + gitCountNoun(p.Count, "ignored file") + " from .worktreeinclude. These files can contain secrets."
			items := []ui.ContextMenuItem{{Label: "Create and copy " + gitCountNoun(p.Count, "file") + "…", Action: func() { m.askGit(q) }}}
			for _, f := range p.Files {
				items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(f.Path), FilePath: f.Path, Disabled: true})
			}
			m.openGitMenu("Files to copy to "+path, items)
			return nil
		}, nil
	})
}
